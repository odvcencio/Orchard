package gitinterop

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
)

// ---------------------------------------------------------------------------
// repoIDString / splitRepoID
// ---------------------------------------------------------------------------

func TestRepoIDStringRoundTrip(t *testing.T) {
	tests := []struct {
		owner string
		repo  string
	}{
		{"alice", "myrepo"},
		{"org-name", "repo-with-dashes"},
		{"user", "a"},
		{"", "repo"},
		{"owner", ""},
	}
	for _, tc := range tests {
		encoded := repoIDString(tc.owner, tc.repo)
		gotOwner, gotRepo := splitRepoID(encoded)
		if gotOwner != tc.owner || gotRepo != tc.repo {
			t.Errorf("repoIDString(%q, %q) round-trip failed: got (%q, %q)", tc.owner, tc.repo, gotOwner, gotRepo)
		}
	}
}

func TestSplitRepoIDNoDelimiter(t *testing.T) {
	owner, repo := splitRepoID("noslash")
	if owner != "noslash" || repo != "" {
		t.Errorf("expected owner=%q repo=%q, got owner=%q repo=%q", "noslash", "", owner, repo)
	}
}

func TestSplitRepoIDMultipleDelimiters(t *testing.T) {
	// Only splits on the first null byte.
	encoded := "a\x00b\x00c"
	owner, repo := splitRepoID(encoded)
	if owner != "a" || repo != "b\x00c" {
		t.Errorf("expected owner=%q repo=%q, got owner=%q repo=%q", "a", "b\x00c", owner, repo)
	}
}

// ---------------------------------------------------------------------------
// resolveExpectedOldGotHash
// ---------------------------------------------------------------------------

func TestResolveExpectedOldGotHash_ZeroHash(t *testing.T) {
	b := &orchardBackend{db: nil}
	got, err := b.resolveExpectedOldGotHash(context.Background(), 1, GitHash(gitZeroHash40))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "" {
		t.Fatalf("expected empty graft hash for zero git hash, got %q", got)
	}
}

func TestResolveExpectedOldGotHash_Mapped(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	_, repoID := setupTestUserAndRepo(t, ctx, db, tmpDir)

	gitHash := strings.Repeat("a", 40)
	gotHash := strings.Repeat("b", 64)
	if err := db.SetHashMapping(ctx, &models.HashMapping{
		RepoID: repoID, GitHash: gitHash, GotHash: gotHash, ObjectType: "commit",
	}); err != nil {
		t.Fatal(err)
	}

	b := &orchardBackend{db: db}
	result, err := b.resolveExpectedOldGotHash(ctx, repoID, GitHash(gitHash))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(result) != gotHash {
		t.Fatalf("expected %q, got %q", gotHash, result)
	}
}

