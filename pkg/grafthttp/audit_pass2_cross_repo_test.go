package grafthttp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/graft/pkg/remote"
)

func TestAuditPass2_PackedEntityAndEntityListRoundTripAndClosure(t *testing.T) {
	// Build a local Graft object store containing a commit, tree with EntityListHash,
	// blob, entity list, and entity object — matching real Graft v2 chunk pushes.
	srcStore := object.NewStore(t.TempDir())
	blobData := []byte("package main\n\nfunc Hello() {}\n")
	blobHash, err := srcStore.WriteBlob(&object.Blob{Data: blobData})
	if err != nil {
		t.Fatal(err)
	}
	entHash, err := srcStore.WriteEntity(&object.EntityObj{
		Kind:     "func",
		Name:     "Hello",
		DeclKind: "function_declaration",
		Body:     []byte("func Hello() {}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	elHash, err := srcStore.WriteEntityList(&object.EntityListObj{
		Language:   "go",
		Path:       "main.go",
		EntityRefs: []object.Hash{entHash},
	})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := srcStore.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{
			Name:           "main.go",
			Mode:           object.TreeModeFile,
			BlobHash:       blobHash,
			EntityListHash: elHash,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := srcStore.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "tester",
		Timestamp: 1700000000,
		Message:   "packed entity test",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Spin up Orchard's grafthttp handler backed by a fresh destination store.
	dstObjStore := object.NewStore(t.TempDir())
	dstRefs := newAuditMemRefStore()
	h := NewHandler(&auditMemStore{objs: dstObjStore, refs: dstRefs}, Hooks{
		AuthorizeWithStatus: func(r *http.Request, write bool) (int64, int, error) {
			return 1, http.StatusOK, nil
		},
	})
	mux := http.NewServeMux()
	h.RegisterRoutes(mux, "/graft/alice/")
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Push using Graft's actual remote.Client (pack+zstd with entity trailer!).
	client, err := remote.NewClient(ts.URL + "/graft/alice/1")
	if err != nil {
		t.Fatalf("remote.NewClient: %v", err)
	}
	if _, err := client.ListRefs(context.Background()); err != nil {
		t.Fatalf("ListRefs: %v", err)
	}
	records, err := remote.CollectObjectsForPush(srcStore, []object.Hash{commitHash}, nil)
	if err != nil {
		t.Fatalf("CollectObjectsForPush: %v", err)
	}
	if err := client.PushObjects(context.Background(), records); err != nil {
		t.Fatalf("PushObjects (pack with entity trailer): %v", err)
	}

	// Verify destination store saved entity & entitylist under their TRUE typed hashes!
	if objType, _, err := dstObjStore.Read(entHash); err != nil || objType != object.TypeEntity {
		t.Fatalf("expected TypeEntity at %s, got type=%q err=%v", entHash, objType, err)
	}
	if objType, _, err := dstObjStore.Read(elHash); err != nil || objType != object.TypeEntityList {
		t.Fatalf("expected TypeEntityList at %s, got type=%q err=%v", elHash, objType, err)
	}

	// Update ref must succeed now that entity + entitylist closure is intact.
	empty := object.Hash("")
	if _, err := client.UpdateRefs(context.Background(), []remote.RefUpdate{{
		Name: "heads/main",
		Old:  &empty,
		New:  &commitHash,
	}}); err != nil {
		t.Fatalf("UpdateRefs with complete entity closure failed: %v", err)
	}

	// Now verify validateCommitClosure REJECTS a commit whose EntityListHash is missing!
	incompleteStore := object.NewStore(t.TempDir())
	_, _ = incompleteStore.WriteBlob(&object.Blob{Data: blobData})
	_, _ = incompleteStore.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{
			Name:           "main.go",
			Mode:           object.TreeModeFile,
			BlobHash:       blobHash,
			EntityListHash: elHash, // intentionally NOT written to incompleteStore
		}},
	})
	_, _ = incompleteStore.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "tester",
		Timestamp: 1700000000,
		Message:   "packed entity test",
	})
	if err := validateCommitClosure(incompleteStore, commitHash); err == nil {
		t.Fatal("expected validateCommitClosure to fail when referenced EntityListHash is missing")
	}

	// Verify multi-ref batch rolls back earlier applied refs when a later ref fails mid-batch.
	failRefs := &failingSecondRefStore{inner: newAuditMemRefStore(), failRef: "heads/second"}
	h2 := NewHandler(&auditMemStore{objs: dstObjStore, refs: failRefs}, Hooks{
		AuthorizeWithStatus: func(r *http.Request, write bool) (int64, int, error) {
			return 1, http.StatusOK, nil
		},
	})
	mux2 := http.NewServeMux()
	h2.RegisterRoutes(mux2, "/graft/")
	body, _ := json.Marshal(map[string]any{
		"updates": []map[string]any{
			{"name": "heads/first", "old": "", "new": string(commitHash)},
			{"name": "heads/second", "old": "", "new": string(commitHash)},
		},
	})
	rec := httptest.NewRecorder()
	mux2.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/graft/1/refs", bytes.NewReader(body)))
	if rec.Code == http.StatusOK {
		t.Fatalf("expected batch failure, got 200")
	}
	if _, err := failRefs.Get("heads/first"); err == nil {
		t.Fatal("expected heads/first to be rolled back when heads/second failed")
	}
}

type failingSecondRefStore struct {
	inner   RefStore
	failRef string
}

func (f *failingSecondRefStore) ListAll() (map[string]object.Hash, error) { return f.inner.ListAll() }
func (f *failingSecondRefStore) Get(name string) (object.Hash, error)    { return f.inner.Get(name) }
func (f *failingSecondRefStore) Update(name string, oldHash, newHash *object.Hash) error {
	if name == f.failRef && newHash != nil {
		return &RefCASMismatchError{Name: name, Expected: "", Actual: "concurrent"}
	}
	return f.inner.Update(name, oldHash, newHash)
}

type auditMemStore struct {
	objs ObjectStore
	refs RefStore
}

func (m *auditMemStore) OpenStore(context.Context, int64) (ObjectStore, RefStore, error) {
	return m.objs, m.refs, nil
}

type auditMemRefStore struct {
	mu   sync.Mutex
	refs map[string]object.Hash
}

func newAuditMemRefStore() *auditMemRefStore {
	return &auditMemRefStore{refs: make(map[string]object.Hash)}
}

func (r *auditMemRefStore) ListAll() (map[string]object.Hash, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]object.Hash, len(r.refs))
	for k, v := range r.refs {
		out[k] = v
	}
	return out, nil
}

func (r *auditMemRefStore) Get(name string) (object.Hash, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.refs[name]
	if !ok {
		return "", os.ErrNotExist
	}
	return h, nil
}

func (r *auditMemRefStore) Update(name string, oldHash, newHash *object.Hash) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.refs[name]
	if oldHash != nil && cur != *oldHash {
		return &RefCASMismatchError{Name: name, Expected: *oldHash, Actual: cur}
	}
	if newHash == nil || *newHash == "" {
		delete(r.refs, name)
	} else {
		r.refs[name] = *newHash
	}
	return nil
}
