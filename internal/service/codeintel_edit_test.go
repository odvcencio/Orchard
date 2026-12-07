package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/entity"
	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
)

// setupCodeIntelEditService creates the service stack needed for EntityEdit tests:
// SQLite DB, user, repo, and a CodeIntelService wired to real object stores.
func setupCodeIntelEditService(t *testing.T) (context.Context, *CodeIntelService, *gotstore.RepoStore) {
	t.Helper()

	ctx := context.Background()
	tmpDir := t.TempDir()

	db, err := database.OpenSQLite(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}

	repoSvc := NewRepoService(db, filepath.Join(tmpDir, "repos"))
	if _, err := repoSvc.Create(ctx, user.ID, "repo", "", false); err != nil {
		t.Fatal(err)
	}

	store, err := repoSvc.OpenStore(ctx, "alice", "repo")
	if err != nil {
		t.Fatal(err)
	}

	browseSvc := NewBrowseService(repoSvc)
	ciSvc := NewCodeIntelService(db, repoSvc, browseSvc)

	return ctx, ciSvc, store
}

// writeGoFileCommit writes a commit containing a single Go file and sets a
// branch ref pointing at it. Returns the commit hash.
func writeGoFileCommit(t *testing.T, store *gotstore.RepoStore, filename, content string, parents []object.Hash, branch, message string, ts int64) object.Hash {
	t.Helper()

	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte(content)})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{
				Name:     filename,
				BlobHash: blobHash,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Parents:   parents,
		Author:    "alice",
		Timestamp: ts,
		Message:   message,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/"+branch, commitHash); err != nil {
		t.Fatal(err)
	}
	return commitHash
}

// writeMultiFileCommit writes a commit with multiple files and sets the branch
// ref. Returns the commit hash.
func writeMultiFileCommit(t *testing.T, store *gotstore.RepoStore, files map[string]string, parents []object.Hash, branch, message string, ts int64) object.Hash {
	t.Helper()

	var entries []object.TreeEntry
	for name, content := range files {
		blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte(content)})
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, object.TreeEntry{
			Name:     name,
			BlobHash: blobHash,
		})
	}

	treeHash, err := store.Objects.WriteTree(&object.TreeObj{Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Parents:   parents,
		Author:    "alice",
		Timestamp: ts,
		Message:   message,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/"+branch, commitHash); err != nil {
		t.Fatal(err)
	}
	return commitHash
}

// entityKeyForFunc extracts the identity key for a named Go function from
// source code by running entity.Extract. This avoids hardcoding key formats
// that depend on the graft entity extractor internals.
func entityKeyForFunc(t *testing.T, filename, source, funcName string) string {
	t.Helper()

	el, err := entity.Extract(filename, []byte(source))
	if err != nil {
		t.Fatalf("entity.Extract: %v", err)
	}
	for i := range el.Entities {
		if el.Entities[i].Kind == entity.KindDeclaration && el.Entities[i].Name == funcName {
			return el.Entities[i].IdentityKey()
		}
	}
	t.Fatalf("entity %q not found in source", funcName)
	return ""
}

// readBlobContent reads the file at filePath from the commit's tree.
func readBlobContent(t *testing.T, store *gotstore.RepoStore, commitHash object.Hash, filePath string) string {
	t.Helper()

	commit, err := store.Objects.ReadCommit(commitHash)
	if err != nil {
		t.Fatalf("read commit: %v", err)
	}
	blobHash, err := findBlob(store.Objects, commit.TreeHash, filePath)
	if err != nil {
		t.Fatalf("find blob: %v", err)
	}
	blob, err := store.Objects.ReadBlob(blobHash)
	if err != nil {
		t.Fatalf("read blob: %v", err)
	}
	return string(blob.Data)
}

