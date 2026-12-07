package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

const testTinyGrammarJSON = `{
  "name": "zestlang",
  "file_extensions": [".zst"],
  "extras": [
    { "type": "PATTERN", "value": "\\s+" }
  ],
  "rules": {
    "source_file": {
      "type": "REPEAT",
      "content": { "type": "SYMBOL", "name": "_statement" }
    },
    "_statement": {
      "type": "CHOICE",
      "members": [
        { "type": "SYMBOL", "name": "comment" },
        { "type": "SYMBOL", "name": "let_statement" }
      ]
    },
    "comment": {
      "type": "TOKEN",
      "content": { "type": "PATTERN", "value": "#[^\\n]*" }
    },
    "let_statement": {
      "type": "SEQ",
      "members": [
        { "type": "STRING", "value": "let" },
        { "type": "SYMBOL", "name": "identifier" },
        { "type": "STRING", "value": "=" },
        { "type": "CHOICE", "members": [
          { "type": "SYMBOL", "name": "number" },
          { "type": "SYMBOL", "name": "string" }
        ]}
      ]
    },
    "identifier": {
      "type": "PATTERN",
      "value": "[a-zA-Z_][a-zA-Z0-9_]*"
    },
    "number": {
      "type": "PATTERN",
      "value": "[0-9]+"
    },
    "string": {
      "type": "PATTERN",
      "value": "\"[^\"]*\""
    }
  }
}`

const testTinyGrammarJS = `
module.exports = grammar({
  name: 'quiltdsl',
  extras: $ => [/\s+/],
  rules: {
    source_file: $ => repeat($._item),
    _item: $ => choice($.comment, $.rule_decl),
    comment: $ => /\/\/[^\n]*/,
    rule_decl: $ => seq('rule', $.identifier, '=', $.number),
    identifier: $ => /[a-zA-Z_][a-zA-Z0-9_]*/,
    number: $ => /[0-9]+/
  }
});
`

const testQuiltHighlightsSCM = `
(comment) @comment
"rule" @keyword
(identifier) @function
(number) @number
`

type dirNode struct {
	files map[string][]byte
	dirs  map[string]*dirNode
}

func buildRepoTree(t *testing.T, objs *object.Store, files map[string][]byte) object.Hash {
	t.Helper()
	root := &dirNode{files: map[string][]byte{}, dirs: map[string]*dirNode{}}
	for p, data := range files {
		parts := splitCleanPath(p)
		cur := root
		for i := 0; i < len(parts)-1; i++ {
			next, ok := cur.dirs[parts[i]]
			if !ok {
				next = &dirNode{files: map[string][]byte{}, dirs: map[string]*dirNode{}}
				cur.dirs[parts[i]] = next
			}
			cur = next
		}
		cur.files[parts[len(parts)-1]] = data
	}
	var writeDir func(n *dirNode) object.Hash
	writeDir = func(n *dirNode) object.Hash {
		var entries []object.TreeEntry
		for name, data := range n.files {
			bh, err := objs.WriteBlob(&object.Blob{Data: data})
			if err != nil {
				t.Fatalf("write blob %s: %v", name, err)
			}
			entries = append(entries, object.TreeEntry{Name: name, BlobHash: bh})
		}
		for name, sub := range n.dirs {
			sh := writeDir(sub)
			entries = append(entries, object.TreeEntry{Name: name, IsDir: true, SubtreeHash: sh})
		}
		th, err := objs.WriteTree(&object.TreeObj{Entries: entries})
		if err != nil {
			t.Fatalf("write tree: %v", err)
		}
		return th
	}
	return writeDir(root)
}

func splitCleanPath(p string) []string {
	var out []string
	for _, seg := range filepath.SplitList(p) {
		_ = seg
	}
	start := 0
	for i := 0; i <= len(p); i++ {
		if i == len(p) || p[i] == '/' {
			if i > start {
				out = append(out, p[start:i])
			}
			start = i + 1
		}
	}
	return out
}

