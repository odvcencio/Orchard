package gitinterop

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"testing"

	gotstore "github.com/odvcencio/orchard/internal/graftstore"
)

func TestWriteReceivePackLineSidebandCarriesPktLine(t *testing.T) {
	rec := httptest.NewRecorder()

	writeReceivePackLine(rec, "unpack ok\n", true)

	outer := bufio.NewReader(bytes.NewReader(rec.Body.Bytes()))
	frame, err := readPktLine(outer)
	if err != nil {
		t.Fatalf("read sideband frame: %v", err)
	}
	if len(frame) < 2 {
		t.Fatalf("expected sideband frame payload, got %q", string(frame))
	}
	if frame[0] != 1 {
		t.Fatalf("expected sideband channel 1, got %d", frame[0])
	}

	inner := bufio.NewReader(bytes.NewReader(frame[1:]))
	line, err := readPktLine(inner)
	if err != nil {
		t.Fatalf("read inner pkt-line: %v", err)
	}
	if string(line) != "unpack ok\n" {
		t.Fatalf("expected inner pkt-line 'unpack ok\\n', got %q", string(line))
	}
}

func TestSendReceivePackResultSidebandIncludesInnerFlush(t *testing.T) {
	rec := httptest.NewRecorder()

	sendReceivePackResult(rec, "", []refUpdate{{refName: "refs/heads/main"}}, map[string]string{}, true)

	outer := bufio.NewReader(bytes.NewReader(rec.Body.Bytes()))

	first, err := readPktLine(outer)
	if err != nil {
		t.Fatalf("read first sideband frame: %v", err)
	}
	assertInnerPktLine(t, first, "unpack ok\n")

	second, err := readPktLine(outer)
	if err != nil {
		t.Fatalf("read second sideband frame: %v", err)
	}
	assertInnerPktLine(t, second, "ok refs/heads/main\n")

	third, err := readPktLine(outer)
	if err != nil {
		t.Fatalf("read third sideband frame: %v", err)
	}
	if len(third) < 5 || third[0] != 1 || string(third[1:]) != "0000" {
		t.Fatalf("expected sideband inner flush, got %q", string(third))
	}

	final, err := readPktLine(outer)
	if err != nil {
		t.Fatalf("read final outer flush: %v", err)
	}
	if final != nil {
		t.Fatalf("expected final outer flush packet, got %q", string(final))
	}
}

func assertInnerPktLine(t *testing.T, sidebandFrame []byte, want string) {
	t.Helper()
	if len(sidebandFrame) < 2 {
		t.Fatalf("expected sideband frame payload, got %q", string(sidebandFrame))
	}
	if sidebandFrame[0] != 1 {
		t.Fatalf("expected sideband channel 1, got %d", sidebandFrame[0])
	}
	inner := bufio.NewReader(bytes.NewReader(sidebandFrame[1:]))
	got, err := readPktLine(inner)
	if err != nil {
		t.Fatalf("read inner pkt-line: %v", err)
	}
	if string(got) != want {
		t.Fatalf("expected inner pkt-line %q, got %q", want, string(got))
	}
}

func TestSendReceivePackResultErrorOmitsUnpackOk(t *testing.T) {
	rec := httptest.NewRecorder()
	sendReceivePackResult(rec, "unpack error: corrupt pack", nil, nil, true)

	outer := bufio.NewReader(bytes.NewReader(rec.Body.Bytes()))
	first, err := readPktLine(outer)
	if err != nil {
		t.Fatalf("read first sideband frame: %v", err)
	}
	assertInnerPktLine(t, first, "unpack error: corrupt pack\n")

	second, err := readPktLine(outer)
	if err != nil {
		t.Fatalf("read second sideband frame: %v", err)
	}
	if len(second) < 5 || second[0] != 1 || string(second[1:]) != "0000" {
		t.Fatalf("expected sideband inner flush after error, got %q", string(second))
	}
}

func TestReceivePackShallowPrefixPreservesSidebandAndUnpacksBoundaryCommit(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db := openTestDB(t, tmpDir)
	defer db.Close()

	store, repoID := setupTestUserAndRepoWithStore(t, ctx, db, tmpDir)

	blobData := []byte("shallow hello\n")
	blobGitHash := string(GitHashBytes(GitTypeBlob, blobData))
	treeData := buildGitTreeData([]gitTreeEntry{
		{mode: "100644", name: "hello.txt", hash: blobGitHash},
	})
	treeGitHash := string(GitHashBytes(GitTypeTree, treeData))

	// Shallow boundary commit references an older parent hash that is absent from both packfile and DB.
	missingParent := "1111111111111111111111111111111111111111"
	commitData := []byte(fmt.Sprintf(
		"tree %s\nparent %s\nauthor Alice <alice@example.com> 1700000000 +0000\ncommitter Alice <alice@example.com> 1700000000 +0000\n\nshallow boundary commit\n",
		treeGitHash, missingParent,
	))
	commitGitHash := string(GitHashBytes(GitTypeCommit, commitData))

	packData, err := BuildPackfile([]PackfileObject{
		{Type: OBJ_BLOB, Data: blobData},
		{Type: OBJ_TREE, Data: treeData},
		{Type: OBJ_COMMIT, Data: commitData},
	})
	if err != nil {
		t.Fatalf("build packfile: %v", err)
	}

	// Leading shallow pkt-line BEFORE the first ref-update command carrying side-band-64k.
	var input bytes.Buffer
	input.Write(pktLine(fmt.Sprintf("shallow %s\n", commitGitHash)))
	input.Write(pktLine(fmt.Sprintf("%s %s refs/heads/main\x00report-status side-band-64k\n", gitZeroHash40, commitGitHash)))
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

	// Response MUST be sideband-1 framed (not raw "unpack ok\n" which triggers Git "bad band #117").
	outer := bufio.NewReader(bytes.NewReader(output.Bytes()))
	first, err := readPktLine(outer)
	if err != nil {
		t.Fatalf("read first sideband frame: %v", err)
	}
	assertInnerPktLine(t, first, "unpack ok\n")

	second, err := readPktLine(outer)
	if err != nil {
		t.Fatalf("read second sideband frame: %v", err)
	}
	assertInnerPktLine(t, second, "ok refs/heads/main\n")

	// Ref heads/main must be updated and stored commit must have grafted cleanly with 0 parents.
	refHash, err := store.Refs.Get("heads/main")
	if err != nil || refHash == "" {
		t.Fatalf("expected heads/main ref after shallow push, got hash=%q err=%v", refHash, err)
	}
	commitObj, err := store.Objects.ReadCommit(refHash)
	if err != nil {
		t.Fatalf("read stored commit: %v", err)
	}
	if len(commitObj.Parents) != 0 {
		t.Fatalf("expected shallow boundary commit to omit missing parent, got %v", commitObj.Parents)
	}
}
