package grafthttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/odvcencio/graft/pkg/remote"
	"github.com/odvcencio/graft/pkg/tqindex"
)

type sidecarTestStore struct {
	objects ObjectStore
	opened  int
}

func (s *sidecarTestStore) OpenStore(_ context.Context, _ int64) (ObjectStore, RefStore, error) {
	s.opened++
	return s.objects, nil, nil
}

type memorySidecars struct {
	ObjectStore
	name string
	data []byte
}

func (s *memorySidecars) ListSidecars() ([]SidecarInfo, error) {
	if s.name == "" {
		return nil, nil
	}
	return []SidecarInfo{{Name: s.name, Size: int64(len(s.data))}}, nil
}

func (s *memorySidecars) ReadSidecar(name string) ([]byte, error) {
	if name != s.name {
		return nil, fs.ErrNotExist
	}
	return s.data, nil
}

func (s *memorySidecars) WriteSidecar(name string, data []byte) error {
	if err := remote.VerifyPackSidecar(remote.PackSidecar{Name: name, Data: data}); err != nil {
		return ErrInvalidSidecar
	}
	s.name, s.data = name, data
	return nil
}

func TestSidecarHTTP(t *testing.T) {
	valid, err := tqindex.MarshalGTQV(tqindex.DefaultCodec(), nil)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Clone(valid)
	corrupt[len(corrupt)-1] ^= 1

	store := &sidecarTestStore{objects: &memorySidecars{}}
	mux := http.NewServeMux()
	NewHandler(store, Hooks{
		AuthorizeWithStatus: func(r *http.Request, write bool) (int64, int, error) {
			if r.Header.Get("Authorization") == "writer" || !write && r.Header.Get("Authorization") == "reader" {
				return 1, http.StatusOK, nil
			}
			return 0, http.StatusUnauthorized, errors.New("authentication required")
		},
	}).RegisterRoutes(mux, "/graft/")

	const collection = "/graft/1/sidecars"
	const name = "pack%231.gtqv"
	const item = collection + "/" + name

	request := func(method, path, auth string, body io.Reader, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, body)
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
	request(http.MethodPut, item, "reader", bytes.NewReader(valid), http.StatusUnauthorized)
	request(http.MethodGet, collection+"/..%2Fescape.gtqv", "reader", nil, http.StatusBadRequest)
	request(http.MethodPut, collection+"/..%5Cescape.gtqv", "writer", bytes.NewReader(valid), http.StatusBadRequest)
	if store.opened != 0 {
		t.Fatal("denied requests opened the repository store")
	}
	w := request(http.MethodGet, collection, "reader", nil, http.StatusOK)
	if got := w.Header().Get("Graft-Capabilities"); got != "pack,zstd,sideband,gtqv-sidecars" {
		t.Fatalf("Graft-Capabilities = %q", got)
	}
	if got := w.Body.String(); got != "[]\n" {
		t.Fatalf("empty listing = %q, want a JSON array", got)
	}
	request(http.MethodGet, item, "reader", nil, http.StatusNotFound)
	request(http.MethodPut, item, "writer", bytes.NewReader(valid), http.StatusNoContent)
	request(http.MethodPut, item, "writer", bytes.NewReader(corrupt), http.StatusBadRequest)

	w = request(http.MethodGet, item, "reader", nil, http.StatusOK)
	if got := w.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Fatalf("Content-Type = %q", got)
	}
	if !bytes.Equal(w.Body.Bytes(), valid) {
		t.Fatal("download did not match the valid upload")
	}

	w = request(http.MethodGet, collection, "reader", nil, http.StatusOK)
	var entries []SidecarInfo
	if err := json.Unmarshal(w.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	want := []SidecarInfo{{Name: "pack#1.gtqv", Size: int64(len(valid))}}
	if !slices.Equal(entries, want) {
		t.Fatalf("listing = %+v, want %+v", entries, want)
	}
}

func TestSidecarUploadLimit(t *testing.T) {
	store := &sidecarTestStore{objects: &memorySidecars{}}
	mux := http.NewServeMux()
	NewHandler(store, Hooks{}).RegisterRoutes(mux, "/graft/")

	for _, length := range []int64{-1, maxSidecarUploadBytes + 1} {
		// Both a streamed body with no length and an advertised oversize body
		// must be rejected before the payload reaches the store.
		body := io.LimitReader(zeroSidecarReader{}, maxSidecarUploadBytes+1)
		r := httptest.NewRequest(http.MethodPut, "/graft/1/sidecars/pack.gtqv", body)
		r.ContentLength = length
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("Content-Length %d returned %d, want 413", length, w.Code)
		}
	}
}

type zeroSidecarReader struct{}

func (zeroSidecarReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestSidecarsUnsupported(t *testing.T) {
	store := &sidecarTestStore{objects: struct{ ObjectStore }{}}
	mux := http.NewServeMux()
	NewHandler(store, Hooks{}).RegisterRoutes(mux, "/graft/")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/graft/1/sidecars", nil))
	if w.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501 for a store without the optional interface", w.Code)
	}
}
