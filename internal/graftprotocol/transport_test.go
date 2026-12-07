package gotprotocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/graft/pkg/remote"
	"github.com/odvcencio/graft/pkg/tqindex"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/pkg/grafthttp"
)

func TestPushObjectsAcceptsCommitWithMissingTreeUntilRefUpdate(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	commit := &object.CommitObj{
		TreeHash:  object.Hash("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "bad commit",
	}
	commitData := object.MarshalCommit(commit)
	commitHash := object.HashObject(object.TypeCommit, commitData)

	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(map[string]any{
		"type": "commit",
		"data": commitData,
	}); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/graft/alice/repo/objects", &body)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for dangling commit upload, got %d", resp.StatusCode)
	}
	if !store.Objects.Has(commitHash) {
		t.Fatalf("dangling commit object should be persisted until ref update")
	}

	updateBody, err := json.Marshal(map[string]string{"heads/main": string(commitHash)})
	if err != nil {
		t.Fatal(err)
	}
	refResp, err := http.Post(ts.URL+"/graft/alice/repo/refs", "application/json", bytes.NewReader(updateBody))
	if err != nil {
		t.Fatal(err)
	}
	defer refResp.Body.Close()
	if refResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when updating ref to dangling commit, got %d", refResp.StatusCode)
	}
}

func TestPushObjectsRejectsProvidedHashMismatch(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	blobData := object.MarshalBlob(&object.Blob{Data: []byte("hello\n")})
	computed := object.HashObject(object.TypeBlob, blobData)

	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(map[string]any{
		"hash": strings.Repeat("a", 64),
		"type": "blob",
		"data": blobData,
	}); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/graft/alice/repo/objects", &body)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var respBody bytes.Buffer
	if _, err := respBody.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for hash mismatch, got %d", resp.StatusCode)
	}
	if !strings.Contains(respBody.String(), "hash mismatch") {
		t.Fatalf("expected hash mismatch error, got %q", respBody.String())
	}
	if store.Objects.Has(computed) {
		t.Fatalf("mismatched object should not be persisted")
	}
}

func TestPushObjectsAcceptsTagWithMissingTarget(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	targetHash := object.Hash(strings.Repeat("a", 64))
	tagData := object.MarshalTag(&object.TagObj{
		TargetHash: targetHash,
		Data: []byte("object " + string(targetHash) + "\n" +
			"type commit\n" +
			"tag v1.0.0\n\nrelease\n"),
	})
	tagHash := object.HashObject(object.TypeTag, tagData)

	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(map[string]any{
		"type": "tag",
		"data": tagData,
	}); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/graft/alice/repo/objects", &body)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for tag with missing target, got %d", resp.StatusCode)
	}
	if !store.Objects.Has(tagHash) {
		t.Fatalf("tag object should be persisted even when target is missing")
	}
}

func TestUpdateRefsKeepsOriginalCommitHash(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\n\nfunc ProcessOrder() int { return 1 }\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: "main.go", BlobHash: blobHash},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "initial",
	})
	if err != nil {
		t.Fatal(err)
	}

	updateBody, err := json.Marshal(map[string]string{"heads/main": string(commitHash)})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/graft/alice/repo/refs", "application/json", bytes.NewReader(updateBody))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 updating refs, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	headHash, err := store.Refs.Get("heads/main")
	if err != nil {
		t.Fatal(err)
	}
	if headHash != commitHash {
		t.Fatalf("expected ref to keep original commit hash %s, got %s", commitHash, headHash)
	}
}