func TestResolveExpectedOldGotHash_Missing(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	_, repoID := setupTestUserAndRepo(t, ctx, db, tmpDir)

	b := &orchardBackend{db: db}
	_, err := b.resolveExpectedOldGotHash(ctx, repoID, GitHash(strings.Repeat("f", 40)))
	if err == nil {
		t.Fatal("expected error for unmapped hash")
	}
	if !strings.Contains(err.Error(), "missing old object mapping") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

// ---------------------------------------------------------------------------
// gitHashForGotHash
// ---------------------------------------------------------------------------

func TestGitHashForGotHash_EmptyReturnsZero(t *testing.T) {
	b := &orchardBackend{db: nil}
	result := b.gitHashForGotHash(context.Background(), 1, "")
	if result != gitZeroHash40 {
		t.Fatalf("expected zero hash, got %q", result)
	}
}

func TestGitHashForGotHash_Mapped(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	_, repoID := setupTestUserAndRepo(t, ctx, db, tmpDir)

	gitHash := strings.Repeat("c", 40)
	gotHash := strings.Repeat("d", 64)
	if err := db.SetHashMapping(ctx, &models.HashMapping{
		RepoID: repoID, GitHash: gitHash, GotHash: gotHash, ObjectType: "blob",
	}); err != nil {
		t.Fatal(err)
	}

	b := &orchardBackend{db: db}
	result := b.gitHashForGotHash(ctx, repoID, object.Hash(gotHash))
	if result != gitHash {
		t.Fatalf("expected %q, got %q", gitHash, result)
	}
}

func TestGitHashForGotHash_UnknownReturnsUnknown(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	_, repoID := setupTestUserAndRepo(t, ctx, db, tmpDir)

	b := &orchardBackend{db: db}
	result := b.gitHashForGotHash(ctx, repoID, object.Hash(strings.Repeat("e", 64)))
	if result != "unknown" {
		t.Fatalf("expected %q, got %q", "unknown", result)
	}
}

// ---------------------------------------------------------------------------
// InfoRefs — empty repo
// ---------------------------------------------------------------------------

func TestInfoRefsEmptyRepo(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	var buf bytes.Buffer
	if err := b.InfoRefs(ctx, repoIDString("alice", "repo"), "git-upload-pack", &buf); err != nil {
		t.Fatalf("InfoRefs error: %v", err)
	}

	rd := bufio.NewReader(bytes.NewReader(buf.Bytes()))
	line, err := readPktLine(rd)
	if err != nil {
		t.Fatalf("read first pkt-line: %v", err)
	}
	// For an empty repo, the first line should be the zero-hash capabilities line.
	lineStr := string(line)
	if !strings.HasPrefix(lineStr, strings.Repeat("0", 40)) {
		t.Fatalf("expected zero-hash prefix for empty repo, got %q", lineStr)
	}
	if !strings.Contains(lineStr, "capabilities^{}") {
		t.Fatalf("expected capabilities^{} in empty repo InfoRefs, got %q", lineStr)
	}
	if !strings.Contains(lineStr, "side-band-64k") {
		t.Fatalf("expected side-band-64k capability, got %q", lineStr)
	}

	// Next should be a flush packet.
	flush, err := readPktLine(rd)
	if err != nil {
		t.Fatalf("read flush: %v", err)
	}
	if flush != nil {
		t.Fatalf("expected flush packet after capabilities, got %q", string(flush))
	}
}

func TestInfoRefsEmptyRepoReceivePack(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	var buf bytes.Buffer
	if err := b.InfoRefs(ctx, repoIDString("alice", "repo"), "git-receive-pack", &buf); err != nil {
		t.Fatalf("InfoRefs error: %v", err)
	}

	rd := bufio.NewReader(bytes.NewReader(buf.Bytes()))
	line, err := readPktLine(rd)
	if err != nil {
		t.Fatalf("read first pkt-line: %v", err)
	}
	lineStr := string(line)
	if !strings.Contains(lineStr, "report-status") {
		t.Fatalf("expected report-status capability for receive-pack, got %q", lineStr)
	}
}

// ---------------------------------------------------------------------------
// InfoRefs — populated repo
// ---------------------------------------------------------------------------

func TestInfoRefsPopulatedRepo(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	// Write a blob, tree, and commit into the store.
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
		Message:   "initial",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Set up the ref.
	if err := store.Refs.Update("heads/main", nil, &commitHash); err != nil {
		t.Fatal(err)
	}

	// Create hash mapping.
	gitCommitHash := strings.Repeat("a", 40)
	if err := db.SetHashMapping(ctx, &models.HashMapping{
		RepoID: repoID, GotHash: string(commitHash), GitHash: gitCommitHash, ObjectType: "commit",
	}); err != nil {
		t.Fatal(err)
	}

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	var buf bytes.Buffer
	if err := b.InfoRefs(ctx, repoIDString("alice", "repo"), "git-upload-pack", &buf); err != nil {
		t.Fatalf("InfoRefs error: %v", err)
	}

	rd := bufio.NewReader(bytes.NewReader(buf.Bytes()))
	var lines []string
	for {
		line, err := readPktLine(rd)
		if err != nil {
			t.Fatalf("read pkt-line: %v", err)
		}
		if line == nil {
			break
		}
		lines = append(lines, string(line))
	}

	if len(lines) == 0 {
		t.Fatal("expected at least one ref line from InfoRefs")
	}

	// For upload-pack with refs, the first line should be HEAD with symref.
	firstLine := lines[0]
	if !strings.HasPrefix(firstLine, gitCommitHash) {
		t.Fatalf("expected ref line to start with git hash %s, got %q", gitCommitHash, firstLine)
	}
	if !strings.Contains(firstLine, "HEAD") {
		t.Fatalf("expected HEAD in first line of upload-pack InfoRefs, got %q", firstLine)
	}
	if !strings.Contains(firstLine, "symref=HEAD:refs/heads/main") {
		t.Fatalf("expected symref=HEAD:refs/heads/main, got %q", firstLine)
	}

	// Should have a second line for refs/heads/main.
	foundMain := false
	for _, l := range lines {
		if strings.Contains(l, "refs/heads/main") && !strings.Contains(l, "HEAD") {
			if !strings.HasPrefix(l, gitCommitHash) {
				t.Fatalf("expected refs/heads/main line to start with %s, got %q", gitCommitHash, l)
			}
			foundMain = true
		}
	}
	if !foundMain {
		t.Fatal("expected refs/heads/main in InfoRefs output")
	}
}

func TestInfoRefsPopulatedRepoReceivePack(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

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
		Message:   "initial",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Update("heads/main", nil, &commitHash); err != nil {
		t.Fatal(err)
	}

	gitCommitHash := strings.Repeat("b", 40)
	if err := db.SetHashMapping(ctx, &models.HashMapping{
		RepoID: repoID, GotHash: string(commitHash), GitHash: gitCommitHash, ObjectType: "commit",
	}); err != nil {
		t.Fatal(err)
	}

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	var buf bytes.Buffer
	if err := b.InfoRefs(ctx, repoIDString("alice", "repo"), "git-receive-pack", &buf); err != nil {
		t.Fatalf("InfoRefs error: %v", err)
	}

	rd := bufio.NewReader(bytes.NewReader(buf.Bytes()))
	line, err := readPktLine(rd)
	if err != nil {
		t.Fatalf("read first pkt-line: %v", err)
	}
	lineStr := string(line)

	// For receive-pack, no HEAD line — just the first ref with capabilities.
	if !strings.HasPrefix(lineStr, gitCommitHash) {
		t.Fatalf("expected first line to start with git hash, got %q", lineStr)
	}
	if !strings.Contains(lineStr, "report-status") {
		t.Fatalf("expected report-status capability, got %q", lineStr)
	}
	if !strings.Contains(lineStr, "refs/heads/main") {
		t.Fatalf("expected refs/heads/main in first line, got %q", lineStr)
	}
}

// ---------------------------------------------------------------------------
// ReceivePack — push a blob + tree + commit
// ---------------------------------------------------------------------------

func TestReceivePackStoresObjectsAndUpdatesRef(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	// Build git objects: a blob, a tree containing it, and a commit pointing at the tree.
	blobData := []byte("file content\n")
	blobGitHash := string(GitHashBytes(GitTypeBlob, blobData))

	treeData := buildGitTreeData([]gitTreeEntry{
		{mode: "100644", name: "file.txt", hash: blobGitHash},
	})
	treeGitHash := string(GitHashBytes(GitTypeTree, treeData))

	commitData := []byte(fmt.Sprintf("tree %s\nauthor Alice <alice@example.com> 1700000000 +0000\ncommitter Alice <alice@example.com> 1700000000 +0000\n\ninitial commit\n", treeGitHash))
	commitGitHash := string(GitHashBytes(GitTypeCommit, commitData))

	packObjects := []PackfileObject{
		{Type: OBJ_BLOB, Data: blobData},
		{Type: OBJ_TREE, Data: treeData},
		{Type: OBJ_COMMIT, Data: commitData},
	}
	packData, err := BuildPackfile(packObjects)
	if err != nil {
		t.Fatalf("build packfile: %v", err)
	}

	// Build pkt-line command stream.
	refCmd := fmt.Sprintf("%s %s refs/heads/main\x00report-status side-band-64k\n", gitZeroHash40, commitGitHash)
	var input bytes.Buffer
	input.Write(pktLine(refCmd))
	input.Write(pktFlush())
	input.Write(packData)

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	var output bytes.Buffer
	if err := b.ReceivePack(ctx, repoIDString("alice", "repo"), &output, &input); err != nil {
		t.Fatalf("ReceivePack error: %v", err)
	}

	// Verify the ref was created.
	refHash, err := store.Refs.Get("heads/main")
	if err != nil {
		t.Fatalf("ref heads/main not found after push: %v", err)
	}
	if refHash == "" {
		t.Fatal("expected heads/main to point to a commit")
	}

	// Verify hash mappings were persisted.
	gotBlobHash, err := db.GetGotHash(ctx, repoID, blobGitHash)
	if err != nil {
		t.Fatalf("blob hash mapping not found: %v", err)
	}
	gotTreeHash, err := db.GetGotHash(ctx, repoID, treeGitHash)
	if err != nil {
		t.Fatalf("tree hash mapping not found: %v", err)
	}
	gotCommitHash, err := db.GetGotHash(ctx, repoID, commitGitHash)
	if err != nil {
		t.Fatalf("commit hash mapping not found: %v", err)
	}

	// Verify objects are readable.
	blob, err := store.Objects.ReadBlob(object.Hash(gotBlobHash))
	if err != nil {
		t.Fatalf("read stored blob: %v", err)
	}
	if !bytes.Equal(blob.Data, blobData) {
		t.Fatalf("blob data mismatch: got %q, want %q", blob.Data, blobData)
	}

	_, err = store.Objects.ReadTree(object.Hash(gotTreeHash))
	if err != nil {
		t.Fatalf("read stored tree: %v", err)
	}

	commit, err := store.Objects.ReadCommit(object.Hash(gotCommitHash))
	if err != nil {
		t.Fatalf("read stored commit: %v", err)
	}
	if commit.Message != "initial commit\n" {
		t.Fatalf("commit message mismatch: got %q", commit.Message)
	}

	// Verify response contains "ok".
	responseStr := output.String()
	if !strings.Contains(responseStr, "unpack ok") {
		t.Fatalf("expected 'unpack ok' in response, got %q", responseStr)
	}
}

func TestReceivePackRefDeleteSetsZeroHash(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	// First push a commit so we have a ref to delete.
	blobData := []byte("content\n")
	blobGitHash := string(GitHashBytes(GitTypeBlob, blobData))
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: blobData})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetHashMapping(ctx, &models.HashMapping{
		RepoID: repoID, GotHash: string(blobHash), GitHash: blobGitHash, ObjectType: "blob",
	}); err != nil {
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
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "init",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Update("heads/feature", nil, &commitHash); err != nil {
		t.Fatal(err)
	}

	gitCommitHash := strings.Repeat("c", 40)
	if err := db.SetHashMapping(ctx, &models.HashMapping{
		RepoID: repoID, GotHash: string(commitHash), GitHash: gitCommitHash, ObjectType: "commit",
	}); err != nil {
		t.Fatal(err)
	}

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	// Delete the ref: old=commitGitHash, new=zero.
	refCmd := fmt.Sprintf("%s %s refs/heads/feature\x00report-status\n", gitCommitHash, gitZeroHash40)
	var input bytes.Buffer
	input.Write(pktLine(refCmd))
	input.Write(pktFlush())

	var output bytes.Buffer
	if err := b.ReceivePack(ctx, repoIDString("alice", "repo"), &output, &input); err != nil {
		t.Fatalf("ReceivePack error: %v", err)
	}

	// Verify the ref is gone.
	_, err = store.Refs.Get("heads/feature")
	if err == nil {
		t.Fatal("expected ref heads/feature to be deleted")
	}
}

