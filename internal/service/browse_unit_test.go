package service

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
)

// setupBrowseTestService creates a RepoService, BrowseService, and an
// initialized repository store for testing browse operations.
func setupBrowseTestService(t *testing.T) (context.Context, *BrowseService, *gotstore.RepoStore) {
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
	return ctx, browseSvc, store
}

// writeCommitWithTree creates a commit containing the given tree entries and
// returns its hash. This is a more flexible version of writeMainCommit that
// supports arbitrary tree layouts.
func writeCommitWithTree(t *testing.T, store *gotstore.RepoStore, entries []object.TreeEntry, parents []object.Hash, msg string, ts int64) object.Hash {
	t.Helper()

	treeHash, err := store.Objects.WriteTree(&object.TreeObj{Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Parents:   parents,
		Author:    "alice <alice@example.com>",
		Timestamp: ts,
		Message:   msg,
	})
	if err != nil {
		t.Fatal(err)
	}
	return commitHash
}

// ----- ListTags -----

func TestListTags_EmptyRepo(t *testing.T) {
	ctx, browseSvc, _ := setupBrowseTestService(t)

	tags, err := browseSvc.ListTags(ctx, "alice", "repo")
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(tags) != 0 {
		t.Fatalf("expected empty tag list, got %d tags", len(tags))
	}
}

func TestListTags_AnnotatedAndLightweight(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	// Create a commit to point tags at.
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("hello\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "file.txt", BlobHash: blobHash}},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "initial",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create a lightweight tag pointing directly at the commit.
	if err := store.Refs.Set("tags/v0.1.0", commitHash); err != nil {
		t.Fatal(err)
	}

	// Create an annotated tag via a tag object.
	tagData := []byte("object " + string(commitHash) + "\n" +
		"type commit\n" +
		"tag v1.0.0\n" +
		"tagger Bob <bob@example.com> 1700001000 +0000\n" +
		"\n" +
		"Release v1.0.0\n")
	tagObjHash, err := store.Objects.WriteTag(&object.TagObj{
		TargetHash: commitHash,
		Data:       tagData,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("tags/v1.0.0", tagObjHash); err != nil {
		t.Fatal(err)
	}

	tags, err := browseSvc.ListTags(ctx, "alice", "repo")
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("expected 2 tags, got %d: %+v", len(tags), tags)
	}

	// Tags should be sorted alphabetically.
	if tags[0].Name != "v0.1.0" || tags[1].Name != "v1.0.0" {
		t.Fatalf("unexpected tag order: %+v", tags)
	}

	// Lightweight tag: hash is the commit hash, no tagger/message.
	if tags[0].Hash != string(commitHash) {
		t.Fatalf("lightweight tag hash = %s, want %s", tags[0].Hash, commitHash)
	}
	if tags[0].Tagger != "" || tags[0].Message != "" {
		t.Fatalf("lightweight tag should have empty tagger/message: %+v", tags[0])
	}

	// Annotated tag: hash is the target commit, tagger and message are populated.
	if tags[1].Hash != string(commitHash) {
		t.Fatalf("annotated tag hash = %s, want %s", tags[1].Hash, commitHash)
	}
	if tags[1].Tagger != "Bob <bob@example.com>" {
		t.Fatalf("annotated tag tagger = %q, want %q", tags[1].Tagger, "Bob <bob@example.com>")
	}
	if tags[1].Message != "Release v1.0.0" {
		t.Fatalf("annotated tag message = %q, want %q", tags[1].Message, "Release v1.0.0")
	}
	if tags[1].Date != 1700001000 {
		t.Fatalf("annotated tag date = %d, want %d", tags[1].Date, 1700001000)
	}
}

// ----- parseTagData -----

func TestParseTagData_FullFormat(t *testing.T) {
	data := []byte(
		"object abc123\n" +
			"type commit\n" +
			"tag v2.0.0\n" +
			"tagger Alice <alice@example.com> 1700002000 +0100\n" +
			"\n" +
			"Some release notes\n")

	tagger, message, date := parseTagData(data)

	if tagger != "Alice <alice@example.com>" {
		t.Fatalf("tagger = %q, want %q", tagger, "Alice <alice@example.com>")
	}
	if message != "Some release notes" {
		t.Fatalf("message = %q, want %q", message, "Some release notes")
	}
	if date != 1700002000 {
		t.Fatalf("date = %d, want %d", date, 1700002000)
	}
}

func TestParseTagData_NoTagger(t *testing.T) {
	data := []byte("object abc123\ntype commit\ntag v1\n\nMessage only\n")
	tagger, message, date := parseTagData(data)

	if tagger != "" {
		t.Fatalf("tagger = %q, want empty", tagger)
	}
	if message != "Message only" {
		t.Fatalf("message = %q, want %q", message, "Message only")
	}
	if date != 0 {
		t.Fatalf("date = %d, want 0", date)
	}
}

func TestParseTagData_EmptyBody(t *testing.T) {
	data := []byte("object abc123\ntagger Alice <a@b.com> 1700003000 -0500\n\n")
	tagger, message, date := parseTagData(data)

	if tagger != "Alice <a@b.com>" {
		t.Fatalf("tagger = %q, want %q", tagger, "Alice <a@b.com>")
	}
	if message != "" {
		t.Fatalf("message = %q, want empty", message)
	}
	if date != 1700003000 {
		t.Fatalf("date = %d, want %d", date, 1700003000)
	}
}

// ----- ListBranches -----

func TestListBranches_MultipleBranches(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	// Create a commit and set up multiple branches.
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "main.go", BlobHash: blobHash}},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, branch := range []string{"main", "develop", "feature/auth"} {
		if err := store.Refs.Set("heads/"+branch, commitHash); err != nil {
			t.Fatal(err)
		}
	}

	branches, err := browseSvc.ListBranches(ctx, "alice", "repo")
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	sort.Strings(branches)
	expected := []string{"develop", "feature/auth", "main"}
	if len(branches) != len(expected) {
		t.Fatalf("expected %d branches, got %d: %v", len(expected), len(branches), branches)
	}
	for i, want := range expected {
		if branches[i] != want {
			t.Fatalf("branch[%d] = %q, want %q", i, branches[i], want)
		}
	}
}