func TestEntityEdit_ReplaceFunctionBody(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	origCommit := writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000000)

	entityKey := entityKeyForFunc(t, "main.go", source, "Hello")

	newBody := "func Hello() string {\n\treturn \"goodbye\"\n}"
	result, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: entityKey,
		Operation: "replace_body",
		Content:   newBody,
		Branch:    "main",
		Message:   "edit Hello",
	})
	if err != nil {
		t.Fatalf("EntityEdit: %v", err)
	}

	if result.CommitHash == "" {
		t.Fatal("expected non-empty commit hash")
	}
	if result.CommitHash == string(origCommit) {
		t.Fatal("expected a new commit, got the same hash as original")
	}
	if result.Branch != "main" {
		t.Fatalf("branch = %q, want %q", result.Branch, "main")
	}
	if result.EntityKey != entityKey {
		t.Fatalf("entity_key = %q, want %q", result.EntityKey, entityKey)
	}
	if result.Operation != "replace_body" {
		t.Fatalf("operation = %q, want %q", result.Operation, "replace_body")
	}

	// Read back the file content from the new commit.
	content := readBlobContent(t, store, object.Hash(result.CommitHash), "main.go")
	if !strings.Contains(content, `return "goodbye"`) {
		t.Fatalf("expected edited content with 'goodbye', got:\n%s", content)
	}
	if strings.Contains(content, `return "hello"`) {
		t.Fatalf("expected old content 'hello' to be replaced, got:\n%s", content)
	}

	// Verify the entity info is returned in the result.
	if result.Entity == nil {
		t.Fatal("expected entity info in result")
	}
	if result.Entity.Name != "Hello" {
		t.Fatalf("entity name = %q, want %q", result.Entity.Name, "Hello")
	}
}

func TestEntityEdit_NonexistentEntity(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000100)

	_, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: "decl:function_declaration::DoesNotExist:func DoesNotExist():0",
		Operation: "replace_body",
		Content:   "func DoesNotExist() {}",
		Branch:    "main",
	})
	if err == nil {
		t.Fatal("expected error for nonexistent entity")
	}
	if !strings.Contains(err.Error(), "entity not found") {
		t.Fatalf("expected 'entity not found' error, got: %v", err)
	}
}

func TestEntityEdit_NonexistentFile(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000200)

	_, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "nosuch.go",
		EntityKey: "decl:function_declaration::Hello:func Hello() string:0",
		Operation: "replace_body",
		Content:   "func Hello() string { return \"x\" }",
		Branch:    "main",
	})
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
	if !strings.Contains(err.Error(), "file not found") && !strings.Contains(err.Error(), "find file") {
		t.Fatalf("expected file-not-found error, got: %v", err)
	}
}

func TestEntityEdit_PreservesOtherEntities(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n\nfunc World() string {\n\treturn \"world\"\n}\n"
	writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000300)

	helloKey := entityKeyForFunc(t, "main.go", source, "Hello")

	newBody := "func Hello() string {\n\treturn \"changed\"\n}"
	result, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: helloKey,
		Operation: "replace_body",
		Content:   newBody,
		Branch:    "main",
		Message:   "edit Hello only",
	})
	if err != nil {
		t.Fatalf("EntityEdit: %v", err)
	}

	content := readBlobContent(t, store, object.Hash(result.CommitHash), "main.go")

	// The edited function should have the new body.
	if !strings.Contains(content, `return "changed"`) {
		t.Fatalf("expected 'changed' in edited content, got:\n%s", content)
	}

	// The other function (World) should be preserved unchanged.
	if !strings.Contains(content, `func World() string`) {
		t.Fatalf("expected World function to be preserved, got:\n%s", content)
	}
	if !strings.Contains(content, `return "world"`) {
		t.Fatalf("expected World body to be preserved, got:\n%s", content)
	}

	// The package clause should be preserved.
	if !strings.Contains(content, "package main") {
		t.Fatalf("expected package clause to be preserved, got:\n%s", content)
	}
}

