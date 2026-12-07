package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/service"
	"m31labs.dev/canopy/pkg/vectorindex"
)

func TestSemanticHTTPFiltersAndAuthorization(t *testing.T) {
	server, token, _, _ := setupSemanticHTTPFixture(t, "private", true)
	path := "/api/v1/repos/alice/private/semantic/feature%2Fwork"

	codeIntelRequest(t, server, http.MethodGet, path+"?q=ProcessOrder", "", "", http.StatusNotFound, nil)
	var hits []vectorindex.SearchHit
	codeIntelRequest(t, server, http.MethodGet, path+"?q=ProcessOrder&top=1&lang=go&file=main.go&kind=function_definition",
		token, "", http.StatusOK, &hits)
	if len(hits) != 1 || hits[0].Name != "ProcessOrder" {
		t.Fatalf("unexpected search response: %+v", hits)
	}
	codeIntelRequest(t, server, http.MethodGet, path+"?q=ProcessOrder&hybrid=false&lang=rust", token, "", http.StatusOK, &hits)
	if hits == nil || len(hits) != 0 {
		t.Fatalf("expected an empty result array, got %+v", hits)
	}
	for _, params := range []string{"", "?q=x&top=0", "?q=x&top=101", "?q=x&hybrid=invalid"} {
		codeIntelRequest(t, server, http.MethodGet, path+params, token, "", http.StatusBadRequest, nil)
	}
	codeIntelRequest(t, server, http.MethodGet, "/api/v1/repos/alice/private/semantic/missing?q=ProcessOrder", token, "", http.StatusNotFound, nil)
}

func TestContextHTTPBudgetAndAuthorization(t *testing.T) {
	server, token, _, _ := setupSemanticHTTPFixture(t, "private", true)
	path := "/api/v1/repos/alice/private/context/main"

	body := `{"focus_symbols":["ProcessOrder"],"budget_tokens":50000,"semantic":false}`
	codeIntelRequest(t, server, http.MethodPost, path, "", body, http.StatusNotFound, nil)
	var pack service.ContextPackResponse
	codeIntelRequest(t, server, http.MethodPost, path, token, body, http.StatusOK, &pack)
	if pack.BudgetTokens != service.MaxContextBudget || pack.BudgetUsed == 0 || pack.BudgetUsed > pack.BudgetTokens ||
		len(pack.Items) != 1 || !strings.Contains(pack.Items[0].Body, "return 1") {
		t.Fatalf("unexpected context response: %+v", pack)
	}
	for _, input := range []string{`{}`, `{"query":"x","budget_tokens":-1}`, `{"query":"x"} {}`} {
		codeIntelRequest(t, server, http.MethodPost, path, token, input, http.StatusBadRequest, nil)
	}
	codeIntelRequest(t, server, http.MethodPost, path, token, `{"query":"`+strings.Repeat("x", 64<<10)+`"}`, http.StatusRequestEntityTooLarge, nil)
}