// ---------------------------------------------------------------------------
// UploadPack — fetch objects from a populated repo
// ---------------------------------------------------------------------------

func TestUploadPackSendsPackfile(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	// Write objects into the store.
	blobData := []byte("hello world\n")
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: blobData})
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
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "initial",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create hash mappings for all objects so UploadPack can convert them.
	gitBlobHash := string(GitHashBytes(GitTypeBlob, blobData))

	_, gitTreeData := GotToGitTree(
		&object.TreeObj{Entries: []object.TreeEntry{{Name: "file.txt", BlobHash: blobHash}}},
		map[string]GitHash{"file.txt": GitHash(gitBlobHash)},
		nil,
	)
	gitTreeHash := string(GitHashBytes(GitTypeTree, gitTreeData))

	_, gitCommitData := GotToGitCommit(
		&object.CommitObj{
			TreeHash:  treeHash,
			Author:    "Alice <alice@example.com>",
			Timestamp: 1700000000,
			Message:   "initial",
		},
		GitHash(gitTreeHash),
		nil,
	)
	gitCommitHash := string(GitHashBytes(GitTypeCommit, gitCommitData))

	for _, m := range []models.HashMapping{
		{RepoID: repoID, GotHash: string(blobHash), GitHash: gitBlobHash, ObjectType: "blob"},
		{RepoID: repoID, GotHash: string(treeHash), GitHash: gitTreeHash, ObjectType: "tree"},
		{RepoID: repoID, GotHash: string(commitHash), GitHash: gitCommitHash, ObjectType: "commit"},
	} {
		if err := db.SetHashMapping(ctx, &m); err != nil {
			t.Fatal(err)
		}
	}

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	// Build want/have negotiation: want the commit, have nothing.
	var input bytes.Buffer
	input.Write(pktLine(fmt.Sprintf("want %s\n", gitCommitHash)))
	input.Write(pktFlush())
	input.Write(pktLine("done\n"))
	input.Write(pktFlush())

	var output bytes.Buffer
	if err := b.UploadPack(ctx, repoIDString("alice", "repo"), &output, &input); err != nil {
		t.Fatalf("UploadPack error: %v", err)
	}

	rd := bufio.NewReader(bytes.NewReader(output.Bytes()))

	// First line should be NAK.
	nakLine, err := readPktLine(rd)
	if err != nil {
		t.Fatalf("read NAK line: %v", err)
	}
	if !strings.HasPrefix(string(nakLine), "NAK") {
		t.Fatalf("expected NAK, got %q", string(nakLine))
	}

	// Remainder should be a valid packfile.
	remaining := output.Bytes()[len(output.Bytes())-rd.Buffered():]
	// The remaining data after the pkt-line NAK should start with the PACK header.
	// We need to find where PACK starts in the remaining output.
	packIdx := bytes.Index(output.Bytes(), []byte("PACK"))
	if packIdx < 0 {
		t.Fatal("expected PACK header in UploadPack output")
	}
	packPayload := output.Bytes()[packIdx:]

	parsed, err := ParsePackfile(bytes.NewReader(packPayload))
	if err != nil {
		t.Fatalf("parse packfile from UploadPack output: %v", err)
	}

	// Should contain 3 objects: commit, tree, blob.
	if len(parsed) != 3 {
		t.Fatalf("expected 3 objects in packfile, got %d", len(parsed))
	}

	_ = remaining // used above via packIdx
}