func TestWalkObjectsIncludesEntitiesFromEntityList(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	entityBody := []byte("func ProcessOrder() int { return 1 }")
	entityHash, err := store.Objects.WriteEntity(&object.EntityObj{
		Kind:     "declaration",
		Name:     "ProcessOrder",
		DeclKind: "function",
		Body:     entityBody,
		BodyHash: object.HashBytes(entityBody),
	})
	if err != nil {
		t.Fatal(err)
	}
	entityListHash, err := store.Objects.WriteEntityList(&object.EntityListObj{
		Language:   "go",
		Path:       "main.go",
		EntityRefs: []object.Hash{entityHash},
	})
	if err != nil {
		t.Fatal(err)
	}
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: "main.go", BlobHash: blobHash, EntityListHash: entityListHash},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "initial",
	})
	if err != nil {
		t.Fatal(err)
	}

	all, err := grafthttp.WalkObjects(store.Objects, commitHash, func(object.Hash) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if !containsHash(all, entityHash) {
		t.Fatalf("expected walk to include entity object %s", entityHash)
	}
}

func TestWalkObjectsTraversesTagTarget(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("hello\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "README.md", BlobHash: blobHash}},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}
	tagHash, err := store.Objects.WriteTag(&object.TagObj{
		TargetHash: commitHash,
		Data: []byte("object " + string(commitHash) + "\n" +
			"type commit\n" +
			"tag v1.0.0\n\nrelease\n"),
	})
	if err != nil {
		t.Fatal(err)
	}

	objs, err := grafthttp.WalkObjects(store.Objects, tagHash, func(object.Hash) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []object.Hash{tagHash, commitHash, treeHash, blobHash} {
		if !containsHash(objs, want) {
			t.Fatalf("expected walk to include %s", want)
		}
	}
}

func TestBatchObjectsUsesWantHaveNegotiation(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("hello\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "README.md", BlobHash: blobHash}},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	reqBody, err := json.Marshal(map[string]any{
		"wants": []string{string(commitHash)},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/graft/alice/repo/objects/batch", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for batch fetch, got %d", resp.StatusCode)
	}
	var first struct {
		Objects []struct {
			Hash string `json:"hash"`
			Type string `json:"type"`
			Data []byte `json:"data"`
		} `json:"objects"`
		Truncated bool `json:"truncated"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&first); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if first.Truncated {
		t.Fatalf("did not expect truncated batch for tiny repo")
	}
	if !containsHashString(first.Objects, string(commitHash)) ||
		!containsHashString(first.Objects, string(treeHash)) ||
		!containsHashString(first.Objects, string(blobHash)) {
		t.Fatalf("expected batch objects to include commit/tree/blob, got %+v", first.Objects)
	}

	reqBody, err = json.Marshal(map[string]any{
		"wants": []string{string(commitHash)},
		"haves": []string{string(treeHash), string(blobHash)},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err = http.Post(ts.URL+"/graft/alice/repo/objects/batch", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for batch fetch with haves, got %d", resp.StatusCode)
	}
	var second struct {
		Objects []struct {
			Hash string `json:"hash"`
			Type string `json:"type"`
			Data []byte `json:"data"`
		} `json:"objects"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&second); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !containsHashString(second.Objects, string(commitHash)) {
		t.Fatalf("expected commit hash in second batch, got %+v", second.Objects)
	}
	if containsHashString(second.Objects, string(treeHash)) || containsHashString(second.Objects, string(blobHash)) {
		t.Fatalf("expected haves to suppress tree/blob transfer, got %+v", second.Objects)
	}
}

func TestUpdateRefsCASAcceptsMatchingOldHash(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	treeHash, err := store.Objects.WriteTree(&object.TreeObj{})
	if err != nil {
		t.Fatal(err)
	}
	commitA, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "A",
	})
	if err != nil {
		t.Fatal(err)
	}
	commitB, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000001,
		Message:   "B",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitA); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	reqBody, err := json.Marshal(map[string]any{
		"updates": []map[string]string{
			{"name": "heads/main", "old": string(commitA), "new": string(commitB)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/graft/alice/repo/refs", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for CAS ref update, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	head, err := store.Refs.Get("heads/main")
	if err != nil {
		t.Fatal(err)
	}
	if head != commitB {
		t.Fatalf("expected heads/main to point to %s, got %s", commitB, head)
	}
}

func TestUpdateRefsCASRejectsStaleOldHash(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	treeHash, err := store.Objects.WriteTree(&object.TreeObj{})
	if err != nil {
		t.Fatal(err)
	}
	commitA, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "A",
	})
	if err != nil {
		t.Fatal(err)
	}
	commitB, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000001,
		Message:   "B",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitA); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	reqBody, err := json.Marshal(map[string]any{
		"updates": []map[string]string{
			{"name": "heads/main", "old": strings.Repeat("f", 64), "new": string(commitB)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/graft/alice/repo/refs", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for stale CAS ref update, got %d", resp.StatusCode)
	}
	var body bytes.Buffer
	if _, err := body.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !strings.Contains(body.String(), "stale old hash") {
		t.Fatalf("expected stale old hash message, got %q", body.String())
	}

	head, err := store.Refs.Get("heads/main")
	if err != nil {
		t.Fatal(err)
	}
	if head != commitA {
		t.Fatalf("expected heads/main to remain %s, got %s", commitA, head)
	}
}

func TestAuthorizeRequestMapsMaskedNotFoundToForbidden(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(
		func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil },
		func(r *http.Request, owner, repo string, write bool) (int, error) {
			return http.StatusNotFound, errors.New("repository not found")
		},
		nil,
	)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/graft/alice/repo/refs")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected masked auth not-found to map to 403, got %d", resp.StatusCode)
	}
}

