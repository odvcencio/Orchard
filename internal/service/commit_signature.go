package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"strings"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/graft/pkg/pqc"
	"github.com/odvcencio/orchard/internal/database"
	"golang.org/x/crypto/ssh"
)

// CommitSignatureVerification captures cryptographic verification details for a
// commit signature, supporting both NIST FIPS 204 Hybrid Ed25519+ML-DSA-65
// (pqcsig-v1) and classical OpenSSH (sshsig-v1) signatures.
type CommitSignatureVerification struct {
	Verified         bool
	Signer           string
	Algorithm        string
	QuantumResistant bool
}

func verifyCommitSignature(ctx context.Context, db database.UserStore, commit *object.CommitObj) (bool, string, error) {
	res, err := verifyCommitSignatureDetail(ctx, db, commit)
	return res.Verified, res.Signer, err
}

func verifyCommitSignatureDetail(ctx context.Context, db database.UserStore, commit *object.CommitObj) (CommitSignatureVerification, error) {
	if commit == nil || strings.TrimSpace(commit.Signature) == "" {
		return CommitSignatureVerification{}, nil
	}
	rawSig := strings.TrimSpace(commit.Signature)
	payload := commitSigningPayloadForVerification(commit)

	if pqc.IsPQCSignature(rawSig) {
		pub, err := pqc.Verify(payload, rawSig)
		if err != nil {
			return CommitSignatureVerification{}, nil
		}
		fp := pub.Fingerprint()
		key, err := db.GetSSHKeyByFingerprint(ctx, fp)
		if err != nil {
			if err == sql.ErrNoRows {
				return CommitSignatureVerification{}, nil
			}
			return CommitSignatureVerification{}, err
		}
		storedPub, err := pqc.ParsePublicKeyAuthorized([]byte(key.PublicKey))
		if err != nil || !storedPub.Equal(pub) {
			return CommitSignatureVerification{}, nil
		}
		user, err := db.GetUserByID(ctx, key.UserID)
		if err != nil {
			return CommitSignatureVerification{
				Verified:         true,
				Algorithm:        pqc.HybridAlgorithm,
				QuantumResistant: true,
			}, err
		}
		return CommitSignatureVerification{
			Verified:         true,
			Signer:           user.Username,
			Algorithm:        pqc.HybridAlgorithm,
			QuantumResistant: true,
		}, nil
	}

	sigFormat, pubBytes, sigBlob, ok := parseSSHCommitSignature(rawSig)
	if !ok {
		return CommitSignatureVerification{}, nil
	}

	pubKey, err := ssh.ParsePublicKey(pubBytes)
	if err != nil {
		return CommitSignatureVerification{}, nil
	}
	if err := pubKey.Verify(payload, &ssh.Signature{Format: sigFormat, Blob: sigBlob}); err != nil {
		return CommitSignatureVerification{}, nil
	}

	hash := sha256.Sum256(pubKey.Marshal())
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:])
	key, err := db.GetSSHKeyByFingerprint(ctx, fp)
	if err != nil {
		if err == sql.ErrNoRows {
			return CommitSignatureVerification{}, nil
		}
		return CommitSignatureVerification{}, err
	}
	storedPubKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key.PublicKey))
	if err != nil {
		return CommitSignatureVerification{}, nil
	}
	if !bytes.Equal(storedPubKey.Marshal(), pubKey.Marshal()) {
		return CommitSignatureVerification{}, nil
	}

	user, err := db.GetUserByID(ctx, key.UserID)
	if err != nil {
		return CommitSignatureVerification{Verified: true, Algorithm: sigFormat}, err
	}
	return CommitSignatureVerification{
		Verified:  true,
		Signer:    user.Username,
		Algorithm: sigFormat,
	}, nil
}

func parseSSHCommitSignature(raw string) (sigFormat string, pubBytes []byte, sigBlob []byte, ok bool) {
	const prefix = "sshsig-v1:"
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, prefix) {
		return "", nil, nil, false
	}

	rest := strings.TrimPrefix(raw, prefix)
	parts := strings.Split(rest, ":")
	if len(parts) != 3 {
		return "", nil, nil, false
	}

	format := strings.TrimSpace(parts[0])
	pubB64 := strings.TrimSpace(parts[1])
	sigB64 := strings.TrimSpace(parts[2])
	if format == "" || pubB64 == "" || sigB64 == "" {
		return "", nil, nil, false
	}

	pub, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil {
		return "", nil, nil, false
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return "", nil, nil, false
	}
	return format, pub, sig, true
}

func commitSigningPayloadForVerification(commit *object.CommitObj) []byte {
	if commit == nil {
		return nil
	}
	copyCommit := *commit
	copyCommit.Signature = ""
	return object.MarshalCommit(&copyCommit)
}
