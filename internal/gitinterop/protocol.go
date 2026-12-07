package gitinterop

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/pkg/githttp"
)

// SmartHTTPHandler wraps githttp.Handler with Orchard-specific backend wiring.
type SmartHTTPHandler struct {
	handler *githttp.Handler
	backend *orchardBackend
}

type refUpdate struct {
	oldHash, newHash GitHash
	refName          string
	storageRef       string
}

const (
	maxReceivePackBytes int64 = 256 << 20
	maxUploadPackBytes  int64 = 8 << 20
	gitZeroHash40             = "0000000000000000000000000000000000000000"
)

const (
	gitUploadPackCapabilities  = "side-band-64k ofs-delta"
	gitReceivePackCapabilities = "report-status delete-refs side-band-64k ofs-delta"
)

// NewSmartHTTPHandler constructs a SmartHTTPHandler backed by the provided
// Orchard-specific dependencies. The handler is ready to use after construction;
// optionally call SetRefUpdateValidator and SetPostRefUpdateHook before serving.
func NewSmartHTTPHandler(
	getStore func(owner, repo string) (*gotstore.RepoStore, error),
	db database.DB,
	getRepo func(ctx context.Context, owner, repo string) (int64, error),
	authorize func(r *http.Request, owner, repo string, write bool) (int, error),
	indexLineage func(ctx context.Context, repoID int64, store *gotstore.RepoStore, commitHash object.Hash) error,
) *SmartHTTPHandler {
	backend := &orchardBackend{
		getStore:     getStore,
		db:           db,
		getRepo:      getRepo,
		indexLineage: indexLineage,
	}
	hooks := githttp.Hooks{
		Authorize: authorizeWithRepoIDString(authorize, backend.openStore),
	}
	return &SmartHTTPHandler{
		handler: githttp.NewHandler(backend, hooks),
		backend: backend,
	}
}

// SetStoreOpenerWithContext registers a context-aware store opener so tenant
// metadata on the request context propagates into RepoService.OpenStore.
func (h *SmartHTTPHandler) SetStoreOpenerWithContext(fn func(ctx context.Context, owner, repo string) (*gotstore.RepoStore, error)) {
	h.backend.getStoreCtx = fn
}

// SetRefUpdateValidator registers a callback that validates each ref update
// before it is applied. Returning an error rejects the update.
func (h *SmartHTTPHandler) SetRefUpdateValidator(fn func(ctx context.Context, owner, repo string, repoID int64, refName string, oldHash, newHash object.Hash) error) {
	h.backend.validateRef = fn
}

// SetPostRefUpdateHook registers a callback invoked after each successful ref update.
func (h *SmartHTTPHandler) SetPostRefUpdateHook(fn func(ctx context.Context, owner, repo string, repoID int64, refName string, newHash object.Hash)) {
	h.backend.postRefUpdate = fn
}

// RegisterRoutes sets up git smart HTTP protocol routes under /git/{owner}/{repo}/….
func (h *SmartHTTPHandler) RegisterRoutes(mux *http.ServeMux) {
	h.handler.RegisterRoutes(mux, "/git")
}

// --- package-internal helpers used by bridge.go ---

func advertisedCapabilities(service string) string {
	if service == "git-upload-pack" {
		return gitUploadPackCapabilities
	}
	return gitReceivePackCapabilities
}

func normalizeGitRefName(refName string) string {
	refName = strings.TrimSpace(refName)
	return strings.TrimPrefix(refName, "refs/")
}

func advertiseGitRefName(storageRef string) string {
	storageRef = strings.TrimSpace(storageRef)
	if storageRef == "" {
		return storageRef
	}
	if strings.HasPrefix(storageRef, "refs/") {
		return storageRef
	}
	return "refs/" + storageRef
}

func isRequestTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func gitinteropBlobSize(store *object.Store, hash object.Hash) int64 {
	blob, err := store.ReadBlob(hash)
	if err != nil {
		return 0
	}
	return int64(len(blob.Data))
}

func gotTypeToPackType(t object.ObjectType) int {
	switch t {
	case object.TypeCommit:
		return OBJ_COMMIT
	case object.TypeTree:
		return OBJ_TREE
	case object.TypeBlob:
		return OBJ_BLOB
	case object.TypeTag:
		return OBJ_TAG
	default:
		return OBJ_BLOB
	}
}

// convertGotToGitData converts a Graft object's data to git format.
func convertGotToGitData(gotHash object.Hash, objType object.ObjectType, data []byte, store *object.Store, ctx context.Context, db database.DB, repoID int64) ([]byte, error) {
	return convertGotToGitDataWithStore(nil, gotHash, objType, data, store, ctx, db, repoID)
}