func TestUploadPackWithSideband(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	blobData := []byte("sideband test\n")
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: blobData})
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
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "sideband test",
	})
	if err != nil {
		t.Fatal(err)
	}

	gitBlobHash := string(GitHashBytes(GitTypeBlob, blobData))
	_, gitTreeData := GotToGitTree(
		&object.TreeObj{Entries: []object.TreeEntry{{Name: "file.txt", BlobHash: blobHash}}},
		map[string]GitHash{"file.txt": GitHash(gitBlobHash)},
		nil,
	)
	gitTreeHash := string(GitHashBytes(GitTypeTree, gitTreeData))
	_, gitCommitData := GotToGitCommit(
		&object.CommitObj{
			TreeHash:  treeHash,
			Author:    "Alice <alice@example.com>",
			Timestamp: 1700000000,
			Message:   "sideband test",
		},
		GitHash(gitTreeHash),
		nil,
	)
	gitCommitHash := string(GitHashBytes(GitTypeCommit, gitCommitData))

	for _, m := range []models.HashMapping{
		{RepoID: repoID, GotHash: string(blobHash), GitHash: gitBlobHash, ObjectType: "blob"},
		{RepoID: repoID, GotHash: string(treeHash), GitHash: gitTreeHash, ObjectType: "tree"},
		{RepoID: repoID, GotHash: string(commitHash), GitHash: gitCommitHash, ObjectType: "commit"},
	} {
		if err := db.SetHashMapping(ctx, &m); err != nil {
			t.Fatal(err)
		}
	}

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	// Request with sideband capability.
	var input bytes.Buffer
	input.Write(pktLine(fmt.Sprintf("want %s\x00side-band-64k\n", gitCommitHash)))
	input.Write(pktFlush())
	input.Write(pktLine("done\n"))
	input.Write(pktFlush())

	var output bytes.Buffer
	if err := b.UploadPack(ctx, repoIDString("alice", "repo"), &output, &input); err != nil {
		t.Fatalf("UploadPack error: %v", err)
	}

	rd := bufio.NewReader(bytes.NewReader(output.Bytes()))

	// First line: NAK.
	nakLine, err := readPktLine(rd)
	if err != nil {
		t.Fatalf("read NAK line: %v", err)
	}
	if !strings.HasPrefix(string(nakLine), "NAK") {
		t.Fatalf("expected NAK, got %q", string(nakLine))
	}

	// Next: sideband packets on channel 1 carrying packfile data.
	var packData bytes.Buffer
	for {
		frame, err := readPktLine(rd)
		if err != nil {
			t.Fatalf("read sideband frame: %v", err)
		}
		if frame == nil {
			break // flush
		}
		if len(frame) < 1 {
			t.Fatal("empty sideband frame")
		}
		channel := frame[0]
		if channel == 1 {
			packData.Write(frame[1:])
		} else if channel == 3 {
			t.Fatalf("received error on sideband channel 3: %s", string(frame[1:]))
		}
	}

	if !bytes.HasPrefix(packData.Bytes(), []byte("PACK")) {
		t.Fatal("expected sideband data to contain PACK header")
	}
}

