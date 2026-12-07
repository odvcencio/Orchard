package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/odvcencio/graft/pkg/pqc"
	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
	"golang.org/x/crypto/ssh"
)

type createSSHKeyRequest struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

type passkeyDescriptor struct {
	ID           int64   `json:"id"`
	CredentialID string  `json:"credential_id"`
	CreatedAt    string  `json:"created_at"`
	LastUsedAt   *string `json:"last_used_at,omitempty"`
}

func (s *Server) handleListSSHKeys(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	keys, err := s.db.ListSSHKeys(r.Context(), claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if keys == nil {
		keys = []models.SSHKey{}
	}
	jsonResponse(w, http.StatusOK, keys)
}

func (s *Server) handleCreateSSHKey(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	var req createSSHKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	key, err := buildSSHKeyModel(claims.UserID, req.Name, req.PublicKey)
	if err != nil {
		jsonError(w, "invalid SSH key", http.StatusBadRequest)
		return
	}
	if err := s.db.CreateSSHKey(r.Context(), key); err != nil {
		jsonError(w, "key already exists", http.StatusConflict)
		return
	}
	jsonResponse(w, http.StatusCreated, key)
}

func (s *Server) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	id, ok := parsePathPositiveInt64(w, r, "id", "key ID")
	if !ok {
		return
	}
	if err := s.db.DeleteSSHKey(r.Context(), id, claims.UserID); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	user, err := s.db.GetUserByID(r.Context(), claims.UserID)
	if err != nil {
		jsonError(w, "user not found", http.StatusNotFound)
		return
	}

	var req struct {
		Username *string `json:"username"`
		Email    *string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if req.Username != nil {
		trimmed := strings.TrimSpace(*req.Username)
		if trimmed == "" {
			jsonError(w, "username cannot be empty", http.StatusBadRequest)
			return
		}
		user.Username = trimmed
	}
	if req.Email != nil {
		trimmed := strings.TrimSpace(*req.Email)
		if trimmed == "" {
			jsonError(w, "email cannot be empty", http.StatusBadRequest)
			return
		}
		user.Email = trimmed
	}

	if err := s.db.UpdateUserProfile(r.Context(), user.ID, user.Username, user.Email); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "unique") {
			jsonError(w, "username or email already taken", http.StatusConflict)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	jsonResponse(w, http.StatusOK, user)
}

func (s *Server) handleDeletePasskey(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	id, ok := parsePathPositiveInt64(w, r, "id", "passkey ID")
	if !ok {
		return
	}
	if err := s.db.DeleteWebAuthnCredential(r.Context(), id, claims.UserID); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListPasskeys(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	credentials, err := s.db.ListWebAuthnCredentials(r.Context(), claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	resp := make([]passkeyDescriptor, 0, len(credentials))
	for _, cred := range credentials {
		item := passkeyDescriptor{
			ID:           cred.ID,
			CredentialID: cred.CredentialID,
			CreatedAt:    cred.CreatedAt.UTC().Format(time.RFC3339),
		}
		if cred.LastUsedAt != nil {
			lastUsed := cred.LastUsedAt.UTC().Format(time.RFC3339)
			item.LastUsedAt = &lastUsed
		}
		resp = append(resp, item)
	}
	jsonResponse(w, http.StatusOK, resp)
}

func (s *Server) handleListUserPublicRepos(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	if username == "" {
		jsonError(w, "username is required", http.StatusBadRequest)
		return
	}
	// Check if the user exists before listing repos
	if _, err := s.db.GetUserByUsername(r.Context(), username); err != nil {
		jsonError(w, "user not found", http.StatusNotFound)
		return
	}
	repos, err := s.db.ListPublicRepositoriesByOwner(r.Context(), username)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if repos == nil {
		repos = []models.Repository{}
	}
	jsonResponse(w, http.StatusOK, repos)
}

func buildSSHKeyModel(userID int64, name, publicKey string) (*models.SSHKey, error) {
	keyName := strings.TrimSpace(name)
	keyMaterial := strings.TrimSpace(publicKey)
	if keyName == "" || keyMaterial == "" {
		return nil, fmt.Errorf("name and public_key are required")
	}

	// Accept NIST FIPS 204 Hybrid Ed25519 + ML-DSA-65 Graft PQC public keys.
	if pqc.IsAuthorizedPQCKey([]byte(keyMaterial)) {
		pub, err := pqc.ParsePublicKeyAuthorized([]byte(keyMaterial))
		if err != nil {
			return nil, fmt.Errorf("invalid PQC public key: %w", err)
		}
		return &models.SSHKey{
			UserID:      userID,
			Name:        keyName,
			Fingerprint: pub.Fingerprint(),
			PublicKey:   strings.TrimSpace(string(pub.MarshalAuthorized())),
			KeyType:     pqc.HybridAlgorithm,
		}, nil
	}

	pubKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(keyMaterial))
	if err != nil {
		return nil, fmt.Errorf("invalid SSH or PQC public key")
	}

	hash := sha256.Sum256(pubKey.Marshal())
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:])
	return &models.SSHKey{
		UserID:      userID,
		Name:        keyName,
		Fingerprint: fp,
		PublicKey:   keyMaterial,
		KeyType:     pubKey.Type(),
	}, nil
}

func createSSHKeyForUser(ctx context.Context, dbCtx interface {
	CreateSSHKey(ctx context.Context, key *models.SSHKey) error
}, userID int64, req createSSHKeyRequest) (*models.SSHKey, error) {
	key, err := buildSSHKeyModel(userID, req.Name, req.PublicKey)
	if err != nil {
		return nil, err
	}
	if err := dbCtx.CreateSSHKey(ctx, key); err != nil {
		return nil, err
	}
	return key, nil
}