func setupRepoWithFiles(t *testing.T, owner, repoName string, files map[string][]byte) (*BrowseService, *HighlightService, *GrammarRegistry, string) {
	t.Helper()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := database.OpenSQLite(dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	user := &models.User{Username: owner, Email: owner + "@example.com"}
	if err := db.CreateUser(context.Background(), user); err != nil {
		t.Fatalf("create user: %v", err)
	}
	storagePath := filepath.Join(tmpDir, "repos")
	repoSvc := NewRepoService(db, storagePath)
	if _, err := repoSvc.Create(context.Background(), user.ID, repoName, "grammar test repo", false); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	store, err := repoSvc.OpenStore(context.Background(), owner, repoName)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	rootTree := buildRepoTree(t, store.Objects, files)
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  rootTree,
		Author:    owner,
		Message:   "initial commit",
		Timestamp: 1700000000,
	})
	if err != nil {
		t.Fatalf("write commit: %v", err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatalf("set ref: %v", err)
	}

	hlSvc := NewHighlightService()
	browseSvc := NewBrowseServiceWithHighlighting(repoSvc, hlSvc, nil)
	gr := NewGrammarRegistry(browseSvc, storagePath)
	hlSvc.SetGrammarRegistry(gr)
	return browseSvc, hlSvc, gr, storagePath
}

func TestGrammarDiscovery_SubdirJSON_AutoGeneratedQuery_FirstView(t *testing.T) {
	ctx := context.Background()
	_, hlSvc, gr, storagePath := setupRepoWithFiles(t, "alice", "zest-repo", map[string][]byte{
		"lang/grammar.json": []byte(testTinyGrammarJSON),
		"examples/app.zst":  []byte("# hello\nlet count = 42\nlet msg = \"ok\"\n"),
	})

	// On the VERY FIRST HighlightInRepo call (without pre-scanning), Orchard discovers
	// lang/grammar.json, auto-synthesizes highlights, and highlights app.zst immediately.
	res := hlSvc.HighlightInRepo(ctx, "alice", "zest-repo", "main", "examples/app.zst", []byte("# hello\nlet count = 42\nlet msg = \"ok\"\n"))
	if res.Language != "zestlang" {
		t.Fatalf("expected language zestlang, got %q", res.Language)
	}
	if len(res.Highlights) == 0 {
		t.Fatalf("expected non-empty highlights on first view")
	}
	reg := gr.GetRegistration("alice", "zest-repo")
	if reg == nil || !reg.Valid {
		t.Fatalf("expected valid registration, got %+v", reg)
	}
	if !reg.AutoGeneratedQuery {
		t.Fatalf("expected AutoGeneratedQuery=true when highlights.scm is absent")
	}
	if reg.SourcePath != "lang/grammar.json" {
		t.Fatalf("expected SourcePath lang/grammar.json, got %q", reg.SourcePath)
	}

	// Restarting a fresh registry from storagePath should restore the persisted compiled blob.
	gr2 := NewGrammarRegistry(nil, storagePath)
	restored := gr2.GetRegistration("alice", "zest-repo")
	if restored == nil || !restored.Valid || restored.Language() == nil {
		t.Fatalf("expected persisted compiled grammar to restore across restart, got %+v", restored)
	}
}

func TestGrammarDiscovery_GrammarJS_And_QueriesDir(t *testing.T) {
	ctx := context.Background()
	_, hlSvc, gr, _ := setupRepoWithFiles(t, "bob", "quilt-repo", map[string][]byte{
		"grammar.js":             []byte(testTinyGrammarJS),
		"queries/highlights.scm": []byte(testQuiltHighlightsSCM),
		"demo.quiltdsl":          []byte("// demo\nrule alpha = 99\n"),
	})

	res := hlSvc.HighlightInRepo(ctx, "bob", "quilt-repo", "main", "demo.quiltdsl", []byte("// demo\nrule alpha = 99\n"))
	if res.Language != "quiltdsl" {
		t.Fatalf("expected language quiltdsl, got %q", res.Language)
	}
	if len(res.Highlights) == 0 {
		t.Fatalf("expected highlights from grammar.js + queries/highlights.scm")
	}
	reg := gr.GetRegistration("bob", "quilt-repo")
	if reg == nil || reg.SourceKind != "grammar.js" || reg.HighlightPath != "queries/highlights.scm" {
		t.Fatalf("unexpected registration metadata: %+v", reg)
	}
}