func TestUploadPackEmptyWantsNoPackfile(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	// Send no wants, just flush + done.
	var input bytes.Buffer
	input.Write(pktFlush())

	var output bytes.Buffer
	if err := b.UploadPack(ctx, repoIDString("alice", "repo"), &output, &input); err != nil {
		t.Fatalf("UploadPack error: %v", err)
	}

	// Should get NAK and nothing else (no packfile).
	rd := bufio.NewReader(bytes.NewReader(output.Bytes()))
	nakLine, err := readPktLine(rd)
	if err != nil {
		t.Fatalf("read NAK line: %v", err)
	}
	if !strings.HasPrefix(string(nakLine), "NAK") {
		t.Fatalf("expected NAK, got %q", string(nakLine))
	}

	// No further content after NAK.
	if rd.Buffered() > 0 {
		t.Fatalf("expected no data after NAK for empty wants, but got %d bytes remaining", rd.Buffered())
	}
}

// ---------------------------------------------------------------------------
// ReceivePack — post ref update hook
// ---------------------------------------------------------------------------

func TestReceivePackInvokesPostRefUpdateHook(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	blobData := []byte("hook test\n")
	blobGitHash := string(GitHashBytes(GitTypeBlob, blobData))
	treeData := buildGitTreeData([]gitTreeEntry{
		{mode: "100644", name: "file.txt", hash: blobGitHash},
	})
	treeGitHash := string(GitHashBytes(GitTypeTree, treeData))
	commitData := []byte(fmt.Sprintf("tree %s\nauthor Alice <alice@example.com> 1700000000 +0000\ncommitter Alice <alice@example.com> 1700000000 +0000\n\nhook test\n", treeGitHash))
	commitGitHash := string(GitHashBytes(GitTypeCommit, commitData))

	packData, err := BuildPackfile([]PackfileObject{
		{Type: OBJ_BLOB, Data: blobData},
		{Type: OBJ_TREE, Data: treeData},
		{Type: OBJ_COMMIT, Data: commitData},
	})
	if err != nil {
		t.Fatal(err)
	}

	var hookCalled bool
	var hookedRef string
	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
		postRefUpdate: func(ctx context.Context, owner, repo string, repoID int64, refName string, newHash object.Hash) {
			hookCalled = true
			hookedRef = refName
		},
	}

	refCmd := fmt.Sprintf("%s %s refs/heads/main\x00report-status\n", gitZeroHash40, commitGitHash)
	var input bytes.Buffer
	input.Write(pktLine(refCmd))
	input.Write(pktFlush())
	input.Write(packData)

	var output bytes.Buffer
	if err := b.ReceivePack(ctx, repoIDString("alice", "repo"), &output, &input); err != nil {
		t.Fatalf("ReceivePack error: %v", err)
	}

	if !hookCalled {
		t.Fatal("postRefUpdate hook was not called")
	}
	if hookedRef != "heads/main" {
		t.Fatalf("expected hook to be called with ref 'heads/main', got %q", hookedRef)
	}
}

