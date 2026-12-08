package gitinterop

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/graft/pkg/entity"
	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/entityutil"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/pkg/githttp"
)

// orchardBackend implements githttp.Backend with Orchard-specific data access:
// hash mapping (git↔graft), object conversion, entity extraction, and DB calls.
type orchardBackend struct {
	getStore      func(owner, repo string) (*gotstore.RepoStore, error)
	getStoreCtx   func(ctx context.Context, owner, repo string) (*gotstore.RepoStore, error)
	db            database.DB
	getRepo       func(ctx context.Context, owner, repo string) (int64, error)
	indexLineage  func(ctx context.Context, repoID int64, store *gotstore.RepoStore, commitHash object.Hash) error
	validateRef   func(ctx context.Context, owner, repo string, repoID int64, refName string, oldHash, newHash object.Hash) error
	postRefUpdate func(ctx context.Context, owner, repo string, repoID int64, refName string, newHash object.Hash)
}

func (b *orchardBackend) openStore(ctx context.Context, owner, repo string) (*gotstore.RepoStore, error) {
	if b.getStoreCtx != nil {
		return b.getStoreCtx(ctx, owner, repo)
	}
	if b.getStore == nil {
		return nil, fmt.Errorf("store opener not configured")
	}
	return b.getStore(owner, repo)
}

// repoIDString encodes owner+repo as the string key passed through the githttp layer.
func repoIDString(owner, repo string) string { return owner + "\x00" + repo }

func splitRepoID(repoID string) (owner, repo string) {
	parts := strings.SplitN(repoID, "\x00", 2)
	if len(parts) != 2 {
		return repoID, ""
	}
	return parts[0], parts[1]
}

// InfoRefs writes the capability advertisement + ref list for svc to w.
// The outer service-announcement preamble is handled by the githttp.Handler.
func (b *orchardBackend) InfoRefs(ctx context.Context, repoID string, svc string, w io.Writer) error {
	owner, repo := splitRepoID(repoID)

	store, err := b.openStore(ctx, owner, repo)
	if err != nil {
		return fmt.Errorf("repository not found: %w", err)
	}

	refs, err := store.Refs.ListAll()
	if err != nil {
		// Empty repo — return empty ref list
		refs = map[string]object.Hash{}
	}

	numericRepoID, err := b.getRepo(ctx, owner, repo)
	if err != nil {
		return fmt.Errorf("repository not found: %w", err)
	}

	capabilities := advertisedCapabilities(svc)
	storageRefNames := make([]string, 0, len(refs))
	for name := range refs {
		storageRefNames = append(storageRefNames, name)
	}
	sort.Strings(storageRefNames)

	gitHashesByStorageRef := EnsureAllRefsMapped(ctx, b.db, numericRepoID, store, refs)

	first := true

	if svc == "git-upload-pack" && len(gitHashesByStorageRef) > 0 {
		headStorageRef := ""
		if repoMeta, err := b.db.GetRepository(ctx, owner, repo); err == nil {
			branch := strings.TrimSpace(repoMeta.DefaultBranch)
			if branch != "" {
				headStorageRef = normalizeGitRefName("refs/heads/" + branch)
			}
		}
		if headStorageRef == "" {
			headStorageRef = normalizeGitRefName("refs/heads/main")
		}
		headGitHash := ""
		if hash, ok := gitHashesByStorageRef[headStorageRef]; ok {
			headGitHash = hash
		} else {
			for _, candidate := range storageRefNames {
				if strings.HasPrefix(candidate, "heads/") {
					if hash, ok := gitHashesByStorageRef[candidate]; ok {
						headStorageRef = candidate
						headGitHash = hash
						break
					}
				}
			}
		}
		if headGitHash != "" {
			headRefName := advertiseGitRefName(headStorageRef)
			capsWithSymref := capabilities + " symref=HEAD:" + headRefName
			w.Write(githttp.PktLine(fmt.Sprintf("%s HEAD\x00%s\n", headGitHash, capsWithSymref)))
			first = false
		}
	}

	for _, name := range storageRefNames {
		gitHash, ok := gitHashesByStorageRef[name]
		if !ok {
			continue
		}
		refName := advertiseGitRefName(name)
		if first {
			w.Write(githttp.PktLine(fmt.Sprintf("%s %s\x00%s\n", gitHash, refName, capabilities)))
			first = false
		} else {
			w.Write(githttp.PktLine(fmt.Sprintf("%s %s\n", gitHash, refName)))
		}
	}

	if first {
		w.Write(githttp.PktLine(fmt.Sprintf("%s capabilities^{}\x00%s\n", strings.Repeat("0", 40), capabilities)))
	}

	w.Write(githttp.PktFlush())
	return nil
}