// convertGotToGitDataWithStore converts a Graft object to Git bytes, returning
// preserved canonical raw Git object bytes when available (preserving signed
// commits, shallow boundary commits, extra headers, and mode-only trees).
func convertGotToGitDataWithStore(repoStore *gotstore.RepoStore, gotHash object.Hash, objType object.ObjectType, data []byte, store *object.Store, ctx context.Context, db database.DB, repoID int64) ([]byte, error) {
	if repoStore != nil && objType != object.TypeBlob && db != nil && gotHash != "" {
		if gitHash, err := db.GetGitHash(ctx, repoID, string(gotHash)); err == nil && gitHash != "" {
			gitType := packTypeToString(gotTypeToPackType(objType))
			if raw, ok := readRawGitObject(repoStore, gitType, gitHash); ok {
				return raw, nil
			}
		}
	}
	switch objType {
	case object.TypeBlob:
		return data, nil
	case object.TypeCommit:
		commit, err := object.UnmarshalCommit(data)
		if err != nil {
			return nil, err
		}
		treeGitHash := getGitHash(ctx, db, repoID, string(commit.TreeHash))
		var parentGitHashes []GitHash
		for _, p := range commit.Parents {
			parentGitHashes = append(parentGitHashes, GitHash(getGitHash(ctx, db, repoID, string(p))))
		}
		_, gitData := GotToGitCommit(commit, GitHash(treeGitHash), parentGitHashes)
		return gitData, nil
	case object.TypeTree:
		tree, err := object.UnmarshalTree(data)
		if err != nil {
			return nil, err
		}
		entryHashes := make(map[string]GitHash)
		for _, e := range tree.Entries {
			var h object.Hash
			if e.IsDir {
				h = e.SubtreeHash
			} else {
				h = e.BlobHash
			}
			entryHashes[e.Name] = GitHash(getGitHash(ctx, db, repoID, string(h)))
		}
		modeMap, _ := db.GetGitTreeEntryModes(ctx, repoID, string(gotHash))
		_, gitData := GotToGitTree(tree, entryHashes, modeMap)
		return gitData, nil
	case object.TypeTag:
		tag, err := object.UnmarshalTag(data)
		if err != nil {
			return nil, err
		}
		return gotTagDataToGit(tag.Data, ctx, db, repoID), nil
	default:
		return data, nil
	}
}

func gotTagDataToGit(tagData []byte, ctx context.Context, db database.DB, repoID int64) []byte {
	lines := strings.Split(string(tagData), "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "object ") {
			continue
		}
		gotHash := strings.TrimSpace(strings.TrimPrefix(line, "object "))
		lines[i] = "object " + getGitHash(ctx, db, repoID, gotHash)
		break
	}
	return []byte(strings.Join(lines, "\n"))
}

func getGitHash(ctx context.Context, db database.DB, repoID int64, gotHash string) string {
	h, err := db.GetGitHash(ctx, repoID, gotHash)
	if err != nil {
		return strings.Repeat("0", 40)
	}
	return h
}

// parseGitTree converts git tree binary data to a Got TreeObj and returns git modes by entry name.
func parseGitTree(data []byte, resolveGotHash func(gitHash, mode string) (string, error)) (*object.TreeObj, map[string]string, error) {
	var entries []object.TreeEntry
	modes := make(map[string]string)
	buf := bytes.NewReader(data)
	for buf.Len() > 0 {
		var mode []byte
		for {
			b, err := buf.ReadByte()
			if err != nil {
				return nil, nil, err
			}
			if b == ' ' {
				break
			}
			mode = append(mode, b)
		}
		var name []byte
		for {
			b, err := buf.ReadByte()
			if err != nil {
				return nil, nil, err
			}
			if b == 0 {
				break
			}
			name = append(name, b)
		}
		var hashBytes [20]byte
		if _, err := io.ReadFull(buf, hashBytes[:]); err != nil {
			return nil, nil, err
		}
		gitHash := bytesToHex(hashBytes[:])

		modeStr := string(mode)
		isDir := modeStr == "40000"
		gotHash, err := resolveGotHash(gitHash, modeStr)
		if err != nil {
			return nil, nil, fmt.Errorf("missing hash mapping for tree entry %s: %w", gitHash, err)
		}

		entry := object.TreeEntry{
			Name:  string(name),
			IsDir: isDir,
		}
		if isDir {
			entry.SubtreeHash = object.Hash(gotHash)
		} else {
			entry.BlobHash = object.Hash(gotHash)
		}
		entries = append(entries, entry)
		modes[entry.Name] = modeStr
	}
	return &object.TreeObj{Entries: entries}, modes, nil
}

// parseGitCommit converts git commit text to a Got CommitObj.
func parseGitCommit(data []byte, resolveGotHash func(gitHash string) (string, error)) (*object.CommitObj, error) {
	return parseGitCommitWithOptions(data, resolveGotHash, false)
}

