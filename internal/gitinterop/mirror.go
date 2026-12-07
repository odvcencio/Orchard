package gitinterop

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/pkg/githttp"
)

// PushMirrorStats summarizes the outcome of pushing local refs to a remote mirror.
type PushMirrorStats struct {
	RefsUpdated   int
	ObjectsPushed int
	UpToDate      bool
}

// EnsureGitMapping guarantees that rootGotHash and every reachable Graft object
// beneath it has a deterministic Git SHA-1 mapping stored in db. If rootGotHash
// is already mapped, this is a single DB lookup.
func EnsureGitMapping(ctx context.Context, db database.DB, repoID int64, store *object.Store, rootGotHash object.Hash) (string, error) {
	if rootGotHash == "" {
		return "", nil
	}
	if existing, err := db.GetGitHash(ctx, repoID, string(rootGotHash)); err == nil && existing != "" {
		return existing, nil
	}

	cache := make(map[object.Hash]string)
	var pending []models.HashMapping

	var ensure func(h object.Hash) (string, error)
	ensure = func(h object.Hash) (string, error) {
		if h == "" {
			return "", nil
		}
		if gh, ok := cache[h]; ok {
			return gh, nil
		}
		if existing, err := db.GetGitHash(ctx, repoID, string(h)); err == nil && existing != "" {
			cache[h] = existing
			return existing, nil
		}

		objType, rawData, err := store.Read(h)
		if err != nil {
			return "", fmt.Errorf("read graft object %s: %w", h, err)
		}

		var gitHash GitHash
		var objTypeName string
		switch objType {
		case object.TypeBlob:
			gitHash, _ = GotToGitBlob(rawData)
			objTypeName = GitTypeBlob

		case object.TypeTree:
			tree, err := object.UnmarshalTree(rawData)
			if err != nil {
				return "", fmt.Errorf("unmarshal tree %s: %w", h, err)
			}
			entryHashes := make(map[string]GitHash, len(tree.Entries))
			for _, e := range tree.Entries {
				child := e.BlobHash
				if e.IsDir {
					child = e.SubtreeHash
				}
				childGit, err := ensure(child)
				if err != nil {
					return "", err
				}
				entryHashes[e.Name] = GitHash(childGit)
			}
			modeMap, _ := db.GetGitTreeEntryModes(ctx, repoID, string(h))
			gitHash, _ = GotToGitTree(tree, entryHashes, modeMap)
			objTypeName = GitTypeTree

		case object.TypeCommit:
			commit, err := object.UnmarshalCommit(rawData)
			if err != nil {
				return "", fmt.Errorf("unmarshal commit %s: %w", h, err)
			}
			treeGit, err := ensure(commit.TreeHash)
			if err != nil {
				return "", err
			}
			parentGits := make([]GitHash, 0, len(commit.Parents))
			for _, p := range commit.Parents {
				pGit, err := ensure(p)
				if err != nil {
					return "", err
				}
				parentGits = append(parentGits, GitHash(pGit))
			}
			gitHash, _ = GotToGitCommit(commit, GitHash(treeGit), parentGits)
			objTypeName = GitTypeCommit

		case object.TypeTag:
			tag, err := object.UnmarshalTag(rawData)
			if err != nil {
				return "", fmt.Errorf("unmarshal tag %s: %w", h, err)
			}
			targetGit, err := ensure(tag.TargetHash)
			if err != nil {
				return "", err
			}
			tagGitData := rewriteTagObjectHeader(tag.Data, targetGit)
			gitHash = GitHashBytes(GitTypeTag, tagGitData)
			objTypeName = GitTypeTag

		default:
			return "", fmt.Errorf("unsupported graft object type %q", objType)
		}

		ghStr := string(gitHash)
		cache[h] = ghStr
		pending = append(pending, models.HashMapping{
			RepoID:     repoID,
			GotHash:    string(h),
			GitHash:    ghStr,
			ObjectType: objTypeName,
		})
		return ghStr, nil
	}

	rootGit, err := ensure(rootGotHash)
	if err != nil {
		return "", err
	}
	if len(pending) > 0 {
		if err := db.SetHashMappings(ctx, pending); err != nil {
			return "", fmt.Errorf("persist git hash mappings: %w", err)
		}
	}
	return rootGit, nil
}