// ReceivePack reads a pkt-line command stream + packfile from r, stores incoming
// objects, updates refs, and writes a pkt-line status response to w.
func (b *orchardBackend) ReceivePack(ctx context.Context, repoID string, w io.Writer, r io.Reader) error {
	owner, repo := splitRepoID(repoID)

	store, err := b.openStore(ctx, owner, repo)
	if err != nil {
		return fmt.Errorf("repository not found: %w", err)
	}

	numericRepoID, err := b.getRepo(ctx, owner, repo)
	if err != nil {
		return fmt.Errorf("repository not found: %w", err)
	}

	br := bufio.NewReader(r)

	var updates []refUpdate
	shallowCommits := make(map[string]bool)
	useSideband := false
	firstCommand := true

	for {
		line, err := githttp.ReadPktLine(br)
		if err != nil {
			if isRequestTooLarge(err) {
				return writeReceivePackError(w, "request too large", useSideband)
			}
			return writeReceivePackError(w, "protocol error", useSideband)
		}
		if line == nil {
			break // flush
		}
		raw := strings.TrimRight(string(line), "\r\n")
		if strings.HasPrefix(raw, "shallow ") {
			if oid := strings.TrimSpace(strings.TrimPrefix(raw, "shallow ")); oid != "" {
				shallowCommits[oid] = true
			}
			continue
		}
		s := raw
		if firstCommand {
			payload, caps := githttp.SplitPktPayloadAndCapabilities(raw)
			s = payload
			useSideband = caps["side-band-64k"] || caps["side-band"]
			firstCommand = false
		}
		parts := strings.SplitN(s, " ", 3)
		if len(parts) != 3 {
			continue
		}
		updates = append(updates, refUpdate{
			oldHash:    GitHash(parts[0]),
			newHash:    GitHash(parts[1]),
			refName:    parts[2],
			storageRef: normalizeGitRefName(parts[2]),
		})
	}

	packData, err := io.ReadAll(io.LimitReader(br, maxPackWireBytes+1))
	if err != nil {
		if isRequestTooLarge(err) {
			return writeReceivePackError(w, "request too large", useSideband)
		}
		return writeReceivePackError(w, "read packfile error", useSideband)
	}
	if int64(len(packData)) > maxPackWireBytes {
		return writeReceivePackError(w, "packfile exceeds maximum allowed size", useSideband)
	}

	if len(packData) > 0 {
		baseObjectCache := make(map[string]PackfileObject)
		resolveBaseObject := func(baseGitHash string) (PackfileObject, bool, error) {
			if cached, ok := baseObjectCache[baseGitHash]; ok {
				return cached, true, nil
			}
			gotHash, err := b.db.GetGotHash(ctx, numericRepoID, baseGitHash)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return PackfileObject{}, false, nil
				}
				return PackfileObject{}, false, err
			}
			objType, data, err := store.Objects.Read(object.Hash(gotHash))
			if err != nil {
				return PackfileObject{}, false, err
			}
			gitType := gotTypeToPackType(objType)
			if raw, ok := readRawGitObject(store, packTypeToString(gitType), baseGitHash); ok {
				resolved := PackfileObject{Type: gitType, Data: raw}
				baseObjectCache[baseGitHash] = resolved
				return resolved, true, nil
			}
			gitData, err := convertGotToGitDataWithStore(store, object.Hash(gotHash), objType, data, store.Objects, ctx, b.db, numericRepoID)
			if err != nil {
				return PackfileObject{}, false, err
			}
			resolved := PackfileObject{Type: gitType, Data: gitData}
			baseObjectCache[baseGitHash] = resolved
			return resolved, true, nil
		}
		objects, err := ParsePackfileBytesWithBaseResolver(packData, resolveBaseObject)
		if err != nil {
			sendReceivePackResult(w, fmt.Sprintf("unpack error: %v", err), nil, nil, useSideband)
			return nil
		}

		knownGotByGit := make(map[string]string, len(objects))
		pendingMappings := make([]models.HashMapping, 0, len(objects))
		type treeModeRecord struct {
			gotTreeHash string
			modes       map[string]string
		}
		pendingTreeModes := make([]treeModeRecord, 0, len(objects))
		resolveGotHash := func(gitHash, mode string) (string, error) {
			if gotHash, ok := knownGotByGit[gitHash]; ok {
				return gotHash, nil
			}
			gotHash, err := b.db.GetGotHash(ctx, numericRepoID, gitHash)
			if err == nil {
				knownGotByGit[gitHash] = gotHash
				return gotHash, nil
			}
			if mode == "160000" && errors.Is(err, sql.ErrNoRows) {
				submoduleBlobHash, writeErr := store.Objects.WriteBlob(&object.Blob{Data: []byte("submodule " + gitHash + "\n")})
				if writeErr != nil {
					return "", writeErr
				}
				gotHash = string(submoduleBlobHash)
				knownGotByGit[gitHash] = gotHash
				pendingMappings = append(pendingMappings, models.HashMapping{
					RepoID: numericRepoID, GotHash: gotHash, GitHash: gitHash, ObjectType: "blob",
				})
				return gotHash, nil
			}
			return "", err
		}

		var deferred []PackfileObject
		for _, obj := range objects {
			gitHash := GitHash(gitHashRaw(obj.Type, obj.Data))

			switch obj.Type {
			case OBJ_BLOB:
				gotHash, err := store.Objects.WriteBlob(&object.Blob{Data: obj.Data})
				if err != nil {
					sendReceivePackResult(w, fmt.Sprintf("unpack error: write blob: %v", err), nil, nil, useSideband)
					return nil
				}
				knownGotByGit[string(gitHash)] = string(gotHash)
				pendingMappings = append(pendingMappings, models.HashMapping{
					RepoID: numericRepoID, GotHash: string(gotHash), GitHash: string(gitHash), ObjectType: "blob",
				})
			case OBJ_TREE, OBJ_COMMIT, OBJ_TAG:
				deferred = append(deferred, obj)
			}
		}

		for len(deferred) > 0 {
			progress := false
			nextDeferred := make([]PackfileObject, 0, len(deferred))

			for _, obj := range deferred {
				gitHash := GitHash(gitHashRaw(obj.Type, obj.Data))

				switch obj.Type {
				case OBJ_TREE:
					gotTree, treeModes, err := parseGitTree(obj.Data, resolveGotHash)
					if err != nil {
						if errors.Is(err, sql.ErrNoRows) {
							nextDeferred = append(nextDeferred, obj)
							continue
						}
						sendReceivePackResult(w, fmt.Sprintf("unpack error: parse tree: %v", err), nil, nil, useSideband)
						return nil
					}
					gotHash, err := store.Objects.WriteTree(gotTree)
					if err != nil {
						sendReceivePackResult(w, fmt.Sprintf("unpack error: write tree: %v", err), nil, nil, useSideband)
						return nil
					}
					if err := writeRawGitObject(store, string(gitHash), obj.Data); err != nil {
						sendReceivePackResult(w, fmt.Sprintf("unpack error: write raw tree: %v", err), nil, nil, useSideband)
						return nil
					}
					knownGotByGit[string(gitHash)] = string(gotHash)
					pendingMappings = append(pendingMappings, models.HashMapping{
						RepoID: numericRepoID, GotHash: string(gotHash), GitHash: string(gitHash), ObjectType: "tree",
					})
					pendingTreeModes = append(pendingTreeModes, treeModeRecord{
						gotTreeHash: string(gotHash),
						modes:       treeModes,
					})
					progress = true

				case OBJ_COMMIT:
					gotCommit, err := parseGitCommitWithOptions(obj.Data, func(gitHash string) (string, error) {
						return resolveGotHash(gitHash, "")
					}, shallowCommits[string(gitHash)])
					if err != nil {
						if errors.Is(err, sql.ErrNoRows) {
							nextDeferred = append(nextDeferred, obj)
							continue
						}
						sendReceivePackResult(w, fmt.Sprintf("unpack error: parse commit: %v", err), nil, nil, useSideband)
						return nil
					}
					gotHash, err := store.Objects.WriteCommit(gotCommit)
					if err != nil {
						sendReceivePackResult(w, fmt.Sprintf("unpack error: write commit: %v", err), nil, nil, useSideband)
						return nil
					}
					if err := writeRawGitObject(store, string(gitHash), obj.Data); err != nil {
						sendReceivePackResult(w, fmt.Sprintf("unpack error: write raw commit: %v", err), nil, nil, useSideband)
						return nil
					}
					knownGotByGit[string(gitHash)] = string(gotHash)
					pendingMappings = append(pendingMappings, models.HashMapping{
						RepoID: numericRepoID, GotHash: string(gotHash), GitHash: string(gitHash), ObjectType: "commit",
					})
					progress = true

				case OBJ_TAG:
					gotTag, err := parseGitTag(obj.Data, func(gitHash string) (string, error) {
						return resolveGotHash(gitHash, "")
					})
					if err != nil {
						if errors.Is(err, sql.ErrNoRows) {
							nextDeferred = append(nextDeferred, obj)
							continue
						}
						sendReceivePackResult(w, fmt.Sprintf("unpack error: parse tag: %v", err), nil, nil, useSideband)
						return nil
					}
					gotHash, err := store.Objects.WriteTag(gotTag)
					if err != nil {
						sendReceivePackResult(w, fmt.Sprintf("unpack error: write tag: %v", err), nil, nil, useSideband)
						return nil
					}
					if err := writeRawGitObject(store, string(gitHash), obj.Data); err != nil {
						sendReceivePackResult(w, fmt.Sprintf("unpack error: write raw tag: %v", err), nil, nil, useSideband)
						return nil
					}
					knownGotByGit[string(gitHash)] = string(gotHash)
					pendingMappings = append(pendingMappings, models.HashMapping{
						RepoID: numericRepoID, GotHash: string(gotHash), GitHash: string(gitHash), ObjectType: "tag",
					})
					progress = true
				}
			}

			if !progress {
				sendReceivePackResult(w, "unpack error: unresolved object dependencies", nil, nil, useSideband)
				return nil
			}
			deferred = nextDeferred
		}

		if err := b.db.SetHashMappings(ctx, pendingMappings); err != nil {
			sendReceivePackResult(w, fmt.Sprintf("unpack error: persist hash mappings: %v", err), nil, nil, useSideband)
			return nil
		}
		for _, tm := range pendingTreeModes {
			if err := b.db.SetGitTreeEntryModes(ctx, numericRepoID, tm.gotTreeHash, tm.modes); err != nil {
				sendReceivePackResult(w, fmt.Sprintf("unpack error: persist tree modes: %v", err), nil, nil, useSideband)
				return nil
			}
		}

		entityCommitMappings, err := b.extractEntitiesForCommits(ctx, store, numericRepoID, updates)
		if err != nil {
			sendReceivePackResult(w, fmt.Sprintf("unpack error: entity extraction: %v", err), nil, nil, useSideband)
			return nil
		}
		if len(entityCommitMappings) > 0 {
			if err := b.db.SetHashMappings(ctx, entityCommitMappings); err != nil {
				sendReceivePackResult(w, fmt.Sprintf("unpack error: persist entity commit mappings: %v", err), nil, nil, useSideband)
				return nil
			}
		}
	}

	refErrors := make(map[string]string, len(updates))
	for _, u := range updates {
		expectedOldGotHash, err := b.resolveExpectedOldGotHash(ctx, numericRepoID, u.oldHash)
		if err != nil {
			refErrors[u.refName] = err.Error()
			continue
		}
		expectedOldPtr := &expectedOldGotHash

		if string(u.newHash) == gitZeroHash40 {
			if b.validateRef != nil {
				if err := b.validateRef(ctx, owner, repo, numericRepoID, u.storageRef, expectedOldGotHash, ""); err != nil {
					refErrors[u.refName] = err.Error()
					continue
				}
			}
			if err := store.Refs.Update(u.storageRef, expectedOldPtr, nil); err != nil {
				var mismatch *gotstore.RefCASMismatchError
				if errors.As(err, &mismatch) {
					actualGit := b.gitHashForGotHash(ctx, numericRepoID, mismatch.Actual)
					refErrors[u.refName] = fmt.Sprintf("stale old hash (expected %s, got %s)", string(u.oldHash), actualGit)
					continue
				}
				refErrors[u.refName] = err.Error()
				continue
			}
			if b.postRefUpdate != nil {
				b.postRefUpdate(ctx, owner, repo, numericRepoID, u.storageRef, "")
			}
			continue
		}
		gotHash, err := b.db.GetGotHash(ctx, numericRepoID, string(u.newHash))
		if err != nil {
			refErrors[u.refName] = "missing object mapping"
			continue
		}
		newGotHash := object.Hash(gotHash)
		if b.validateRef != nil {
			if err := b.validateRef(ctx, owner, repo, numericRepoID, u.storageRef, expectedOldGotHash, newGotHash); err != nil {
				refErrors[u.refName] = err.Error()
				continue
			}
		}
		if b.indexLineage != nil {
			if err := b.indexLineage(ctx, numericRepoID, store, newGotHash); err != nil {
				refErrors[u.refName] = "lineage index failed"
				continue
			}
		}
		if err := store.Refs.Update(u.storageRef, expectedOldPtr, &newGotHash); err != nil {
			var mismatch *gotstore.RefCASMismatchError
			if errors.As(err, &mismatch) {
				actualGit := b.gitHashForGotHash(ctx, numericRepoID, mismatch.Actual)
				refErrors[u.refName] = fmt.Sprintf("stale old hash (expected %s, got %s)", string(u.oldHash), actualGit)
				continue
			}
			refErrors[u.refName] = err.Error()
			continue
		}
		if b.postRefUpdate != nil {
			b.postRefUpdate(ctx, owner, repo, numericRepoID, u.storageRef, newGotHash)
		}
	}

	sendReceivePackResult(w, "", updates, refErrors, useSideband)
	return nil
}