func TestListBranches_IncludesDefaultBranch(t *testing.T) {
	ctx, browseSvc, _ := setupBrowseTestService(t)

	// Even with no refs, default branch "main" should appear.
	branches, err := browseSvc.ListBranches(ctx, "alice", "repo")
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	found := false
	for _, b := range branches {
		if b == "main" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected default branch 'main' in list, got %v", branches)
	}
}

// ----- ListTree -----

func TestListTree_RootAndNested(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	// Build a tree: root has file.txt and dir "src", src has lib.go.
	fileBlob, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("root file\n")})
	if err != nil {
		t.Fatal(err)
	}
	libBlob, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package lib\n")})
	if err != nil {
		t.Fatal(err)
	}
	srcTree, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "lib.go", BlobHash: libBlob}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rootTree, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: "file.txt", BlobHash: fileBlob},
			{Name: "src", IsDir: true, SubtreeHash: srcTree},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  rootTree,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	// List root.
	entries, err := browseSvc.ListTree(ctx, "alice", "repo", "main", "")
	if err != nil {
		t.Fatalf("ListTree root: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 root entries, got %d: %+v", len(entries), entries)
	}

	fileFound, dirFound := false, false
	for _, e := range entries {
		switch e.Name {
		case "file.txt":
			fileFound = true
			if e.IsDir {
				t.Fatal("file.txt should not be a directory")
			}
			if e.BlobHash != string(fileBlob) {
				t.Fatalf("file.txt blob hash = %s, want %s", e.BlobHash, fileBlob)
			}
		case "src":
			dirFound = true
			if !e.IsDir {
				t.Fatal("src should be a directory")
			}
			if e.SubtreeHash != string(srcTree) {
				t.Fatalf("src subtree hash = %s, want %s", e.SubtreeHash, srcTree)
			}
		}
	}
	if !fileFound || !dirFound {
		t.Fatalf("missing expected entries: file=%v dir=%v", fileFound, dirFound)
	}

	// List nested directory.
	nested, err := browseSvc.ListTree(ctx, "alice", "repo", "main", "src")
	if err != nil {
		t.Fatalf("ListTree src: %v", err)
	}
	if len(nested) != 1 {
		t.Fatalf("expected 1 entry in src, got %d: %+v", len(nested), nested)
	}
	if nested[0].Name != "lib.go" || nested[0].IsDir {
		t.Fatalf("unexpected nested entry: %+v", nested[0])
	}
}