func TestEntityEdit_CreatesNewCommit(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	origCommit := writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000400)

	entityKey := entityKeyForFunc(t, "main.go", source, "Hello")

	newBody := "func Hello() string {\n\treturn \"updated\"\n}"
	result, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: entityKey,
		Operation: "replace_body",
		Content:   newBody,
		Branch:    "main",
		Message:   "update Hello",
		Author:    "bob",
	})
	if err != nil {
		t.Fatalf("EntityEdit: %v", err)
	}

	newCommitHash := object.Hash(result.CommitHash)

	// The new commit should differ from the original.
	if newCommitHash == origCommit {
		t.Fatal("expected new commit to differ from original")
	}

	// Read the new commit and verify its parent is the original.
	newCommit, err := store.Objects.ReadCommit(newCommitHash)
	if err != nil {
		t.Fatalf("read new commit: %v", err)
	}
	if len(newCommit.Parents) != 1 {
		t.Fatalf("expected 1 parent, got %d", len(newCommit.Parents))
	}
	if newCommit.Parents[0] != origCommit {
		t.Fatalf("parent = %s, want %s", newCommit.Parents[0], origCommit)
	}

	// Verify commit metadata.
	if newCommit.Message != "update Hello" {
		t.Fatalf("message = %q, want %q", newCommit.Message, "update Hello")
	}
	if newCommit.Author != "bob" {
		t.Fatalf("author = %q, want %q", newCommit.Author, "bob")
	}

	// The branch ref should point to the new commit.
	headRef, err := store.Refs.Get("heads/main")
	if err != nil {
		t.Fatal(err)
	}
	if headRef != newCommitHash {
		t.Fatalf("heads/main = %s, want %s", headRef, newCommitHash)
	}

	// The tree hash should differ from the original (content changed).
	origCommitObj, err := store.Objects.ReadCommit(origCommit)
	if err != nil {
		t.Fatal(err)
	}
	if newCommit.TreeHash == origCommitObj.TreeHash {
		t.Fatal("expected new tree hash to differ from original")
	}
}

func TestEntityEdit_InvalidOperation(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000500)

	_, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: "decl:function_declaration::Hello:func Hello() string:0",
		Operation: "invalid_op",
		Content:   "something",
		Branch:    "main",
	})
	if err == nil {
		t.Fatal("expected error for invalid operation")
	}
	if !strings.Contains(err.Error(), "invalid operation") {
		t.Fatalf("expected 'invalid operation' error, got: %v", err)
	}
}

func TestEntityEdit_MissingRequiredFields(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000600)

	tests := []struct {
		name string
		req  EntityEditRequest
		want string
	}{
		{
			name: "missing ref",
			req: EntityEditRequest{
				File:      "main.go",
				EntityKey: "some-key",
				Operation: "replace_body",
				Content:   "body",
			},
			want: "ref is required",
		},
		{
			name: "missing file",
			req: EntityEditRequest{
				Ref:       "main",
				EntityKey: "some-key",
				Operation: "replace_body",
				Content:   "body",
			},
			want: "file is required",
		},
		{
			name: "missing entity_key",
			req: EntityEditRequest{
				Ref:       "main",
				File:      "main.go",
				Operation: "replace_body",
				Content:   "body",
			},
			want: "entity_key is required",
		},
		{
			name: "missing content for replace_body",
			req: EntityEditRequest{
				Ref:       "main",
				File:      "main.go",
				EntityKey: "some-key",
				Operation: "replace_body",
			},
			want: "content is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ciSvc.EntityEdit(ctx, "alice", "repo", tt.req)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected error containing %q, got: %v", tt.want, err)
			}
		})
	}
}

func TestEntityEdit_DeleteOperation(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n\nfunc World() string {\n\treturn \"world\"\n}\n"
	writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000700)

	helloKey := entityKeyForFunc(t, "main.go", source, "Hello")

	result, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: helloKey,
		Operation: "delete",
		Branch:    "main",
		Message:   "delete Hello",
	})
	if err != nil {
		t.Fatalf("EntityEdit delete: %v", err)
	}

	content := readBlobContent(t, store, object.Hash(result.CommitHash), "main.go")

	// Hello should be removed.
	if strings.Contains(content, "func Hello()") {
		t.Fatalf("expected Hello to be deleted, got:\n%s", content)
	}

	// World should remain.
	if !strings.Contains(content, "func World()") {
		t.Fatalf("expected World to be preserved, got:\n%s", content)
	}

	// Delete operation should not return entity info.
	if result.Entity != nil {
		t.Fatal("expected nil entity info for delete operation")
	}
}

func TestEntityEdit_InsertBeforeOperation(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000800)

	helloKey := entityKeyForFunc(t, "main.go", source, "Hello")
	inserted := "\nfunc Before() {}\n\n"

	result, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: helloKey,
		Operation: "insert_before",
		Content:   inserted,
		Branch:    "main",
		Message:   "insert before Hello",
	})
	if err != nil {
		t.Fatalf("EntityEdit insert_before: %v", err)
	}

	content := readBlobContent(t, store, object.Hash(result.CommitHash), "main.go")

	// The new function should appear before Hello.
	beforeIdx := strings.Index(content, "func Before()")
	helloIdx := strings.Index(content, "func Hello()")
	if beforeIdx < 0 {
		t.Fatalf("expected Before function in content, got:\n%s", content)
	}
	if helloIdx < 0 {
		t.Fatalf("expected Hello function in content, got:\n%s", content)
	}
	if beforeIdx >= helloIdx {
		t.Fatalf("expected Before to appear before Hello, before=%d hello=%d", beforeIdx, helloIdx)
	}
}