// ---------------------------------------------------------------------------
// ReceivePack — validateRef rejection
// ---------------------------------------------------------------------------

func TestReceivePackValidateRefRejection(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	blobData := []byte("rejected\n")
	blobGitHash := string(GitHashBytes(GitTypeBlob, blobData))
	treeData := buildGitTreeData([]gitTreeEntry{
		{mode: "100644", name: "file.txt", hash: blobGitHash},
	})
	treeGitHash := string(GitHashBytes(GitTypeTree, treeData))
	commitData := []byte(fmt.Sprintf("tree %s\nauthor Alice <alice@example.com> 1700000000 +0000\ncommitter Alice <alice@example.com> 1700000000 +0000\n\nrejected\n", treeGitHash))
	commitGitHash := string(GitHashBytes(GitTypeCommit, commitData))

	packData, err := BuildPackfile([]PackfileObject{
		{Type: OBJ_BLOB, Data: blobData},
		{Type: OBJ_TREE, Data: treeData},
		{Type: OBJ_COMMIT, Data: commitData},
	})
	if err != nil {
		t.Fatal(err)
	}

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
		validateRef: func(ctx context.Context, owner, repo string, repoID int64, refName string, oldHash, newHash object.Hash) error {
			return fmt.Errorf("protected branch")
		},
	}

	refCmd := fmt.Sprintf("%s %s refs/heads/main\x00report-status\n", gitZeroHash40, commitGitHash)
	var input bytes.Buffer
	input.Write(pktLine(refCmd))
	input.Write(pktFlush())
	input.Write(packData)

	var output bytes.Buffer
	if err := b.ReceivePack(ctx, repoIDString("alice", "repo"), &output, &input); err != nil {
		t.Fatalf("ReceivePack error: %v", err)
	}

	responseStr := output.String()
	if !strings.Contains(responseStr, "protected branch") {
		t.Fatalf("expected 'protected branch' in rejection response, got %q", responseStr)
	}

	// Ref should not exist.
	_, err = store.Refs.Get("heads/main")
	if err == nil {
		t.Fatal("expected ref to not be created when validateRef rejects")
	}
}