func TestListTree_EmptyDir(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	emptyTree, err := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{}})
	if err != nil {
		t.Fatal(err)
	}
	rootTree, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: "empty", IsDir: true, SubtreeHash: emptyTree},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  rootTree,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	entries, err := browseSvc.ListTree(ctx, "alice", "repo", "main", "empty")
	if err != nil {
		t.Fatalf("ListTree empty dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries in empty dir, got %d: %+v", len(entries), entries)
	}
}

func TestListTree_UnbornRepo(t *testing.T) {
	ctx, browseSvc, _ := setupBrowseTestService(t)

	// No refs at all — should return empty entries, not error.
	entries, err := browseSvc.ListTree(ctx, "alice", "repo", "main", "")
	if err != nil {
		t.Fatalf("ListTree on unborn repo: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty entries for unborn repo, got %d", len(entries))
	}
}

// ----- GetBlob -----

func TestGetBlob_TextFile(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	content := "package main\n\nfunc Hello() string { return \"hello\" }\n"
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte(content)})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "main.go", BlobHash: blobHash}},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	blob, err := browseSvc.GetBlob(ctx, "alice", "repo", "main", "main.go")
	if err != nil {
		t.Fatalf("GetBlob: %v", err)
	}
	if string(blob.Data) != content {
		t.Fatalf("blob data = %q, want %q", string(blob.Data), content)
	}
	if blob.Size != len(content) {
		t.Fatalf("blob size = %d, want %d", blob.Size, len(content))
	}
	if blob.Hash != string(blobHash) {
		t.Fatalf("blob hash = %s, want %s", blob.Hash, blobHash)
	}
}

func TestGetBlob_NonexistentPath(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("exists\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "exists.txt", BlobHash: blobHash}},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	_, err = browseSvc.GetBlob(ctx, "alice", "repo", "main", "no-such-file.txt")
	if err == nil {
		t.Fatal("expected error for nonexistent path")
	}
	if !strings.Contains(err.Error(), "file not found") {
		t.Fatalf("expected 'file not found' error, got: %v", err)
	}
}

func TestGetBlob_NestedPath(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	content := "nested content\n"
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte(content)})
	if err != nil {
		t.Fatal(err)
	}
	subTree, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "deep.txt", BlobHash: blobHash}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rootTree, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: "sub", IsDir: true, SubtreeHash: subTree},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  rootTree,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	blob, err := browseSvc.GetBlob(ctx, "alice", "repo", "main", "sub/deep.txt")
	if err != nil {
		t.Fatalf("GetBlob nested: %v", err)
	}
	if string(blob.Data) != content {
		t.Fatalf("blob data = %q, want %q", string(blob.Data), content)
	}
}

func TestGetBlob_MarkdownFile(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	content := "# Hello\n\nSome text.\n"
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte(content)})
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
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	blob, err := browseSvc.GetBlob(ctx, "alice", "repo", "main", "README.md")
	if err != nil {
		t.Fatalf("GetBlob markdown: %v", err)
	}
	if blob.Language != "markdown" {
		t.Fatalf("expected language 'markdown', got %q", blob.Language)
	}
	if string(blob.Data) != content {
		t.Fatalf("blob data = %q, want %q", string(blob.Data), content)
	}
}

// ----- FlattenTree -----

func TestFlattenTree_NestedFiles(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	blob1, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("a\n")})
	if err != nil {
		t.Fatal(err)
	}
	blob2, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("b\n")})
	if err != nil {
		t.Fatal(err)
	}
	blob3, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("c\n")})
	if err != nil {
		t.Fatal(err)
	}

	subTree, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: "two.txt", BlobHash: blob2},
			{Name: "three.txt", BlobHash: blob3},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rootTree, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: "one.txt", BlobHash: blob1},
			{Name: "dir", IsDir: true, SubtreeHash: subTree},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  rootTree,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	files, err := browseSvc.FlattenTree(ctx, "alice", "repo", "main")
	if err != nil {
		t.Fatalf("FlattenTree: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("expected 3 files, got %d: %+v", len(files), files)
	}

	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	sort.Strings(paths)

	expected := []string{"dir/three.txt", "dir/two.txt", "one.txt"}
	for i, want := range expected {
		if paths[i] != want {
			t.Fatalf("path[%d] = %q, want %q", i, paths[i], want)
		}
	}

	// Verify blob hashes are populated.
	for _, f := range files {
		if f.BlobHash == "" {
			t.Fatalf("expected non-empty blob hash for %s", f.Path)
		}
	}
}

