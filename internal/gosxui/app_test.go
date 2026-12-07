package gosxui_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/graft/pkg/pqc"
	"github.com/odvcencio/orchard/internal/api"
	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

const testBespokeDSLGrammar = `{
  "name": "zestlang",
  "file_extensions": [".zst"],
  "extras": [{ "type": "PATTERN", "value": "\\s+" }],
  "rules": {
    "source_file": { "type": "REPEAT", "content": { "type": "SYMBOL", "name": "_stmt" } },
    "_stmt": { "type": "CHOICE", "members": [
      { "type": "SYMBOL", "name": "comment" },
      { "type": "SYMBOL", "name": "let_stmt" }
    ]},
    "comment": { "type": "TOKEN", "content": { "type": "PATTERN", "value": "#[^\\n]*" } },
    "let_stmt": { "type": "SEQ", "members": [
      { "type": "STRING", "value": "let" },
      { "type": "SYMBOL", "name": "identifier" },
      { "type": "STRING", "value": "=" },
      { "type": "SYMBOL", "name": "number" }
    ]},
    "identifier": { "type": "PATTERN", "value": "[a-zA-Z_][a-zA-Z0-9_]*" },
    "number": { "type": "PATTERN", "value": "[0-9]+" }
  }
}`

func setupGoSXTestServer(t *testing.T) (*api.Server, database.DB, *service.RepoService) {
	return setupGoSXTestServerWithOpts(t, false)
}