func TestAuthorizeRequestKeepsNotFoundWhenRepoMissing(t *testing.T) {
	h := NewHandler(
		func(owner, repo string) (*gotstore.RepoStore, error) {
			return nil, errors.New("repository not found")
		},
		func(r *http.Request, owner, repo string, write bool) (int, error) {
			return http.StatusNotFound, errors.New("repository not found")
		},
		nil,
	)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/graft/alice/repo/refs")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected true missing repo to remain 404, got %d", resp.StatusCode)
	}
}

func TestHandlerSetsProtocolHeaders(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/graft/alice/repo/refs")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if got := resp.Header.Get("Graft-Protocol"); got != "1" {
		t.Fatalf("Graft-Protocol = %q, want %q", got, "1")
	}
	if got := resp.Header.Get("Graft-Capabilities"); got != "pack,zstd,sideband,gtqv-sidecars" {
		t.Fatalf("Graft-Capabilities = %q, want %q", got, "pack,zstd,sideband,gtqv-sidecars")
	}
	if got := resp.Header.Get("Graft-Limits"); got == "" {
		t.Fatal("Graft-Limits header missing")
	}
}

func TestSidecarTransport(t *testing.T) {
	store, err := gotstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	valid, err := tqindex.MarshalGTQV(tqindex.DefaultCodec(), nil)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Clone(valid)
	corrupt[len(corrupt)-1] ^= 1
	opened := 0
	h := NewHandler(
		func(owner, repo string) (*gotstore.RepoStore, error) {
			if owner != "alice" || repo != "repo" {
				t.Fatalf("opened %s/%s, want alice/repo", owner, repo)
			}
			opened++
			return store, nil
		},
		func(r *http.Request, owner, repo string, write bool) (int, error) {
			if owner != "alice" || repo != "repo" || write != (r.Method == http.MethodPut) {
				t.Fatalf("authorized %s %s/%s with write=%v", r.Method, owner, repo, write)
			}
			switch r.Header.Get("Authorization") {
			case "writer":
				return http.StatusOK, nil
			case "reader":
				if write {
					return http.StatusForbidden, errors.New("write permission required")
				}
				return http.StatusOK, nil
			default:
				return http.StatusUnauthorized, errors.New("authentication required")
			}
		},
		nil,
	)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	const collection = "/graft/alice/repo/sidecars"
	const item = collection + "/pack%20one.gtqv"
	request := func(method, path, auth string, body []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		return w
	}

	request(http.MethodGet, collection, "", nil, http.StatusUnauthorized)
	request(http.MethodGet, item, "", nil, http.StatusUnauthorized)
	request(http.MethodPut, item, "", valid, http.StatusUnauthorized)
	request(http.MethodPut, item, "reader", valid, http.StatusForbidden)
	for _, name := range []string{"..%2Fescape.gtqv", "..%5Cescape.gtqv", "%2E%2E", "%2Fescape.gtqv"} {
		request(http.MethodPut, collection+"/"+name, "writer", valid, http.StatusBadRequest)
		request(http.MethodGet, collection+"/"+name, "reader", nil, http.StatusBadRequest)
	}
	if opened != 0 {
		t.Fatalf("denied requests opened the repository %d times", opened)
	}

	request(http.MethodPut, item, "writer", valid, http.StatusNoContent)
	request(http.MethodPut, item, "writer", corrupt, http.StatusBadRequest)
	download := request(http.MethodGet, item, "reader", nil, http.StatusOK)
	if !bytes.Equal(download.Body.Bytes(), valid) || download.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatal("download did not return the verified raw upload")
	}

	list := request(http.MethodGet, collection, "reader", nil, http.StatusOK)
	var entries []grafthttp.SidecarInfo
	if err := json.Unmarshal(list.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	want := []grafthttp.SidecarInfo{{Name: "pack one.gtqv", Size: int64(len(valid))}}
	if !slices.Equal(entries, want) {
		t.Fatalf("sidecars = %+v, want %+v", entries, want)
	}

	if err := os.WriteFile(filepath.Join(store.Root(), "objects", "pack", want[0].Name), corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	request(http.MethodGet, item, "reader", nil, http.StatusInternalServerError)
	request(http.MethodGet, collection, "reader", nil, http.StatusInternalServerError)
}

func TestStructuredErrorResponse(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Send empty batch request (no wants)
	reqBody, _ := json.Marshal(map[string]any{"wants": []string{}})
	resp, err := http.Post(ts.URL+"/graft/alice/repo/objects/batch", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}

	var errResp struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&errResp); err != nil {
		t.Fatalf("expected JSON error response: %v", err)
	}
	if errResp.Code != "invalid_request" {
		t.Fatalf("code = %q, want %q", errResp.Code, "invalid_request")
	}
}