func parseGitCommitWithOptions(data []byte, resolveGotHash func(gitHash string) (string, error), allowMissingParents bool) (*object.CommitObj, error) {
	lines := strings.Split(string(data), "\n")
	c := &object.CommitObj{}
	inBody := false
	var bodyLines []string

	for _, line := range lines {
		if inBody {
			bodyLines = append(bodyLines, line)
			continue
		}
		if line == "" {
			inBody = true
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		switch parts[0] {
		case "tree":
			gotHash, err := resolveGotHash(parts[1])
			if err != nil {
				return nil, fmt.Errorf("missing tree hash mapping %s: %w", parts[1], err)
			}
			c.TreeHash = object.Hash(gotHash)
		case "parent":
			gotHash, err := resolveGotHash(parts[1])
			if err != nil {
				if allowMissingParents && errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return nil, fmt.Errorf("missing parent hash mapping %s: %w", parts[1], err)
			}
			c.Parents = append(c.Parents, object.Hash(gotHash))
		case "author":
			ident, ts, tz := parseGitIdentityLine(parts[1])
			c.Author = ident
			c.Timestamp = ts
			c.AuthorTimezone = tz
		case "committer":
			ident, ts, tz := parseGitIdentityLine(parts[1])
			c.Committer = ident
			c.CommitterTimestamp = ts
			c.CommitterTimezone = tz
		}
	}
	if c.TreeHash == "" {
		return nil, fmt.Errorf("commit is missing tree hash")
	}
	c.Message = strings.Join(bodyLines, "\n")
	return c, nil
}

func parseGitTag(data []byte, resolveGotHash func(gitHash string) (string, error)) (*object.TagObj, error) {
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "object ") {
			continue
		}
		gitHash := strings.TrimSpace(strings.TrimPrefix(line, "object "))
		gotHash, err := resolveGotHash(gitHash)
		if err != nil {
			return nil, fmt.Errorf("missing tag target mapping %s: %w", gitHash, err)
		}
		lines[i] = "object " + gotHash
		rewritten := strings.Join(lines, "\n")
		return &object.TagObj{
			TargetHash: object.Hash(gotHash),
			Data:       []byte(rewritten),
		}, nil
	}
	return nil, fmt.Errorf("tag is missing object header")
}

func parseGitIdentityLine(raw string) (identity string, timestamp int64, timezone string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0, ""
	}

	rest := raw
	if split := strings.LastIndex(rest, " "); split >= 0 {
		tzCandidate := strings.TrimSpace(rest[split+1:])
		if isGitTimezone(tzCandidate) {
			timezone = tzCandidate
			rest = strings.TrimSpace(rest[:split])
		}
	}
	if split := strings.LastIndex(rest, " "); split >= 0 {
		tsCandidate := strings.TrimSpace(rest[split+1:])
		if ts, err := strconv.ParseInt(tsCandidate, 10, 64); err == nil {
			timestamp = ts
			rest = strings.TrimSpace(rest[:split])
		}
	}
	identity = strings.TrimSpace(rest)
	return identity, timestamp, timezone
}

func isGitTimezone(tz string) bool {
	if len(tz) != 5 {
		return false
	}
	if tz[0] != '+' && tz[0] != '-' {
		return false
	}
	for i := 1; i < len(tz); i++ {
		if tz[i] < '0' || tz[i] > '9' {
			return false
		}
	}
	return true
}

// walkGotObjects walks the Graft object graph collecting objects the client doesn't have.
func walkGotObjects(store *object.Store, root object.Hash, has func(object.Hash) bool) ([]object.Hash, error) {
	var missing []object.Hash
	seen := make(map[object.Hash]bool)

	var walk func(h object.Hash) error
	walk = func(h object.Hash) error {
		if h == "" || seen[h] || has(h) {
			return nil
		}
		seen[h] = true
		if !store.Has(h) {
			return fmt.Errorf("object %s missing", h)
		}
		objType, _, err := store.Read(h)
		if err != nil {
			return err
		}
		missing = append(missing, h)

		switch objType {
		case object.TypeCommit:
			commit, err := store.ReadCommit(h)
			if err != nil {
				return err
			}
			if err := walk(commit.TreeHash); err != nil {
				return err
			}
			for _, p := range commit.Parents {
				if err := walk(p); err != nil {
					return err
				}
			}
		case object.TypeTag:
			tag, err := store.ReadTag(h)
			if err != nil {
				return err
			}
			if err := walk(tag.TargetHash); err != nil {
				return err
			}
		case object.TypeTree:
			tree, err := store.ReadTree(h)
			if err != nil {
				return err
			}
			for _, e := range tree.Entries {
				if e.IsDir {
					if err := walk(e.SubtreeHash); err != nil {
						return err
					}
				} else {
					if err := walk(e.BlobHash); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}

	if err := walk(root); err != nil {
		return nil, err
	}
	return missing, nil
}