// ---------------------------------------------------------------------------
// Entity extraction on Go file commit
// ---------------------------------------------------------------------------

func TestReceivePackEntityExtractionGoFile(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	goSource := []byte("package main\n\nfunc Calculate(x int) int { return x * 2 }\n\ntype Order struct {\n\tID int\n\tName string\n}\n")
	blobGitHash := string(GitHashBytes(GitTypeBlob, goSource))

	treeData := buildGitTreeData([]gitTreeEntry{
		{mode: "100644", name: "calc.go", hash: blobGitHash},
	})
	treeGitHash := string(GitHashBytes(GitTypeTree, treeData))

	commitData := []byte(fmt.Sprintf("tree %s\nauthor Alice <alice@example.com> 1700000000 +0000\ncommitter Alice <alice@example.com> 1700000000 +0000\n\nadd calc\n", treeGitHash))
	commitGitHash := string(GitHashBytes(GitTypeCommit, commitData))

	packData, err := BuildPackfile([]PackfileObject{
		{Type: OBJ_BLOB, Data: goSource},
		{Type: OBJ_TREE, Data: treeData},
		{Type: OBJ_COMMIT, Data: commitData},
	})
	if err != nil {
		t.Fatal(err)
	}

	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return store, nil
		},
		db: db,
		getRepo: func(ctx context.Context, owner, repo string) (int64, error) {
			return repoID, nil
		},
	}

	refCmd := fmt.Sprintf("%s %s refs/heads/main\x00report-status\n", gitZeroHash40, commitGitHash)
	var input bytes.Buffer
	input.Write(pktLine(refCmd))
	input.Write(pktFlush())
	input.Write(packData)

	var output bytes.Buffer
	if err := b.ReceivePack(ctx, repoIDString("alice", "repo"), &output, &input); err != nil {
		t.Fatalf("ReceivePack error: %v", err)
	}

	responseStr := output.String()
	if !strings.Contains(responseStr, "unpack ok") {
		t.Fatalf("expected 'unpack ok', got %q", responseStr)
	}

	// After entity extraction, the commit should be rewritten with entity metadata.
	// The git hash should now map to a different graft commit (the rewritten one).
	gotCommitHashStr, err := db.GetGotHash(ctx, repoID, commitGitHash)
	if err != nil {
		t.Fatalf("commit hash mapping not found: %v", err)
	}

	commit, err := store.Objects.ReadCommit(object.Hash(gotCommitHashStr))
	if err != nil {
		t.Fatalf("read rewritten commit: %v", err)
	}

	tree, err := store.Objects.ReadTree(commit.TreeHash)
	if err != nil {
		t.Fatalf("read rewritten tree: %v", err)
	}

	// The tree should have one entry (calc.go) with entity list attached.
	if len(tree.Entries) != 1 {
		t.Fatalf("expected 1 tree entry, got %d", len(tree.Entries))
	}
	entry := tree.Entries[0]
	if entry.Name != "calc.go" {
		t.Fatalf("expected entry name 'calc.go', got %q", entry.Name)
	}
	if entry.EntityListHash == "" {
		t.Fatal("expected entity list hash to be populated after entity extraction")
	}

	// Read the entity list and verify it has entities.
	entityList, err := store.Objects.ReadEntityList(entry.EntityListHash)
	if err != nil {
		t.Fatalf("read entity list: %v", err)
	}
	if len(entityList.EntityRefs) == 0 {
		t.Fatal("expected non-empty entity refs from Go source file")
	}

	// Verify we find the expected entities (Calculate function and Order struct).
	foundFunc := false
	foundStruct := false
	for _, entityHash := range entityList.EntityRefs {
		e, err := store.Objects.ReadEntity(entityHash)
		if err != nil {
			continue
		}
		if e.Name == "Calculate" {
			foundFunc = true
		}
		if e.Name == "Order" {
			foundStruct = true
		}
	}
	if !foundFunc {
		t.Fatal("expected entity 'Calculate' to be extracted")
	}
	if !foundStruct {
		t.Fatal("expected entity 'Order' to be extracted")
	}
}