func TestFlattenTree_EmptyRepo(t *testing.T) {
	ctx, browseSvc, store := setupBrowseTestService(t)

	emptyTree, err := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{}})
	if err != nil {
		t.Fatal(err)
	}
	commitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  emptyTree,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "empty",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	files, err := browseSvc.FlattenTree(ctx, "alice", "repo", "main")
	if err != nil {
		t.Fatalf("FlattenTree: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("expected 0 files, got %d", len(files))
	}
}

// ----- highlightMarkdownCodeBlocks -----

func TestHighlightMarkdownCodeBlocks_FencedCode(t *testing.T) {
	browseSvc := NewBrowseServiceWithHighlighting(nil, NewHighlightService(), nil)

	md := []byte("# Heading\n\n```go\nfunc main() {}\n```\n\nSome text.\n\n```python\nprint('hello')\n```\n")

	results := browseSvc.highlightMarkdownCodeBlocks(context.Background(), "", "", "", md)

	if len(results) != 2 {
		t.Fatalf("expected 2 code block highlights, got %d: %+v", len(results), results)
	}

	if results[0].Language != "go" {
		t.Fatalf("first block language = %q, want %q", results[0].Language, "go")
	}
	if results[0].Code != "func main() {}" {
		t.Fatalf("first block code = %q, want %q", results[0].Code, "func main() {}")
	}

	if results[1].Language != "python" {
		t.Fatalf("second block language = %q, want %q", results[1].Language, "python")
	}
	if results[1].Code != "print('hello')" {
		t.Fatalf("second block code = %q, want %q", results[1].Code, "print('hello')")
	}
}

func TestHighlightMarkdownCodeBlocks_TildeFence(t *testing.T) {
	browseSvc := NewBrowseServiceWithHighlighting(nil, NewHighlightService(), nil)

	md := []byte("~~~js\nconsole.log('hi')\n~~~\n")
	results := browseSvc.highlightMarkdownCodeBlocks(context.Background(), "", "", "", md)

	if len(results) != 1 {
		t.Fatalf("expected 1 code block highlight, got %d", len(results))
	}
	if results[0].Language != "js" {
		t.Fatalf("language = %q, want %q", results[0].Language, "js")
	}
	if results[0].Code != "console.log('hi')" {
		t.Fatalf("code = %q, want %q", results[0].Code, "console.log('hi')")
	}
}

func TestHighlightMarkdownCodeBlocks_NoLanguage(t *testing.T) {
	browseSvc := NewBrowseServiceWithHighlighting(nil, NewHighlightService(), nil)

	md := []byte("```\nplain text\n```\n")
	results := browseSvc.highlightMarkdownCodeBlocks(context.Background(), "", "", "", md)

	// Code blocks without a language identifier should be skipped.
	if len(results) != 0 {
		t.Fatalf("expected 0 code block highlights for unlabeled fence, got %d: %+v", len(results), results)
	}
}

func TestHighlightMarkdownCodeBlocks_UnclosedFence(t *testing.T) {
	browseSvc := NewBrowseServiceWithHighlighting(nil, NewHighlightService(), nil)

	md := []byte("```go\nfunc main() {}\n")
	results := browseSvc.highlightMarkdownCodeBlocks(context.Background(), "", "", "", md)

	// Unclosed fences should be skipped.
	if len(results) != 0 {
		t.Fatalf("expected 0 code block highlights for unclosed fence, got %d", len(results))
	}
}

func TestHighlightMarkdownCodeBlocks_NilHighlightService(t *testing.T) {
	browseSvc := &BrowseService{highlightSvc: nil}

	md := []byte("```go\nfunc main() {}\n```\n")
	results := browseSvc.highlightMarkdownCodeBlocks(context.Background(), "", "", "", md)

	if results != nil {
		t.Fatalf("expected nil with nil highlight service, got %+v", results)
	}
}

func TestHighlightMarkdownCodeBlocks_EmptyDocument(t *testing.T) {
	browseSvc := NewBrowseServiceWithHighlighting(nil, NewHighlightService(), nil)

	results := browseSvc.highlightMarkdownCodeBlocks(context.Background(), "", "", "", []byte(""))
	if len(results) != 0 {
		t.Fatalf("expected 0 highlights for empty document, got %d", len(results))
	}
}
