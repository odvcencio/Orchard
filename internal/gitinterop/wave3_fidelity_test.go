package gitinterop

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/pkg/githttp"
)

func setupWave3Repo(t *testing.T) (*database.SQLiteDB, *gotstore.RepoStore, int64, *orchardBackend) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := database.OpenSQLite(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store, err := gotstore.Open(filepath.Join(tmp, "repo"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	u := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	repoModel := &models.Repository{OwnerUserID: &u.ID, Name: "demo", DefaultBranch: "main"}
	if err := db.CreateRepository(ctx, repoModel); err != nil {
		t.Fatal(err)
	}
	h := NewSmartHTTPHandler(
		func(owner, repo string) (*gotstore.RepoStore, error) { return store, nil },
		db,
		func(ctx context.Context, owner, repo string) (int64, error) { return repoModel.ID, nil },
		nil,
		nil,
	)
	return db, store, repoModel.ID, h.backend
}

func makeGitTreeEntry(mode, name string, shaHex string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %s\x00", mode, name)
	b.Write(hexToBytes(shaHex))
	return b.Bytes()
}

func TestSignedCommitRoundTripsBitForBit(t *testing.T) {
	ctx := context.Background()
	_, _, _, backend := setupWave3Repo(t)

	blobData := []byte("hello signed world\n")
	blobHash := GitHashBytes(GitTypeBlob, blobData)
	treeData := makeGitTreeEntry("100644", "README.md", string(blobHash))
	treeHash := GitHashBytes(GitTypeTree, treeData)

	signedCommitData := []byte(fmt.Sprintf(
		"tree %s\nauthor Alice <alice@example.com> 1700000000 -0700\ncommitter Alice <alice@example.com> 1700000000 -0700\ngpgsig -----BEGIN SSH SIGNATURE-----\n U1NIU0lHAAAAAQAAADMAAAALc3NoLWVkMjU1MTk=\n -----END SSH SIGNATURE-----\nencoding UTF-8\n\nSigned commit message\n",
		treeHash,
	))
	commitHash := GitHashBytes(GitTypeCommit, signedCommitData)

	packData, err := BuildPackfile([]PackfileObject{
		{Type: OBJ_BLOB, Data: blobData},
		{Type: OBJ_TREE, Data: treeData},
		{Type: OBJ_COMMIT, Data: signedCommitData},
	})
	if err != nil {
		t.Fatalf("BuildPackfile: %v", err)
	}

	var pushBody bytes.Buffer
	pushBody.Write(githttp.PktLine(fmt.Sprintf("%s %s refs/heads/main\x00report-status\n", gitZeroHash40, commitHash)))
	pushBody.Write(githttp.PktFlush())
	pushBody.Write(packData)

	var pushResp bytes.Buffer
	if err := backend.ReceivePack(ctx, repoIDString("alice", "demo"), &pushResp, &pushBody); err != nil {
		t.Fatalf("ReceivePack: %v", err)
	}
	if !strings.Contains(pushResp.String(), "ok refs/heads/main") {
		t.Fatalf("unexpected ReceivePack response: %q", pushResp.String())
	}

	// Fetch back via UploadPack and verify the signed commit SHA-1 and bytes are bit-for-bit identical!
	var uploadReq bytes.Buffer
	uploadReq.Write(githttp.PktLine(fmt.Sprintf("want %s\n", commitHash)))
	uploadReq.Write(githttp.PktFlush())
	uploadReq.Write(githttp.PktLine("done\n"))

	var uploadResp bytes.Buffer
	if err := backend.UploadPack(ctx, repoIDString("alice", "demo"), &uploadResp, &uploadReq); err != nil {
		t.Fatalf("UploadPack: %v", err)
	}

	raw := uploadResp.Bytes()
	packIdx := bytes.Index(raw, []byte("PACK"))
	if packIdx < 0 {
		t.Fatalf("UploadPack response missing PACK: %q", string(raw))
	}
	objs, err := ParsePackfile(bytes.NewReader(raw[packIdx:]))
	if err != nil {
		t.Fatalf("ParsePackfile upload: %v", err)
	}
	foundSigned := false
	for _, o := range objs {
		if o.Type == OBJ_COMMIT {
			gotHash := GitHashBytes(GitTypeCommit, o.Data)
			if gotHash != commitHash {
				t.Fatalf("signed commit hash drifted: got %s want %s\nbytes=%q", gotHash, commitHash, string(o.Data))
			}
			if !bytes.Equal(o.Data, signedCommitData) {
				t.Fatalf("signed commit bytes drifted:\ngot:  %q\nwant: %q", string(o.Data), string(signedCommitData))
			}
			foundSigned = true
		}
	}
	if !foundSigned {
		t.Fatal("signed commit object missing from UploadPack response")
	}
}

func TestModeOnlyTreeChangeSucceedsOnSQLite(t *testing.T) {
	ctx := context.Background()
	_, _, _, backend := setupWave3Repo(t)

	blobData := []byte("#!/bin/sh\necho hi\n")
	blobHash := GitHashBytes(GitTypeBlob, blobData)

	tree1Data := makeGitTreeEntry("100644", "run.sh", string(blobHash))
	tree1Hash := GitHashBytes(GitTypeTree, tree1Data)
	commit1Data := []byte(fmt.Sprintf("tree %s\nauthor Alice <alice@example.com> 1700000000 +0000\ncommitter Alice <alice@example.com> 1700000000 +0000\n\nadd script\n", tree1Hash))
	commit1Hash := GitHashBytes(GitTypeCommit, commit1Data)

	// Same blob content, only executable bit changed (100644 -> 100755): distinct Git tree hash, identical Graft tree hash!
	tree2Data := makeGitTreeEntry("100755", "run.sh", string(blobHash))
	tree2Hash := GitHashBytes(GitTypeTree, tree2Data)
	if tree1Hash == tree2Hash {
		t.Fatal("expected distinct Git tree hashes for mode change")
	}
	commit2Data := []byte(fmt.Sprintf("tree %s\nparent %s\nauthor Alice <alice@example.com> 1700000100 +0000\ncommitter Alice <alice@example.com> 1700000100 +0000\n\nchmod +x\n", tree2Hash, commit1Hash))
	commit2Hash := GitHashBytes(GitTypeCommit, commit2Data)

	packData, err := BuildPackfile([]PackfileObject{
		{Type: OBJ_BLOB, Data: blobData},
		{Type: OBJ_TREE, Data: tree1Data},
		{Type: OBJ_COMMIT, Data: commit1Data},
		{Type: OBJ_TREE, Data: tree2Data},
		{Type: OBJ_COMMIT, Data: commit2Data},
	})
	if err != nil {
		t.Fatal(err)
	}

	var pushBody bytes.Buffer
	pushBody.Write(githttp.PktLine(fmt.Sprintf("%s %s refs/heads/main\x00report-status\n", gitZeroHash40, commit2Hash)))
	pushBody.Write(githttp.PktFlush())
	pushBody.Write(packData)

	var pushResp bytes.Buffer
	if err := backend.ReceivePack(ctx, repoIDString("alice", "demo"), &pushResp, &pushBody); err != nil {
		t.Fatalf("ReceivePack mode-only change: %v", err)
	}
	if !strings.Contains(pushResp.String(), "ok refs/heads/main") {
		t.Fatalf("mode-only tree push rejected: %q", pushResp.String())
	}
}

func TestPackfileVerifiesTrailerChecksumAndBoundsDelta(t *testing.T) {
	packData, err := BuildPackfile([]PackfileObject{
		{Type: OBJ_BLOB, Data: []byte("checksum test\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	corrupted := append([]byte(nil), packData...)
	corrupted[len(corrupted)-1] ^= 0xff
	if _, err := ParsePackfile(bytes.NewReader(corrupted)); err == nil {
		t.Fatal("expected ParsePackfile to reject corrupted trailing SHA-1 checksum")
	}

	// Oversized declared delta result size must be rejected before allocation.
	var badDelta bytes.Buffer
	badDelta.WriteByte(0x04)                                 // base size = 4
	badDelta.Write([]byte{0x80, 0x80, 0x80, 0x80, 0x04})     // huge result size (~1 GiB)
	if _, err := applyDeltaBounded([]byte("abcd"), badDelta.Bytes(), 1024); err == nil {
		t.Fatal("expected oversized delta result size to be rejected")
	}
}

func TestUploadPackHonorsPostFlushHaveLines(t *testing.T) {
	ctx := context.Background()
	_, _, _, backend := setupWave3Repo(t)

	b1 := []byte("v1\n")
	b1h := GitHashBytes(GitTypeBlob, b1)
	t1 := makeGitTreeEntry("100644", "a.txt", string(b1h))
	t1h := GitHashBytes(GitTypeTree, t1)
	c1 := []byte(fmt.Sprintf("tree %s\nauthor Alice <a@example.com> 1700000000 +0000\ncommitter Alice <a@example.com> 1700000000 +0000\n\nc1\n", t1h))
	c1h := GitHashBytes(GitTypeCommit, c1)

	b2 := []byte("v2\n")
	b2h := GitHashBytes(GitTypeBlob, b2)
	t2 := makeGitTreeEntry("100644", "a.txt", string(b2h))
	t2h := GitHashBytes(GitTypeTree, t2)
	c2 := []byte(fmt.Sprintf("tree %s\nparent %s\nauthor Alice <a@example.com> 1700000100 +0000\ncommitter Alice <a@example.com> 1700000100 +0000\n\nc2\n", t2h, c1h))
	c2h := GitHashBytes(GitTypeCommit, c2)

	packData, _ := BuildPackfile([]PackfileObject{
		{Type: OBJ_BLOB, Data: b1},
		{Type: OBJ_TREE, Data: t1},
		{Type: OBJ_COMMIT, Data: c1},
		{Type: OBJ_BLOB, Data: b2},
		{Type: OBJ_TREE, Data: t2},
		{Type: OBJ_COMMIT, Data: c2},
	})
	var pushBody bytes.Buffer
	pushBody.Write(githttp.PktLine(fmt.Sprintf("%s %s refs/heads/main\x00report-status\n", gitZeroHash40, c2h)))
	pushBody.Write(githttp.PktFlush())
	pushBody.Write(packData)
	var pushResp bytes.Buffer
	if err := backend.ReceivePack(ctx, repoIDString("alice", "demo"), &pushResp, &pushBody); err != nil {
		t.Fatal(err)
	}

	// Incremental fetch: want c2, flush, have c1, done!
	var req bytes.Buffer
	req.Write(githttp.PktLine(fmt.Sprintf("want %s\n", c2h)))
	req.Write(githttp.PktFlush())
	req.Write(githttp.PktLine(fmt.Sprintf("have %s\n", c1h)))
	req.Write(githttp.PktLine("done\n"))

	var resp bytes.Buffer
	if err := backend.UploadPack(ctx, repoIDString("alice", "demo"), &resp, &req); err != nil {
		t.Fatalf("UploadPack: %v", err)
	}
	raw := resp.Bytes()
	packIdx := bytes.Index(raw, []byte("PACK"))
	if packIdx < 0 {
		t.Fatalf("expected PACK in incremental fetch response")
	}
	objs, err := ParsePackfile(bytes.NewReader(raw[packIdx:]))
	if err != nil {
		t.Fatalf("ParsePackfile: %v", err)
	}
	for _, o := range objs {
		h := GitHash(gitHashRaw(o.Type, o.Data))
		if h == c1h || h == t1h || h == b1h {
			t.Fatalf("incremental fetch re-sent object %s already covered by client have %s", h, c1h)
		}
	}
	if len(objs) != 3 {
		t.Fatalf("expected exactly 3 incremental objects (c2, t2, b2), got %d", len(objs))
	}
}

func TestPushMirrorPropagatesRefDeletionAndValidatesReport(t *testing.T) {
	ctx := context.Background()
	srcDB, srcStore, srcRepoID, _ := setupWave3Repo(t)
	dstDB, dstStore, dstRepoID, _ := setupWave3Repo(t)

	blobHash, _ := srcStore.Objects.WriteBlob(&object.Blob{Data: []byte("branch data\n")})
	treeHash, _ := srcStore.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{{Name: "a.txt", BlobHash: blobHash}}})
	commitHash, _ := srcStore.Objects.WriteCommit(&object.CommitObj{TreeHash: treeHash, Author: "Alice <a@example.com>", Timestamp: 1700000000, Message: "init\n"})
	_ = srcStore.Refs.Set("heads/main", commitHash)
	_ = srcStore.Refs.Set("heads/temp", commitHash)

	dstHandler := NewSmartHTTPHandler(
		func(owner, repo string) (*gotstore.RepoStore, error) { return dstStore, nil },
		dstDB,
		func(ctx context.Context, owner, repo string) (int64, error) { return dstRepoID, nil },
		nil,
		nil,
	)
	mux := http.NewServeMux()
	dstHandler.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	remoteURL := ts.URL + "/git/alice/demo.git"

	if _, err := PushMirrorToRemote(ctx, srcStore, srcDB, srcRepoID, remoteURL, "", ts.Client()); err != nil {
		t.Fatalf("initial mirror push: %v", err)
	}
	if _, err := dstStore.Refs.Get("heads/temp"); err != nil {
		t.Fatalf("expected heads/temp on remote after initial mirror: %v", err)
	}

	// Delete heads/temp locally and mirror again -> remote heads/temp should be deleted!
	if err := srcStore.Refs.Delete("heads/temp"); err != nil {
		t.Fatal(err)
	}
	stats, err := PushMirrorToRemote(ctx, srcStore, srcDB, srcRepoID, remoteURL, "", ts.Client())
	if err != nil {
		t.Fatalf("delete mirror push: %v", err)
	}
	if stats.RefsUpdated != 1 {
		t.Fatalf("expected 1 deleted ref update, got %+v", stats)
	}
	if _, err := dstStore.Refs.Get("heads/temp"); err == nil {
		t.Fatal("expected heads/temp to be deleted on remote mirror")
	}

	// Strict report parsing tests.
	if err := parseReceivePackReport(nil, false, true, []string{"refs/heads/main"}); err == nil {
		t.Fatal("expected empty report-status response to fail")
	}
	missingOK := append([]byte(nil), githttp.PktLine("unpack ok\n")...)
	missingOK = append(missingOK, githttp.PktFlush()...)
	if err := parseReceivePackReport(missingOK, false, true, []string{"refs/heads/main"}); err == nil {
		t.Fatal("expected status report missing 'ok refs/heads/main' to fail")
	}
	truncated := []byte("0010trunc")
	if err := parseReceivePackReport(truncated, false, true, []string{"refs/heads/main"}); err == nil {
		t.Fatal("expected truncated status report to fail")
	}
}