// UploadPack reads want/have negotiation from r, builds a packfile of missing
// objects, and writes the result to w.
func (b *orchardBackend) UploadPack(ctx context.Context, repoID string, w io.Writer, r io.Reader) error {
	owner, repo := splitRepoID(repoID)

	store, err := b.openStore(ctx, owner, repo)
	if err != nil {
		return fmt.Errorf("repository not found: %w", err)
	}

	numericRepoID, err := b.getRepo(ctx, owner, repo)
	if err != nil {
		return fmt.Errorf("repository not found: %w", err)
	}

	br := bufio.NewReader(r)

	var wants []GitHash
	var haves []GitHash
	useSideband := false
	firstWant := true

	for {
		line, err := githttp.ReadPktLine(br)
		if err != nil {
			if isRequestTooLarge(err) {
				sendUploadPackError(w, "request too large", useSideband)
				return nil
			}
			sendUploadPackError(w, "protocol error", useSideband)
			return nil
		}
		if line == nil {
			break
		}
		raw := strings.TrimRight(string(line), "\n")
		s := raw
		if firstWant && strings.HasPrefix(raw, "want ") {
			payload, caps := githttp.SplitPktPayloadAndCapabilities(raw)
			s = payload
			useSideband = caps["side-band-64k"] || caps["side-band"]
			firstWant = false
		}
		if strings.HasPrefix(s, "want ") {
			fields := strings.Fields(s)
			if len(fields) >= 2 {
				wants = append(wants, GitHash(fields[1]))
			}
		} else if strings.HasPrefix(s, "have ") {
			fields := strings.Fields(s)
			if len(fields) >= 2 {
				haves = append(haves, GitHash(fields[1]))
			}
		} else if s == "done" {
			break
		}
	}

	// Read post-flush negotiation lines (have <sha> ... done) so incremental
	// fetches exclude commits, trees, and blobs the client already possesses.
	statefulSSH := isStatefulSSHContext(ctx)
	sentNAK := false
	roundHaves := 0
	for {
		line, err := githttp.ReadPktLine(br)
		if err != nil {
			if isRequestTooLarge(err) {
				sendUploadPackError(w, "request too large", useSideband)
				return nil
			}
			break
		}
		if line == nil {
			if statefulSSH && roundHaves > 0 {
				_, _ = w.Write(githttp.PktLine("NAK\n"))
				roundHaves = 0
				sentNAK = true
			}
			continue
		}
		s := strings.TrimSpace(string(line))
		if strings.HasPrefix(s, "have ") {
			fields := strings.Fields(s)
			if len(fields) >= 2 {
				haves = append(haves, GitHash(fields[1]))
				roundHaves++
			}
			continue
		}
		if s == "done" {
			break
		}
	}

	haveSet := make(map[object.Hash]bool)
	for _, gh := range haves {
		if gotHash, err := b.db.GetGotHash(ctx, numericRepoID, string(gh)); err == nil && gotHash != "" {
			rootHave := object.Hash(gotHash)
			if haveSet[rootHave] {
				continue
			}
			// Expand reachable ancestors/trees/blobs of known have commits.
			if objs, walkErr := walkGotObjects(store.Objects, rootHave, func(cur object.Hash) bool {
				return haveSet[cur]
			}); walkErr == nil {
				for _, obj := range objs {
					haveSet[obj] = true
				}
			} else {
				haveSet[rootHave] = true
			}
		}
	}

	var packObjects []PackfileObject
	var uploadErr *uploadPackError
	sentGot := make(map[object.Hash]bool)
	sentGit := make(map[string]bool)

	for _, wantGitHash := range wants {
		gotHash, err := b.db.GetGotHash(ctx, numericRepoID, string(wantGitHash))
		if err != nil {
			continue
		}

		missing, err := walkGotObjects(store.Objects, object.Hash(gotHash), func(h object.Hash) bool {
			if haveSet[h] {
				return true
			}
			if string(h) == gotHash && !sentGit[string(wantGitHash)] {
				return false
			}
			return sentGot[h]
		})
		if err != nil {
			uploadErr = &uploadPackError{http.StatusUnprocessableEntity, fmt.Sprintf("invalid object graph: %v", err), useSideband}
			break
		}

		for _, m := range missing {
			objType, data, err := store.Objects.Read(m)
			if err != nil {
				uploadErr = &uploadPackError{http.StatusUnprocessableEntity, fmt.Sprintf("read object %s: %v", m, err), useSideband}
				break
			}
			gitType := gotTypeToPackType(objType)
			var gitData []byte
			if string(m) == gotHash {
				if raw, ok := readRawGitObject(store, packTypeToString(gitType), string(wantGitHash)); ok {
					gitData = raw
				}
			}
			if gitData == nil {
				if sentGot[m] {
					continue
				}
				gitData, err = convertGotToGitDataWithStore(store, m, objType, data, store.Objects, ctx, b.db, numericRepoID)
				if err != nil {
					uploadErr = &uploadPackError{http.StatusUnprocessableEntity, fmt.Sprintf("convert object %s to git: %v", m, err), useSideband}
					break
				}
			}
			gitID := gitHashRaw(gitType, gitData)
			if sentGit[gitID] {
				sentGot[m] = true
				continue
			}
			sentGit[gitID] = true
			sentGot[m] = true
			packObjects = append(packObjects, PackfileObject{Type: gitType, Data: gitData})
			// Ensure every raw Git tree/parent/child referenced by a preserved
			// Git commit or tree is also emitted by its exact Git SHA-1 (covering
			// mode-only Git tree changes that share one native Graft tree hash).
			if gitType == OBJ_COMMIT || gitType == OBJ_TREE {
				appendReachableRawGitObjects(store, gitType, gitData, sentGit, &packObjects)
			}
		}
		if uploadErr != nil {
			break
		}
	}

	if uploadErr != nil {
		// No bytes have been written to w yet. Return an HTTPError so the handler
		// can set the correct HTTP status, then write the pkt-line error body.
		return &githttp.HTTPError{
			Status:      uploadErr.status,
			Message:     uploadErr.msg,
			UseSideband: uploadErr.useSideband,
		}
	}

	if !sentNAK {
		w.Write(githttp.PktLine("NAK\n"))
	}

	if len(packObjects) == 0 {
		return nil
	}

	packData, err := BuildPackfile(packObjects)
	if err != nil {
		// NAK already written; can't change HTTP status, just write protocol error.
		sendUploadPackError(w, fmt.Sprintf("build packfile: %v", err), useSideband)
		return nil
	}

	if useSideband {
		if err := githttp.WriteSideband(w, 1, packData); err != nil {
			return nil
		}
		w.Write(githttp.PktFlush())
		return nil
	}
	w.Write(packData)
	return nil
}

