package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/odvcencio/graft/pkg/pqc"
	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

type pqcPostureResponse struct {
	Status                string   `json:"status"`
	TLSTermination        string   `json:"tls_termination"`
	TLSKEM                string   `json:"tls_kem"`
	TLSMinVersion         string   `json:"tls_min_version"`
	CommitSigAlgorithm    string   `json:"commit_signing_algorithm"`
	WebhookSigHeader      string   `json:"webhook_signature_header"`
	WebhookPQCPublicKey   string   `json:"webhook_pqc_public_key,omitempty"`
	WebhookPQCFingerprint string   `json:"webhook_pqc_fingerprint,omitempty"`
	Standards             []string `json:"standards"`
	UserPQCKeyCount       int      `json:"user_pqc_key_count,omitempty"`
}

func (s *Server) buildPQCPosture(r *http.Request) pqcPostureResponse {
	tlsTermination := "reverse-proxy"
	tlsKEM := "delegated-to-proxy"
	tlsMinVersion := "delegated-to-proxy"
	standards := []string{
		"NIST FIPS 204 (ML-DSA-65 + Ed25519 Hybrid Signatures)",
	}
	if s.tlsEnabled {
		tlsTermination = "orchard-native"
		tlsKEM = "X25519MLKEM768"
		tlsMinVersion = "TLS 1.3"
		standards = append([]string{"NIST FIPS 203 (ML-KEM-768 + X25519 Hybrid TLS 1.3)"}, standards...)
	}
	resp := pqcPostureResponse{
		Status:             "active",
		TLSTermination:     tlsTermination,
		TLSKEM:             tlsKEM,
		TLSMinVersion:      tlsMinVersion,
		CommitSigAlgorithm: pqc.HybridAlgorithm,
		WebhookSigHeader:   "X-Orchard-Signature-PQC",
		Standards:          standards,
	}
	if s.webhookSvc != nil {
		resp.WebhookPQCPublicKey = s.webhookSvc.PQCPublicKeyLine()
		resp.WebhookPQCFingerprint = s.webhookSvc.PQCFingerprint()
	}
	if r != nil && s.db != nil {
		if claims := auth.GetClaims(r.Context()); claims != nil && claims.UserID > 0 {
			if keys, err := s.db.ListSSHKeys(r.Context(), claims.UserID); err == nil {
				for _, k := range keys {
					if strings.HasPrefix(k.Fingerprint, "PQC-SHA256:") || k.KeyType == pqc.HybridAlgorithm {
						resp.UserPQCKeyCount++
					}
				}
			}
		}
	}
	return resp
}

// GET /api/v1/security/pqc
func (s *Server) handleGetPQCPosture(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, s.buildPQCPosture(r))
}

// POST /api/v1/user/pqc-keys/generate
// Generates a NIST FIPS 204 Hybrid Ed25519 + ML-DSA-65 signing keypair,
// registers the public key on the signed-in user's account, and returns the
// private key PEM once so the user can save it to ~/.graft/id_pqc.
func (s *Server) handleGenerateUserPQCKey(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	var req struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	keyName := strings.TrimSpace(req.Name)
	if keyName == "" {
		keyName = claims.Username + "-pqc-mldsa65"
	}

	priv, pub, err := pqc.GenerateHybridKeypair()
	if err != nil {
		jsonError(w, "failed to generate PQC keypair", http.StatusInternalServerError)
		return
	}
	pemBytes := priv.MarshalPEM()
	pubLine := strings.TrimSpace(string(pub.MarshalAuthorized()))
	keyRec := &models.SSHKey{
		UserID:      claims.UserID,
		Name:        keyName,
		Fingerprint: pub.Fingerprint(),
		PublicKey:   pubLine,
		KeyType:     pqc.HybridAlgorithm,
	}
	if err := s.db.CreateSSHKey(r.Context(), keyRec); err != nil {
		jsonError(w, "failed to register PQC key", http.StatusConflict)
		return
	}

	jsonResponse(w, http.StatusCreated, map[string]any{
		"key":             keyRec,
		"algorithm":       pqc.HybridAlgorithm,
		"fingerprint":     pub.Fingerprint(),
		"public_key":      pubLine,
		"private_key_pem": string(pemBytes),
		"install_hint":    "Save private_key_pem to ~/.graft/id_pqc (chmod 600) and run: graft commit -S -m \"...\"",
	})
}