func TestGrammarDiscovery_TreeSitterJSON_And_BlobOnly(t *testing.T) {
	ctx := context.Background()

	// Precompile a binary blob to simulate a repo shipping only a *-grammar.blob + tree-sitter.json.
	g, err := grammargen.ImportGrammarJSON([]byte(testTinyGrammarJSON))
	if err != nil {
		t.Fatalf("import grammar: %v", err)
	}
	g.Name = "bloblang"
	_, blob, err := grammargen.GenerateLanguageAndBlobWithContext(ctx, g)
	if err != nil {
		t.Fatalf("generate blob: %v", err)
	}
	tsJSON, _ := json.Marshal(map[string]any{
		"grammars": []map[string]any{
			{
				"name":       "bloblang",
				"path":       ".",
				"file-types": []string{"blb"},
			},
		},
	})

	_, hlSvc, gr, _ := setupRepoWithFiles(t, "carol", "blob-repo", map[string][]byte{
		"tree-sitter.json":      tsJSON,
		"bloblang-grammar.blob": blob,
		"sample.blb":            []byte("# hi\nlet x = 7\n"),
	})

	res := hlSvc.HighlightInRepo(ctx, "carol", "blob-repo", "main", "sample.blb", []byte("# hi\nlet x = 7\n"))
	if res.Language != "bloblang" {
		t.Fatalf("expected language bloblang, got %q", res.Language)
	}
	if len(res.Highlights) == 0 {
		t.Fatalf("expected synthesized highlights for blob-only grammar")
	}
	reg := gr.GetRegistration("carol", "blob-repo")
	if reg == nil || !reg.Valid || reg.SourceKind != "tree-sitter.json" {
		t.Fatalf("unexpected blob registration: %+v", reg)
	}
}

func TestGrammarDiscovery_RepoScopedOverrideDoesNotClobberBuiltin(t *testing.T) {
	ctx := context.Background()
	// Bespoke grammar intentionally claims ".go" inside its own repo.
	overrideJSON := `{
	  "name": "mygo_dialect",
	  "file_extensions": [".go"],
	  "extras": [{ "type": "PATTERN", "value": "\\s+" }],
	  "rules": {
	    "source_file": { "type": "REPEAT", "content": { "type": "SYMBOL", "name": "rule_stmt" } },
	    "rule_stmt": { "type": "SEQ", "members": [
	      { "type": "STRING", "value": "dialect" },
	      { "type": "SYMBOL", "name": "identifier" }
	    ]},
	    "identifier": { "type": "PATTERN", "value": "[a-zA-Z_]+" }
	  }
	}`
	_, hlSvc, gr, _ := setupRepoWithFiles(t, "dave", "dialect-repo", map[string][]byte{
		"grammar.json": []byte(overrideJSON),
		"main.go":      []byte("dialect hello\n"),
	})
	gr.ScanRepo(ctx, "dave", "dialect-repo", "main")

	reg := gr.GetRegistration("dave", "dialect-repo")
	if reg == nil || !reg.Valid || !reg.RepoScopedOnly {
		t.Fatalf("expected RepoScopedOnly=true valid registration, got %+v", reg)
	}

	// Inside dialect-repo, main.go uses the repo-scoped bespoke grammar.
	repoRes := hlSvc.HighlightInRepo(ctx, "dave", "dialect-repo", "main", "main.go", []byte("dialect hello\n"))
	if repoRes.Language != "mygo_dialect" || repoRes.GrammarSource != "repo-bespoke" {
		t.Fatalf("expected repo-scoped mygo_dialect, got lang=%q source=%q", repoRes.Language, repoRes.GrammarSource)
	}

	// Outside dialect-repo, normal Go files still use built-in Go!
	globalRes := hlSvc.Highlight("main.go", []byte("package main\nfunc main() {}\n"))
	if globalRes.Language != "go" {
		t.Fatalf("expected global built-in go to remain untouched, got %q", globalRes.Language)
	}
}

func TestPreviewBespokeGrammar(t *testing.T) {
	ctx := context.Background()
	res, err := PreviewBespokeGrammar(ctx, "json", testTinyGrammarJSON, "", "# test\nlet x = 123\n")
	if err != nil {
		t.Fatalf("preview bespoke grammar: %v", err)
	}
	if res.Language != "zestlang" || !res.AutoGeneratedQuery || len(res.Highlights) == 0 {
		t.Fatalf("unexpected preview result: %+v", res)
	}
}