type uploadPackError struct {
	status      int
	msg         string
	useSideband bool
}

func (b *orchardBackend) resolveExpectedOldGotHash(ctx context.Context, repoID int64, oldGitHash GitHash) (object.Hash, error) {
	if string(oldGitHash) == gitZeroHash40 {
		return "", nil
	}
	gotHash, err := b.db.GetGotHash(ctx, repoID, string(oldGitHash))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("missing old object mapping")
		}
		return "", fmt.Errorf("resolve old ref mapping: %w", err)
	}
	return object.Hash(gotHash), nil
}

func (b *orchardBackend) gitHashForGotHash(ctx context.Context, repoID int64, gotHash object.Hash) string {
	if gotHash == "" {
		return gitZeroHash40
	}
	gitHash, err := b.db.GetGitHash(ctx, repoID, string(gotHash))
	if err != nil {
		return "unknown"
	}
	return gitHash
}

func (b *orchardBackend) extractEntitiesForCommits(ctx context.Context, store *gotstore.RepoStore, repoID int64, updates []refUpdate) ([]models.HashMapping, error) {
	overrides := make([]models.HashMapping, 0, len(updates))
	for _, u := range updates {
		if string(u.newHash) == strings.Repeat("0", 40) {
			continue
		}
		gotHash, err := b.db.GetGotHash(ctx, repoID, string(u.newHash))
		if err != nil {
			continue
		}
		newCommitHash, changed, err := b.rewriteCommitWithEntities(ctx, store, repoID, object.Hash(gotHash))
		if err != nil {
			return nil, err
		}
		if !changed {
			continue
		}
		overrides = append(overrides, models.HashMapping{
			RepoID:     repoID,
			GotHash:    string(newCommitHash),
			GitHash:    string(u.newHash),
			ObjectType: "commit",
		})
	}
	return overrides, nil
}