func setupGoSXTestServerWithOpts(t *testing.T, hostedMode bool) (*api.Server, database.DB, *service.RepoService) {
	t.Helper()
	tmpDir := t.TempDir()
	db, err := database.OpenSQLite(filepath.Join(tmpDir, "orchard.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	authSvc := auth.NewService("test-secret-0123456789abcdef", 3600*1e9)
	repoSvc := service.NewRepoService(db, filepath.Join(tmpDir, "repos"))
	srv := api.NewServerWithOptions(db, authSvc, repoSvc, api.ServerOptions{
		BaseURL:    "http://127.0.0.1:3120",
		HostedMode: hostedMode,
	})
	return srv, db, repoSvc
}

func TestGoSXRoutes_SelfHostedModeDefault(t *testing.T) {
	srv, _, _ := setupGoSXTestServer(t)

	cases := []struct {
		path     string
		wantCode int
		contains string
	}{
		{"/", http.StatusOK, "Code hosting that"},
		{"/", http.StatusOK, "orchard-hero-ambient"},
		{"/", http.StatusOK, `property="og:title"`},
		{"/", http.StatusOK, `data-hosted-mode="false"`},
		{"/", http.StatusOK, "All Features Unlocked"},
		{"/", http.StatusOK, "http://127.0.0.1:3120/git/you/repo.git"},
		{"/", http.StatusOK, "/_orchard/orchard.css?v="},
		{"/pricing", http.StatusNotFound, "404 — Not Found"},
		{"/explore", http.StatusOK, "Explore Repositories"},
		{"/search?q=orchard", http.StatusOK, "Global Search"},
		{"/search?q=orchard", http.StatusOK, "Code &amp; Symbols"},
		{"/docs", http.StatusOK, "Orchard Documentation"},
		{"/docs/self-host", http.StatusOK, "Server Configuration"},
		{"/docs/cli", http.StatusOK, "http://127.0.0.1:3120/git/owner/repo.git"},
		{"/docs/governance", http.StatusOK, ".graftowners"},
		{"/docs/migrate", http.StatusOK, "Push Mirrors"},
		{"/docs/languages", http.StatusOK, "Live Bespoke Grammar Playground"},
		{"/docs/mcp", http.StatusOK, "orchard_semantic_search"},
		{"/docs/mcp", http.StatusOK, "orchard_impact_analysis"},
		{"/login", http.StatusOK, "Sign in to Orchard"},
		{"/signup", http.StatusOK, "Create your Orchard account"},
		{"/_orchard/orchard.css", http.StatusOK, "Graph Calm"},
		{"/_orchard/orchard.js", http.StatusOK, "orchard-cmd-backdrop"},
		{"/gosx/bootstrap-runtime.js", http.StatusOK, "__gosx"},
		{"/gosx/bootstrap-feature-scene3d.js", http.StatusOK, "Scene3D"},
		{"/favicon.svg", http.StatusOK, "<svg"},
		{"/api/v1/does-not-exist", http.StatusNotFound, `"error":"not found"`},
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		srv.ServeHTTP(rec, req)
		if rec.Code != tc.wantCode {
			t.Errorf("GET %s: status=%d want=%d", tc.path, rec.Code, tc.wantCode)
			continue
		}
		if !strings.Contains(rec.Body.String(), tc.contains) {
			t.Errorf("GET %s: response missing %q", tc.path, tc.contains)
		}
	}

	// Self-hosted home page must NOT contain pricing links, paid plan copy, or hardcoded hosted URLs.
	homeRec := httptest.NewRecorder()
	srv.ServeHTTP(homeRec, httptest.NewRequest(http.MethodGet, "/", nil))
	homeHTML := homeRec.Body.String()
	for _, forbidden := range []string{`href="/pricing"`, "Start Hosting Free", "Self-host in 60s", "orchard.m31labs.dev"} {
		if strings.Contains(homeHTML, forbidden) {
			t.Errorf("self-hosted GET /: should not contain hosted/paid string %q", forbidden)
		}
	}
}

func TestGoSXRoutes_HostedModePricingAndCopy(t *testing.T) {
	srv, _, _ := setupGoSXTestServerWithOpts(t, true)

	cases := []struct {
		path     string
		wantCode int
		contains string
	}{
		{"/", http.StatusOK, `data-hosted-mode="true"`},
		{"/", http.StatusOK, "Start Hosting Free"},
		{"/", http.StatusOK, `href="/pricing"`},
		{"/pricing", http.StatusOK, "Orchard Pro"},
		{"/pricing", http.StatusOK, "Orchard Team"},
		{"/pricing", http.StatusOK, "Hosted Early Access"},
		{"/signup?plan=pro", http.StatusOK, "Selected plan: Orchard Pro"},
		{"/docs/self-host", http.StatusOK, "Self-Hosting Orchard"},
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		srv.ServeHTTP(rec, req)
		if rec.Code != tc.wantCode {
			t.Errorf("hosted GET %s: status=%d want=%d", tc.path, rec.Code, tc.wantCode)
			continue
		}
		if !strings.Contains(rec.Body.String(), tc.contains) {
			t.Errorf("hosted GET %s: response missing %q", tc.path, tc.contains)
		}
	}

	// Verify /pricing has zero internal protocol/library jargon.
	pricingRec := httptest.NewRecorder()
	srv.ServeHTTP(pricingRec, httptest.NewRequest(http.MethodGet, "/pricing", nil))
	pricingHTML := pricingRec.Body.String()
	for _, forbidden := range []string{"TurboQuant", ".gtqv", "GoSX Scene3D", "Live from server config"} {
		if strings.Contains(pricingHTML, forbidden) {
			t.Errorf("hosted GET /pricing: should not contain internal jargon %q", forbidden)
		}
	}
}

func TestGoSXRepoCode_HighlightsBespokeRepoGrammarOnFirstView(t *testing.T) {
	srv, db, repoSvc := setupGoSXTestServer(t)
	ctx := context.Background()

	user := &models.User{Username: "alice", Email: "alice@m31labs.dev"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := repoSvc.Create(ctx, user.ID, "zest-dsl", "Bespoke DSL showcase", false); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	store, err := repoSvc.OpenStore(ctx, "alice", "zest-dsl")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	// Write lang/grammar.json + examples/demo.zst + README.md with a zestlang fenced block.
	gBlob, _ := store.Objects.WriteBlob(&object.Blob{Data: []byte(testBespokeDSLGrammar)})
	langTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{
		{Name: "grammar.json", BlobHash: gBlob},
	}})
	srcBlob, _ := store.Objects.WriteBlob(&object.Blob{Data: []byte("# hello bespoke\nlet score = 99\n")})
	exTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{
		{Name: "demo.zst", BlobHash: srcBlob},
	}})
	readmeBlob, _ := store.Objects.WriteBlob(&object.Blob{Data: []byte("# Zest DSL\n\nA bespoke language highlighted dynamically by Orchard.\n")})
	rootTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{
		{Name: "README.md", BlobHash: readmeBlob},
		{Name: "examples", IsDir: true, SubtreeHash: exTree},
		{Name: "lang", IsDir: true, SubtreeHash: langTree},
	}})
	// Register a NIST FIPS 204 Hybrid ML-DSA-65 signing key for alice and sign the commit.
	priv, pub, err := pqc.GenerateHybridKeypair()
	if err != nil {
		t.Fatalf("pqc keygen: %v", err)
	}
	if err := db.CreateSSHKey(ctx, &models.SSHKey{
		UserID:      user.ID,
		Name:        "alice-mldsa65",
		Fingerprint: pub.Fingerprint(),
		PublicKey:   string(pub.MarshalAuthorized()),
		KeyType:     pqc.HybridAlgorithm,
	}); err != nil {
		t.Fatalf("create pqc key: %v", err)
	}
	commit := &object.CommitObj{
		TreeHash:  rootTree,
		Author:    "alice",
		Message:   "add bespoke zestlang grammar and demo",
		Timestamp: 1700000000,
	}
	sig, err := priv.Sign(object.MarshalCommit(commit))
	if err != nil {
		t.Fatalf("pqc sign: %v", err)
	}
	commit.Signature = sig
	commitHash, _ := store.Objects.WriteCommit(commit)
	_ = store.Refs.Set("heads/main", commitHash)

	// First GET directly to the bespoke DSL file must auto-discover lang/grammar.json
	// and return SSR syntax-highlighted HTML!
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/alice/zest-dsl/code/examples/demo.zst", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET bespoke file: status=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"zestlang", "Repo Bespoke Grammar", `class="tok-`, "let", "score", "99",
		"Entity Blame", "/raw/main/examples/demo.zst",
		"path-breadcrumbs", "data-tree-filter", "orchard-shortcuts-backdrop", "orchard-toast-stack",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected bespoke code page to contain %q", want)
		}
	}

	// Raw file download serves exact source bytes.
	rawRec := httptest.NewRecorder()
	srv.ServeHTTP(rawRec, httptest.NewRequest(http.MethodGet, "/alice/zest-dsl/raw/main/examples/demo.zst", nil))
	if rawRec.Code != http.StatusOK || !strings.Contains(rawRec.Body.String(), "let score = 99") {
		t.Errorf("GET raw file failed: status=%d body=%q", rawRec.Code, rawRec.Body.String())
	}

	// Commits page shows PQC ML-DSA-65 badge.
	commRec := httptest.NewRecorder()
	srv.ServeHTTP(commRec, httptest.NewRequest(http.MethodGet, "/alice/zest-dsl/commits", nil))
	if commRec.Code != http.StatusOK || !strings.Contains(commRec.Body.String(), "PQC · ML-DSA-65") {
		t.Errorf("GET commits missing PQC badge: status=%d", commRec.Code)
	}

	// Verify all GitHub++ repo workbench routes return HTTP 200.
	for _, p := range []string{
		"/alice",
		"/alice/zest-dsl",
		"/alice/zest-dsl/branches",
		"/alice/zest-dsl/new",
		"/alice/zest-dsl/blame/examples/demo.zst",
		"/alice/zest-dsl/pulls",
		"/alice/zest-dsl/issues",
		"/alice/zest-dsl/agents",
		"/alice/zest-dsl/graph/main",
		"/alice/zest-dsl/commits/" + string(commitHash),
		"/alice/zest-dsl/actions",
		"/alice/zest-dsl/releases",
		"/search?q=zest",
	} {
		r2 := httptest.NewRecorder()
		srv.ServeHTTP(r2, httptest.NewRequest(http.MethodGet, p, nil))
		if r2.Code != http.StatusOK {
			t.Errorf("GET %s: status=%d want=200", p, r2.Code)
		}
	}

	// Anonymous user must NOT see repo settings (webhooks, mirrors, collaborators).
	settingsRec := httptest.NewRecorder()
	srv.ServeHTTP(settingsRec, httptest.NewRequest(http.MethodGet, "/alice/zest-dsl/settings", nil))
	if settingsRec.Code != http.StatusForbidden {
		t.Errorf("anonymous GET /alice/zest-dsl/settings: status=%d want=403", settingsRec.Code)
	}
}