func containsHash(hashes []object.Hash, want object.Hash) bool {
	for _, h := range hashes {
		if h == want {
			return true
		}
	}
	return false
}

func containsHashString(objs []struct {
	Hash string `json:"hash"`
	Type string `json:"type"`
	Data []byte `json:"data"`
}, want string) bool {
	for _, obj := range objs {
		if obj.Hash == want {
			return true
		}
	}
	return false
}

func TestGraftV012RemoteClientSidecarConformance(t *testing.T) {
	store, err := gotstore.Open(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil }, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	client, err := remote.NewClient(ts.URL + "/alice/demo")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	valid, err := tqindex.MarshalGTQV(tqindex.DefaultCodec(), nil)
	if err != nil {
		t.Fatal(err)
	}

	if err := client.UploadSidecar(t.Context(), remote.PackSidecar{Name: "pack-v012.gtqv", Data: valid}); err != nil {
		t.Fatalf("UploadSidecar: %v", err)
	}
	if caps := client.ServerCapabilities(); caps == nil || !caps.Has(remote.CapGTQVSidecars) {
		t.Fatalf("expected server to advertise %q capability, got %v", remote.CapGTQVSidecars, caps)
	}
	listed, err := client.ListSidecars(t.Context())
	if err != nil {
		t.Fatalf("ListSidecars: %v", err)
	}
	if len(listed) != 1 || listed[0].Name != "pack-v012.gtqv" || listed[0].Size != int64(len(valid)) {
		t.Fatalf("ListSidecars = %+v", listed)
	}
	got, err := client.DownloadSidecar(t.Context(), "pack-v012.gtqv")
	if err != nil {
		t.Fatalf("DownloadSidecar: %v", err)
	}
	if !bytes.Equal(got.Data, valid) {
		t.Fatalf("downloaded sidecar payload mismatch (%d vs %d bytes)", len(got.Data), len(valid))
	}
}