func (b *orchardBackend) rewriteCommitWithEntities(ctx context.Context, store *gotstore.RepoStore, repoID int64, commitHash object.Hash) (object.Hash, bool, error) {
	commit, err := store.Objects.ReadCommit(commitHash)
	if err != nil {
		return "", false, err
	}
	newTreeHash, changed, err := b.rewriteTreeWithEntities(ctx, store, repoID, commit.TreeHash, "")
	if err != nil {
		return "", false, err
	}
	if !changed {
		return commitHash, false, nil
	}
	updatedCommit := *commit
	updatedCommit.TreeHash = newTreeHash
	newCommitHash, err := store.Objects.WriteCommit(&updatedCommit)
	if err != nil {
		return "", false, err
	}
	return newCommitHash, true, nil
}

func (b *orchardBackend) rewriteTreeWithEntities(ctx context.Context, store *gotstore.RepoStore, repoID int64, treeHash object.Hash, prefix string) (object.Hash, bool, error) {
	tree, err := store.Objects.ReadTree(treeHash)
	if err != nil {
		return "", false, err
	}
	modeMap, _ := b.db.GetGitTreeEntryModes(ctx, repoID, string(treeHash))

	changed := false
	updatedEntries := make([]object.TreeEntry, len(tree.Entries))
	for i, e := range tree.Entries {
		entry := e
		fullPath := e.Name
		if prefix != "" {
			fullPath = prefix + "/" + e.Name
		}
		if e.IsDir {
			newSubtreeHash, subtreeChanged, err := b.rewriteTreeWithEntities(ctx, store, repoID, e.SubtreeHash, fullPath)
			if err != nil {
				return "", false, err
			}
			if subtreeChanged {
				entry.SubtreeHash = newSubtreeHash
				changed = true
			}
		} else if e.EntityListHash == "" {
			mode := modeMap[e.Name]
			if mode != "" && mode != "100644" && mode != "100755" {
				updatedEntries[i] = entry
				continue
			}
			if langEntry := grammars.DetectLanguage(fullPath); langEntry != nil {
				if entity.ShouldSkipExtraction(langEntry.Name, gitinteropBlobSize(store.Objects, e.BlobHash), false) {
					updatedEntries[i] = entry
					continue
				}
			}
			entityListHash, ok, err := entityutil.ExtractAndWriteEntityList(store.Objects, fullPath, e.BlobHash)
			if err != nil {
				return "", false, err
			}
			if ok {
				entry.EntityListHash = entityListHash
				changed = true
			}
		}
		updatedEntries[i] = entry
	}

	if !changed {
		return treeHash, false, nil
	}
	newTreeHash, err := store.Objects.WriteTree(&object.TreeObj{Entries: updatedEntries})
	if err != nil {
		return "", false, err
	}
	if originalGitHash, err := b.db.GetGitHash(ctx, repoID, string(treeHash)); err == nil {
		if err := b.db.SetHashMapping(ctx, &models.HashMapping{
			RepoID:     repoID,
			GotHash:    string(newTreeHash),
			GitHash:    originalGitHash,
			ObjectType: "tree",
		}); err != nil {
			return "", false, err
		}
	}
	if modes, err := b.db.GetGitTreeEntryModes(ctx, repoID, string(treeHash)); err == nil && len(modes) > 0 {
		_ = b.db.SetGitTreeEntryModes(ctx, repoID, string(newTreeHash), modes)
	}
	return newTreeHash, true, nil
}