// ---------------------------------------------------------------------------
// authorizeWithRepoIDString
// ---------------------------------------------------------------------------

func TestAuthorizeWithRepoIDStringNilAuthorize(t *testing.T) {
	fn := authorizeWithRepoIDString(nil, nil)
	repoID, status, err := fn(nil, "alice", "repo", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != 0 {
		t.Fatalf("unexpected status: %d", status)
	}
	owner, repo := splitRepoID(repoID)
	if owner != "alice" || repo != "repo" {
		t.Fatalf("expected owner=alice repo=repo, got owner=%q repo=%q", owner, repo)
	}
}

// ---------------------------------------------------------------------------
// InfoRefs with getStore error
// ---------------------------------------------------------------------------

func TestInfoRefsRepoNotFound(t *testing.T) {
	ctx := context.Background()
	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return nil, fmt.Errorf("not found")
		},
	}

	var buf bytes.Buffer
	err := b.InfoRefs(ctx, repoIDString("alice", "missing"), "git-upload-pack", &buf)
	if err == nil {
		t.Fatal("expected error for missing repo")
	}
	if !strings.Contains(err.Error(), "repository not found") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

// ---------------------------------------------------------------------------
// ReceivePack with missing repo
// ---------------------------------------------------------------------------

func TestReceivePackRepoNotFound(t *testing.T) {
	ctx := context.Background()
	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return nil, fmt.Errorf("not found")
		},
	}

	var input, output bytes.Buffer
	err := b.ReceivePack(ctx, repoIDString("alice", "missing"), &output, &input)
	if err == nil {
		t.Fatal("expected error for missing repo")
	}
	if !strings.Contains(err.Error(), "repository not found") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

// ---------------------------------------------------------------------------
// UploadPack with missing repo
// ---------------------------------------------------------------------------

func TestUploadPackRepoNotFound(t *testing.T) {
	ctx := context.Background()
	b := &orchardBackend{
		getStore: func(owner, repo string) (*gotstore.RepoStore, error) {
			return nil, fmt.Errorf("not found")
		},
	}

	var input, output bytes.Buffer
	err := b.UploadPack(ctx, repoIDString("alice", "missing"), &output, &input)
	if err == nil {
		t.Fatal("expected error for missing repo")
	}
	if !strings.Contains(err.Error(), "repository not found") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func openTestDB(t *testing.T, tmpDir string) database.DB {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return db
}

func setupTestUserAndRepo(t *testing.T, ctx context.Context, db database.DB, tmpDir string) (*models.Repository, int64) {
	t.Helper()
	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	repo := &models.Repository{
		OwnerUserID:   &user.ID,
		Name:          "repo",
		DefaultBranch: "main",
		StoragePath:   filepath.Join(tmpDir, "repo"),
	}
	if err := db.CreateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	return repo, repo.ID
}

func setupTestUserAndRepoWithStore(t *testing.T, ctx context.Context, db database.DB, tmpDir string) (*gotstore.RepoStore, int64) {
	t.Helper()
	repo, repoID := setupTestUserAndRepo(t, ctx, db, tmpDir)
	store, err := gotstore.Open(repo.StoragePath)
	if err != nil {
		t.Fatal(err)
	}
	return store, repoID
}

type gitTreeEntry struct {
	mode string
	name string
	hash string // 40-char hex git hash
}

func buildGitTreeData(entries []gitTreeEntry) []byte {
	var buf bytes.Buffer
	for _, e := range entries {
		fmt.Fprintf(&buf, "%s %s\x00", e.mode, e.name)
		buf.Write(hexToBytes(e.hash))
	}
	return buf.Bytes()
}
