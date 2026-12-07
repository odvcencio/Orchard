package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
	"golang.org/x/crypto/ssh"
)

func TestBrowseServiceGetCommitVerifiesSignedCommit(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	db, err := database.OpenSQLite(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	repoSvc := NewRepoService(db, filepath.Join(tmpDir, "repos"))
	_, err = repoSvc.Create(ctx, user.ID, "repo", "", false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := repoSvc.OpenStore(ctx, "alice", "repo")
	if err != nil {
		t.Fatal(err)
	}

	pubKeyText, signer, err := generateTestSigner()
	if err != nil {
		t.Fatal(err)
	}
	pubKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pubKeyText))
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(pubKey.Marshal())
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:])
	if err := db.CreateSSHKey(ctx, &models.SSHKey{
		UserID:      user.ID,
		Name:        "test",
		Fingerprint: fp,
		PublicKey:   pubKeyText,
		KeyType:     pubKey.Type(),
	}); err != nil {
		t.Fatal(err)
	}

	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\n\nfunc main() {}\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{{Name: "main.go", BlobHash: blobHash}}})
	if err != nil {
		t.Fatal(err)
	}

	commit := &object.CommitObj{
		TreeHash:  treeHash,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "signed",
	}
	sig, err := signCommitForTest(commit, signer)
	if err != nil {
		t.Fatal(err)
	}
	commit.Signature = sig

	commitHash, err := store.Objects.WriteCommit(commit)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	browse := NewBrowseService(repoSvc)
	info, err := browse.GetCommit(ctx, "alice", "repo", string(commitHash))
	if err != nil {
		t.Fatal(err)
	}
	if !info.Verified {
		t.Fatalf("expected verified commit")
	}
	if info.Signer != "alice" {
		t.Fatalf("expected signer alice, got %q", info.Signer)
	}
	if strings.TrimSpace(info.Signature) == "" {
		t.Fatalf("expected signature in commit info")
	}

	commits, err := browse.ListCommits(ctx, "alice", "repo", "main", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) == 0 {
		t.Fatalf("expected commit in list")
	}
	if !commits[0].Verified {
		t.Fatalf("expected listed commit to be verified")
	}
}

func TestBrowseServiceGetCommitUnverifiedWhenKeyUnknown(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	db, err := database.OpenSQLite(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	repoSvc := NewRepoService(db, filepath.Join(tmpDir, "repos"))
	_, err = repoSvc.Create(ctx, user.ID, "repo", "", false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := repoSvc.OpenStore(ctx, "alice", "repo")
	if err != nil {
		t.Fatal(err)
	}

	_, signer, err := generateTestSigner()
	if err != nil {
		t.Fatal(err)
	}
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{{Name: "main.go", BlobHash: blobHash}}})
	if err != nil {
		t.Fatal(err)
	}
	commit := &object.CommitObj{TreeHash: treeHash, Author: "alice", Timestamp: 1700000001, Message: "signed"}
	sig, err := signCommitForTest(commit, signer)
	if err != nil {
		t.Fatal(err)
	}
	commit.Signature = sig

	commitHash, err := store.Objects.WriteCommit(commit)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatal(err)
	}

	browse := NewBrowseService(repoSvc)
	info, err := browse.GetCommit(ctx, "alice", "repo", string(commitHash))
	if err != nil {
		t.Fatal(err)
	}
	if info.Verified {
		t.Fatalf("expected unverified commit when signing key is unknown")
	}
}

func TestBrowseServiceListCommitsPrefersNewestReachableCommits(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	db, err := database.OpenSQLite(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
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

	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\n")})
	if err != nil {
		t.Fatal(err)
	}
	treeHash, err := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{{Name: "main.go", BlobHash: blobHash}}})
	if err != nil {
		t.Fatal(err)
	}

	baseHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "alice",
		Timestamp: 100,
		Message:   "base",
	})
	if err != nil {
		t.Fatal(err)
	}
	mainHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Parents:   []object.Hash{baseHash},
		Author:    "alice",
		Timestamp: 200,
		Message:   "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	sideHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Parents:   []object.Hash{baseHash},
		Author:    "alice",
		Timestamp: 300,
		Message:   "side",
	})
	if err != nil {
		t.Fatal(err)
	}
	mergeHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Parents:   []object.Hash{mainHash, sideHash},
		Author:    "alice",
		Timestamp: 400,
		Message:   "merge",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", mergeHash); err != nil {
		t.Fatal(err)
	}

	browse := NewBrowseService(repoSvc)
	commits, err := browse.ListCommits(ctx, "alice", "repo", "main", 4, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 4 {
		t.Fatalf("expected 4 commits, got %d", len(commits))
	}

	got := []string{commits[0].Message, commits[1].Message, commits[2].Message, commits[3].Message}
	want := []string{"merge", "side", "main", "base"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("commit order = %v, want %v", got, want)
		}
	}
}

func generateTestSigner() (string, ssh.Signer, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return "", nil, err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))), signer, nil
}

func signCommitForTest(commit *object.CommitObj, signer ssh.Signer) (string, error) {
	payload := commitSigningPayloadForVerification(commit)
	sig, err := signer.Sign(rand.Reader, payload)
	if err != nil {
		return "", err
	}
	pubB64 := base64.StdEncoding.EncodeToString(signer.PublicKey().Marshal())
	sigB64 := base64.StdEncoding.EncodeToString(sig.Blob)
	return fmt.Sprintf("sshsig-v1:%s:%s:%s", sig.Format, pubB64, sigB64), nil
}