// --- response helpers ---

func sendUploadPackError(w io.Writer, errMsg string, useSideband bool) {
	if useSideband {
		if err := githttp.WriteSideband(w, 3, []byte(errMsg+"\n")); err == nil {
			w.Write(githttp.PktFlush())
			return
		}
	}
	w.Write(githttp.PktLine(fmt.Sprintf("ERR %s\n", errMsg)))
}

func sendReceivePackResult(w io.Writer, errMsg string, updates []refUpdate, refErrors map[string]string, useSideband bool) {
	if errMsg != "" {
		msg := strings.TrimPrefix(errMsg, "unpack ")
		writeReceivePackLine(w, fmt.Sprintf("unpack %s\n", msg), useSideband)
	} else {
		writeReceivePackLine(w, "unpack ok\n", useSideband)
		for _, u := range updates {
			if msg, failed := refErrors[u.refName]; failed && msg != "" {
				writeReceivePackLine(w, fmt.Sprintf("ng %s %s\n", u.refName, msg), useSideband)
				continue
			}
			writeReceivePackLine(w, fmt.Sprintf("ok %s\n", u.refName), useSideband)
		}
	}
	if useSideband {
		_, _ = w.Write(githttp.SidebandPacket(1, githttp.PktFlush()))
	}
	w.Write(githttp.PktFlush())
}