func rewriteTagObjectHeader(tagData []byte, targetGitHash string) []byte {
	lines := strings.Split(string(tagData), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "object ") {
			lines[i] = "object " + targetGitHash
			break
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// PushMirrorToRemote pushes all local branch (heads/*) and tag (tags/*) refs
// from an Orchard RepoStore to a Git Smart HTTP remote (e.g. GitHub, GitLab,
// or another Orchard instance).
func PushMirrorToRemote(
	ctx context.Context,
	store *gotstore.RepoStore,
	db database.DB,
	repoID int64,
	remoteURL string,
	authToken string,
	httpClient *http.Client,
) (PushMirrorStats, error) {
	if store == nil {
		return PushMirrorStats{}, errors.New("repository store is nil")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(remoteURL), "/")
	if baseURL == "" {
		return PushMirrorStats{}, errors.New("remote_url is empty")
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 2 * time.Minute}
	}

	// 1. Discover remote refs via GET /info/refs?service=git-receive-pack.
	remoteRefs, remoteCaps, err := fetchRemoteReceiveRefs(ctx, httpClient, baseURL, authToken)
	if err != nil {
		return PushMirrorStats{}, fmt.Errorf("discover remote refs: %w", err)
	}

	// 2. Collect local branch/tag refs and ensure Git SHA-1 mappings exist.
	localRefs, err := store.Refs.ListAll()
	if err != nil {
		return PushMirrorStats{}, fmt.Errorf("list local refs: %w", err)
	}

	type mirrorRefUpdate struct {
		refName    string
		oldGitHash string
		newGitHash string
		newGotHash object.Hash
	}

	var refNames []string
	for name := range localRefs {
		if strings.HasPrefix(name, "heads/") || strings.HasPrefix(name, "tags/") {
			refNames = append(refNames, name)
		}
	}
	sort.Strings(refNames)

	var updates []mirrorRefUpdate
	localFullRefs := make(map[string]bool, len(refNames))
	for _, storageRef := range refNames {
		gotHash := localRefs[storageRef]
		if gotHash == "" {
			continue
		}
		gitHash, err := EnsureGitMapping(ctx, db, repoID, store.Objects, gotHash)
		if err != nil {
			return PushMirrorStats{}, fmt.Errorf("map ref %s: %w", storageRef, err)
		}
		fullRef := advertiseGitRefName(storageRef)
		localFullRefs[fullRef] = true
		oldGit := remoteRefs[fullRef]
		if oldGit == "" {
			oldGit = gitZeroHash40
		}
		if oldGit == gitHash {
			continue
		}
		updates = append(updates, mirrorRefUpdate{
			refName:    fullRef,
			oldGitHash: oldGit,
			newGitHash: gitHash,
			newGotHash: gotHash,
		})
	}

	// Propagate local branch/tag deletions to remotes that support delete-refs
	// so mirrors converge instead of keeping deleted branches/tags forever.
	// Guard against catastrophic mirror wipes if the local store appears
	// completely empty (e.g. unmounted volume or storage fault) while remote
	// still has refs.
	if remoteCaps["delete-refs"] && len(localFullRefs) > 0 {
		var remoteRefNames []string
		for refName := range remoteRefs {
			if (strings.HasPrefix(refName, "refs/heads/") || strings.HasPrefix(refName, "refs/tags/")) && !localFullRefs[refName] {
				remoteRefNames = append(remoteRefNames, refName)
			}
		}
		sort.Strings(remoteRefNames)
		for _, refName := range remoteRefNames {
			updates = append(updates, mirrorRefUpdate{
				refName:    refName,
				oldGitHash: remoteRefs[refName],
				newGitHash: gitZeroHash40,
			})
		}
	}

	if len(updates) == 0 {
		return PushMirrorStats{UpToDate: true}, nil
	}

	// 3. Collect Graft objects reachable from updated refs, stopping at any
	//    object whose Git SHA-1 is already advertised by the remote.
	remoteHaveGot := make(map[object.Hash]bool, len(remoteRefs))
	for _, remoteGitSHA := range remoteRefs {
		if gotHash, err := db.GetGotHash(ctx, repoID, remoteGitSHA); err == nil && gotHash != "" {
			remoteHaveGot[object.Hash(gotHash)] = true
		}
	}

	// Expand remote-have commits/trees slightly so common ancestors are skipped cleanly.
	haveSet := make(map[object.Hash]bool, len(remoteHaveGot))
	for h := range remoteHaveGot {
		objs, walkErr := walkGotObjects(store.Objects, h, func(cur object.Hash) bool {
			return haveSet[cur]
		})
		if walkErr == nil {
			for _, obj := range objs {
				haveSet[obj] = true
			}
		} else {
			haveSet[h] = true
		}
	}

	seenSend := make(map[object.Hash]bool)
	var toSend []object.Hash
	hasNonDelete := false
	for _, u := range updates {
		if u.newGitHash == gitZeroHash40 || u.newGotHash == "" {
			continue
		}
		hasNonDelete = true
		objs, err := walkGotObjects(store.Objects, u.newGotHash, func(h object.Hash) bool {
			return haveSet[h] || seenSend[h]
		})
		if err != nil {
			return PushMirrorStats{}, fmt.Errorf("walk objects for %s: %w", u.refName, err)
		}
		for _, h := range objs {
			if !seenSend[h] {
				seenSend[h] = true
				toSend = append(toSend, h)
			}
		}
	}

	var packData []byte
	packObjects := make([]PackfileObject, 0, len(toSend))
	if hasNonDelete {
		for _, h := range toSend {
			objType, data, err := store.Objects.Read(h)
			if err != nil {
				return PushMirrorStats{}, fmt.Errorf("read object %s: %w", h, err)
			}
			gitData, err := convertGotToGitDataWithStore(store, h, objType, data, store.Objects, ctx, db, repoID)
			if err != nil {
				return PushMirrorStats{}, fmt.Errorf("convert object %s: %w", h, err)
			}
			packObjects = append(packObjects, PackfileObject{
				Type: gotTypeToPackType(objType),
				Data: gitData,
			})
		}

		packData, err = BuildPackfile(packObjects)
		if err != nil {
			return PushMirrorStats{}, fmt.Errorf("build packfile: %w", err)
		}
	}

	// 4. Build git-receive-pack request body: pkt-line commands + flush + optional packfile.
	var body bytes.Buffer
	var reqCaps []string
	if remoteCaps["report-status"] {
		reqCaps = append(reqCaps, "report-status")
	}
	if remoteCaps["side-band-64k"] {
		reqCaps = append(reqCaps, "side-band-64k")
	}
	reqCaps = append(reqCaps, "agent=orchard-mirror/1.0")

	expectedRefs := make([]string, 0, len(updates))
	for i, u := range updates {
		expectedRefs = append(expectedRefs, u.refName)
		if i == 0 {
			body.Write(githttp.PktLine(fmt.Sprintf("%s %s %s\x00%s\n", u.oldGitHash, u.newGitHash, u.refName, strings.Join(reqCaps, " "))))
		} else {
			body.Write(githttp.PktLine(fmt.Sprintf("%s %s %s\n", u.oldGitHash, u.newGitHash, u.refName)))
		}
	}
	body.Write(githttp.PktFlush())
	if len(packData) > 0 {
		body.Write(packData)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/git-receive-pack", &body)
	if err != nil {
		return PushMirrorStats{}, err
	}
	req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	req.Header.Set("Accept", "application/x-git-receive-pack-result")
	req.Header.Set("User-Agent", "git/2.43.0 orchard-mirror/1.0")
	if authToken != "" {
		req.SetBasicAuth("x-access-token", authToken)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return PushMirrorStats{}, fmt.Errorf("post git-receive-pack: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return PushMirrorStats{}, fmt.Errorf("read git-receive-pack response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return PushMirrorStats{}, fmt.Errorf("remote rejected push (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	if err := parseReceivePackReport(respBytes, remoteCaps["side-band-64k"], remoteCaps["report-status"], expectedRefs); err != nil {
		return PushMirrorStats{}, err
	}

	return PushMirrorStats{
		RefsUpdated:   len(updates),
		ObjectsPushed: len(packObjects),
	}, nil
}

func fetchRemoteReceiveRefs(ctx context.Context, client *http.Client, baseURL, authToken string) (map[string]string, map[string]bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/info/refs?service=git-receive-pack", nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "git/2.43.0 orchard-mirror/1.0")
	if authToken != "" {
		req.SetBasicAuth("x-access-token", authToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	refs := make(map[string]string)
	caps := make(map[string]bool)
	br := bufio.NewReader(resp.Body)
	firstRef := true
	for {
		line, err := githttp.ReadPktLine(br)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("parse info/refs pkt-line: %w", err)
		}
		if line == nil {
			// Flush packet (separates `# service=git-receive-pack` header from ref list, or ends stream).
			continue
		}
		s := strings.TrimRight(string(line), "\n")
		if strings.HasPrefix(s, "#") {
			continue
		}
		if firstRef {
			var parsedCaps map[string]bool
			s, parsedCaps = githttp.SplitPktPayloadAndCapabilities(s)
			for k, v := range parsedCaps {
				caps[k] = v
			}
			firstRef = false
		}
		parts := strings.SplitN(s, " ", 2)
		if len(parts) != 2 {
			continue
		}
		sha, refName := parts[0], parts[1]
		if sha == gitZeroHash40 || refName == "capabilities^{}" {
			continue
		}
		refs[refName] = sha
	}
	return refs, caps, nil
}

func parseReceivePackReport(respBytes []byte, sideband, reportStatus bool, expectedRefs []string) error {
	if len(respBytes) == 0 {
		if reportStatus {
			return fmt.Errorf("remote returned empty receive-pack status report")
		}
		return nil
	}
	// If side-band-64k was negotiated, unwrap band 1 (status stream) and collect band 3 errors.
	statusBytes := respBytes
	if sideband {
		var band1 bytes.Buffer
		var band3Errs []string
		br := bufio.NewReader(bytes.NewReader(respBytes))
		for {
			pkt, err := githttp.ReadPktLine(br)
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("truncated sideband receive-pack response: %w", err)
			}
			if pkt == nil {
				continue
			}
			if len(pkt) == 0 {
				continue
			}
			switch pkt[0] {
			case 1:
				band1.Write(pkt[1:])
			case 3:
				band3Errs = append(band3Errs, strings.TrimSpace(string(pkt[1:])))
			}
		}
		if len(band3Errs) > 0 {
			return fmt.Errorf("remote error: %s", strings.Join(band3Errs, "; "))
		}
		if band1.Len() > 0 {
			statusBytes = band1.Bytes()
		} else if reportStatus {
			return fmt.Errorf("remote sideband response omitted status channel")
		}
	}

	br := bufio.NewReader(bytes.NewReader(statusBytes))
	var failures []string
	sawUnpackOK := false
	ackedRefs := make(map[string]bool, len(expectedRefs))
	for {
		pkt, err := githttp.ReadPktLine(br)
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("malformed receive-pack status report: %w", err)
		}
		if pkt == nil {
			continue
		}
		line := strings.TrimSpace(string(pkt))
		switch {
		case line == "unpack ok":
			sawUnpackOK = true
		case strings.HasPrefix(line, "unpack "):
			failures = append(failures, line)
		case strings.HasPrefix(line, "ok "):
			ackedRefs[strings.TrimSpace(strings.TrimPrefix(line, "ok "))] = true
		case strings.HasPrefix(line, "ng "):
			failures = append(failures, line)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("remote rejected update: %s", strings.Join(failures, "; "))
	}
	if reportStatus {
		if !sawUnpackOK {
			return fmt.Errorf("remote status report missing 'unpack ok'")
		}
		var missing []string
		for _, refName := range expectedRefs {
			if !ackedRefs[refName] {
				missing = append(missing, refName)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("remote status report missing confirmation for refs: %s", strings.Join(missing, ", "))
		}
	}
	return nil
}

// EnsureAllRefsMapped lazily maps any unmapped local refs in store so Git Smart
// HTTP (git ls-remote / git clone) advertises them even when pushed via Graft.
func EnsureAllRefsMapped(ctx context.Context, db database.DB, repoID int64, store *gotstore.RepoStore, refs map[string]object.Hash) map[string]string {
	out := make(map[string]string, len(refs))
	for name, gotHash := range refs {
		if gotHash == "" {
			continue
		}
		gitHash, err := db.GetGitHash(ctx, repoID, string(gotHash))
		if err == nil && gitHash != "" {
			out[name] = gitHash
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) && err != nil {
			continue
		}
		if !strings.HasPrefix(name, "heads/") && !strings.HasPrefix(name, "tags/") {
			continue
		}
		if mapped, mapErr := EnsureGitMapping(ctx, db, repoID, store.Objects, gotHash); mapErr == nil && mapped != "" {
			out[name] = mapped
		}
	}
	return out
}