func TestCoordRelayEmitsGraftRefUpdates(t *testing.T) {
	server, token, commit, repoID := setupSemanticHTTPFixture(t, "repo", false)
	events, unsubscribe := server.realtime.Subscribe(repoID)
	defer unsubscribe()

	feed := object.MarshalBlob(&object.Blob{Data: []byte(`{"parent":"","event":{},"timestamp":"2026-12-06T00:00:00Z"}`)})
	feedTip := object.HashObject(object.TypeBlob, feed)
	data, err := json.Marshal(map[string]any{"type": object.TypeBlob, "hash": feedTip, "data": feed})
	if err != nil {
		t.Fatal(err)
	}
	codeIntelRequest(t, server, http.MethodPost, "/graft/alice/repo/objects", token, string(data)+"\n", http.StatusOK, nil)

	var absent object.Hash
	batch := graftCoordRefBatch{Updates: []graftCoordRefUpdate{
		{Name: "coord/feed/head", Old: &absent, New: &feedTip},
		{Name: "coord/feeds/_epoch/1", Old: &absent, New: &feedTip},
		{Name: "coord/feeds/worker-one", Old: &absent, New: &feedTip},
		{Name: "coord/integration/release/v2", Old: &absent, New: &commit},
	}}
	data, err = json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	const refsPath = "/graft/alice/repo/refs"
	codeIntelRequest(t, server, http.MethodPost, refsPath, "", string(data), http.StatusUnauthorized, nil)
	var response struct {
		Updated map[string]object.Hash `json:"updated"`
	}
	codeIntelRequest(t, server, http.MethodPost, refsPath, token, string(data), http.StatusOK, &response)
	if response.Updated["coord/feeds/worker-one"] != feedTip || response.Updated["coord/integration/release/v2"] != commit {
		t.Fatalf("unexpected update response: %+v", response)
	}

	expected := map[string]struct{ ref, key, value, hash string }{
		"coord.feed_updated":        {"refs/coord/feeds/worker-one", "agent_id", "worker-one", string(feedTip)},
		"coord.integration_updated": {"refs/coord/integration/release/v2", "target", "release/v2", string(commit)},
	}
	for range len(expected) {
		select {
		case event := <-events:
			want, ok := expected[event.Type]
			if !ok || event.RepoID != repoID || event.Payload["ref"] != want.ref ||
				event.Payload["commit"] != want.hash || event.Payload[want.key] != want.value {
				t.Fatalf("unexpected event: %+v", event)
			}
			delete(expected, event.Type)
		default:
			t.Fatalf("missing events: %+v", expected)
		}
	}
	var refs map[string]object.Hash
	codeIntelRequest(t, server, http.MethodGet, refsPath, token, "", http.StatusOK, &refs)
	if refs["coord/feeds/worker-one"] != feedTip {
		t.Fatalf("coordination feed tip missing from Graft refs: %+v", refs)
	}
	stale, err := json.Marshal(graftCoordRefBatch{Updates: batch.Updates[2:3]})
	if err != nil {
		t.Fatal(err)
	}
	var conflict map[string]string
	codeIntelRequest(t, server, http.MethodPost, refsPath, token, string(stale), http.StatusConflict, &conflict)
	if conflict["code"] != "ref_conflict" {
		t.Fatalf("unexpected conflict response: %+v", conflict)
	}
	select {
	case event := <-events:
		t.Fatalf("unexpected extra event: %+v", event)
	default:
	}
}

func setupSemanticHTTPFixture(t *testing.T, name string, private bool) (*Server, string, object.Hash, int64) {
	t.Helper()
	server := setupAdminTestServer(t, ServerOptions{})
	var registration struct {
		Token string `json:"token"`
	}
	codeIntelRequest(t, server, http.MethodPost, "/api/v1/auth/register", "",
		`{"username":"alice","email":"alice@example.com"}`, http.StatusCreated, &registration)
	request, err := json.Marshal(map[string]any{"name": name, "private": private})
	if err != nil {
		t.Fatal(err)
	}
	codeIntelRequest(t, server, http.MethodPost, "/api/v1/repos", registration.Token, string(request), http.StatusCreated, nil)

	repo, err := server.repoSvc.Get(t.Context(), "alice", name)
	if err != nil {
		t.Fatal(err)
	}
	store, err := server.repoSvc.OpenStore(t.Context(), "alice", name)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\nfunc ProcessOrder() int { return 1 }\n")})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{{Name: "main.go", BlobHash: blob}}})
	if err != nil {
		t.Fatal(err)
	}
	commit, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash: tree, Author: "alice", Message: "fixture", Timestamp: 1700005000,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"heads/main", "heads/feature/work"} {
		if err := store.Refs.Set(ref, commit); err != nil {
			t.Fatal(err)
		}
	}
	return server, registration.Token, commit, repo.ID
}

func codeIntelRequest(t *testing.T, handler http.Handler, method, path, token, body string, status int, result any) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if resp.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, resp.Code, status, resp.Body)
	}
	if result != nil {
		if err := json.Unmarshal(resp.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
}