func writeReceivePackLine(w io.Writer, line string, useSideband bool) {
	if useSideband {
		_, _ = w.Write(githttp.SidebandPacket(1, githttp.PktLine(line)))
		return
	}
	_, _ = w.Write(githttp.PktLine(line))
}

func writeReceivePackError(w io.Writer, msg string, useSideband bool) error {
	sendReceivePackResult(w, msg, nil, nil, useSideband)
	return nil
}

// authorizeWithRepoIDString wraps the legacy authorize func into the githttp.Hooks.Authorize signature.
func authorizeWithRepoIDString(
	authorize func(r *http.Request, owner, repo string, write bool) (int, error),
	openStore func(ctx context.Context, owner, repo string) (*gotstore.RepoStore, error),
) func(r *http.Request, owner, repo string, write bool) (string, int, error) {
	return func(r *http.Request, owner, repo string, write bool) (string, int, error) {
		if authorize == nil {
			return repoIDString(owner, repo), 0, nil
		}
		status, err := authorize(r, owner, repo, write)
		if err != nil {
			// Check if repo exists to return 403 instead of 404.
			if status == http.StatusNotFound && openStore != nil {
				if store, storeErr := openStore(r.Context(), owner, repo); storeErr == nil && store != nil {
					status = http.StatusForbidden
					err = errors.New(http.StatusText(http.StatusForbidden))
				}
			}
			return "", status, err
		}
		return repoIDString(owner, repo), 0, nil
	}
}