func TestEntityEdit_InsertAfterOperation(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700000900)

	helloKey := entityKeyForFunc(t, "main.go", source, "Hello")
	inserted := "\n\nfunc After() {}"

	result, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: helloKey,
		Operation: "insert_after",
		Content:   inserted,
		Branch:    "main",
		Message:   "insert after Hello",
	})
	if err != nil {
		t.Fatalf("EntityEdit insert_after: %v", err)
	}

	content := readBlobContent(t, store, object.Hash(result.CommitHash), "main.go")

	helloIdx := strings.Index(content, "func Hello()")
	afterIdx := strings.Index(content, "func After()")
	if helloIdx < 0 {
		t.Fatalf("expected Hello function in content, got:\n%s", content)
	}
	if afterIdx < 0 {
		t.Fatalf("expected After function in content, got:\n%s", content)
	}
	if afterIdx <= helloIdx {
		t.Fatalf("expected After to appear after Hello, hello=%d after=%d", helloIdx, afterIdx)
	}
}

func TestEntityEdit_DefaultBranchAndMessage(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	source := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	writeGoFileCommit(t, store, "main.go", source, nil, "main", "init", 1700001000)

	entityKey := entityKeyForFunc(t, "main.go", source, "Hello")

	// Don't set Branch or Message -- they should be auto-generated.
	result, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: entityKey,
		Operation: "replace_body",
		Content:   "func Hello() string {\n\treturn \"auto\"\n}",
	})
	if err != nil {
		t.Fatalf("EntityEdit: %v", err)
	}

	// Branch should default to the ref.
	if result.Branch != "main" {
		t.Fatalf("branch = %q, want %q (defaulted from ref)", result.Branch, "main")
	}

	// Commit message should be auto-generated.
	newCommit, err := store.Objects.ReadCommit(object.Hash(result.CommitHash))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(newCommit.Message, "replace_body") {
		t.Fatalf("auto-generated message should mention operation, got: %q", newCommit.Message)
	}
	if !strings.Contains(newCommit.Message, "main.go") {
		t.Fatalf("auto-generated message should mention file, got: %q", newCommit.Message)
	}

	// Author should default to "orchard".
	if newCommit.Author != "orchard" {
		t.Fatalf("default author = %q, want %q", newCommit.Author, "orchard")
	}
}

func TestEntityEdit_MultiFileTreePreservesOtherFiles(t *testing.T) {
	ctx, ciSvc, store := setupCodeIntelEditService(t)

	mainSrc := "package main\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	otherSrc := "package main\n\nvar X = 42\n"

	writeMultiFileCommit(t, store, map[string]string{
		"main.go":  mainSrc,
		"other.go": otherSrc,
	}, nil, "main", "init", 1700001100)

	entityKey := entityKeyForFunc(t, "main.go", mainSrc, "Hello")

	result, err := ciSvc.EntityEdit(ctx, "alice", "repo", EntityEditRequest{
		Ref:       "main",
		File:      "main.go",
		EntityKey: entityKey,
		Operation: "replace_body",
		Content:   "func Hello() string {\n\treturn \"changed\"\n}",
		Branch:    "main",
		Message:   "edit Hello",
	})
	if err != nil {
		t.Fatalf("EntityEdit: %v", err)
	}

	// The edited file should have the new content.
	mainContent := readBlobContent(t, store, object.Hash(result.CommitHash), "main.go")
	if !strings.Contains(mainContent, `return "changed"`) {
		t.Fatalf("expected edited content, got:\n%s", mainContent)
	}

	// The other file should be untouched.
	otherContent := readBlobContent(t, store, object.Hash(result.CommitHash), "other.go")
	if otherContent != otherSrc {
		t.Fatalf("other.go should be unchanged, got:\n%s", otherContent)
	}
}
