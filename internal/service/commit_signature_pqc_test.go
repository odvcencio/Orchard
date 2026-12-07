package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/graft/pkg/pqc"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

func TestBrowseServiceVerifiesPQCCommitSignatureAndRejectsTamper(t *testing.T) {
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
	if _, err := repoSvc.Create(ctx, user.ID, "pqc-repo", "", false); err != nil {
		t.Fatal(err)
	}
	store, err := repoSvc.OpenStore(ctx, "alice", "pqc-repo")
	if err != nil {
		t.Fatal(err)
	}

	priv, pub, err := pqc.GenerateHybridKeypair()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSSHKey(ctx, &models.SSHKey{
		UserID:      user.ID,
		Name:        "alice-pqc",
		Fingerprint: pub.Fingerprint(),
		PublicKey:   string(pub.MarshalAuthorized()),
		KeyType:     pqc.HybridAlgorithm,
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
		Author:    "alice <alice@example.com>",
		Timestamp: 1735000000,
		Message:   "feat: quantum-safe commit",
	}
	sig, err := priv.Sign(commitSigningPayloadForVerification(commit))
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

	browseSvc := NewBrowseService(repoSvc)
	info, err := browseSvc.GetCommit(ctx, "alice", "pqc-repo", string(commitHash))
	if err != nil {
		t.Fatalf("GetCommit: %v", err)
	}
	if !info.Verified || !info.QuantumResistant {
		t.Fatalf("expected PQC verified commit, got verified=%v quantum_resistant=%v", info.Verified, info.QuantumResistant)
	}
	if info.Signer != "alice" {
		t.Fatalf("expected signer alice, got %q", info.Signer)
	}
	if info.SignatureAlgorithm != pqc.HybridAlgorithm {
		t.Fatalf("unexpected algorithm: %q", info.SignatureAlgorithm)
	}

	// Tampered commit message must fail verification.
	tampered := *commit
	tampered.Message = "tampered message"
	res, err := verifyCommitSignatureDetail(ctx, db, &tampered)
	if err != nil {
		t.Fatalf("verify tampered: %v", err)
	}
	if res.Verified || res.QuantumResistant {
		t.Fatalf("expected tampered PQC commit to fail verification, got %+v", res)
	}
}

func TestWebhookServiceAttachesVerifiablePQCSignature(t *testing.T) {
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
	user := &models.User{Username: "bob", Email: "bob@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	repoSvc := NewRepoService(db, filepath.Join(tmpDir, "repos"))
	repo, err := repoSvc.Create(ctx, user.ID, "hook-repo", "", false)
	if err != nil {
		t.Fatal(err)
	}

	var gotSig, gotFP string
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-Orchard-Signature-PQC")
		gotFP = r.Header.Get("X-Orchard-Signature-PQC-Fingerprint")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	webhookSvc := NewWebhookService(db)
	webhookSvc.SetAllowPrivateOutbound(true)
	if err := webhookSvc.InitPQCKey(filepath.Join(tmpDir, "webhook_pqc.pem")); err != nil {
		t.Fatalf("InitPQCKey: %v", err)
	}
	hook := &models.Webhook{RepoID: repo.ID, URL: ts.URL, Secret: "topsecret", Active: true, Events: []string{"*"}}
	if err := webhookSvc.CreateWebhook(ctx, hook); err != nil {
		t.Fatal(err)
	}
	if _, err := webhookSvc.PingWebhook(ctx, repo.ID, hook.ID); err != nil {
		t.Fatalf("PingWebhook: %v", err)
	}

	if gotSig == "" || gotFP == "" {
		t.Fatalf("expected X-Orchard-Signature-PQC headers, got sig=%q fp=%q", gotSig, gotFP)
	}
	if gotFP != webhookSvc.PQCFingerprint() {
		t.Fatalf("fingerprint mismatch: %q vs %q", gotFP, webhookSvc.PQCFingerprint())
	}
	pub, err := pqc.ParsePublicKeyAuthorized([]byte(webhookSvc.PQCPublicKeyLine()))
	if err != nil {
		t.Fatalf("ParsePublicKeyLine: %v", err)
	}
	if err := pqc.VerifyWithPublicKey(gotBody, gotSig, pub); err != nil {
		t.Fatalf("webhook PQC signature failed verification: %v", err)
	}
}
