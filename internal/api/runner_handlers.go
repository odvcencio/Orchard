package api

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

const (
	runnerTokenAuthScheme       = "runner "
	maxRunnerTokenLifetime      = 24 * 365 // hours
	maxWorkflowRunLogUploadSize = 64 << 20
)

type createRunnerTokenRequest struct {
	Name           string `json:"name"`
	ExpiresInHours int    `json:"expires_in_hours"`
}

type createRunnerTokenResponse struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Token       string     `json:"token"`
	TokenPrefix string     `json:"token_prefix"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (s *Server) handleCreateRepoRunnerToken(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}

	var req createRunnerTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		jsonError(w, "name is required", http.StatusBadRequest)
		return
	}
	if req.ExpiresInHours < 0 || req.ExpiresInHours > maxRunnerTokenLifetime {
		jsonError(w, "expires_in_hours must be between 0 and 8760", http.StatusBadRequest)
		return
	}

	plainToken, tokenHash, prefix, err := generateRunnerToken()
	if err != nil {
		jsonError(w, "failed to generate token", http.StatusInternalServerError)
		return
	}

	token := &models.RepoRunnerToken{
		RepoID:          repo.ID,
		Name:            req.Name,
		TokenHash:       tokenHash,
		TokenPrefix:     prefix,
		CreatedByUserID: claims.UserID,
	}
	if req.ExpiresInHours > 0 {
		expiresAt := time.Now().UTC().Add(time.Duration(req.ExpiresInHours) * time.Hour)
		token.ExpiresAt = &expiresAt
	}

	if err := s.db.CreateRepoRunnerToken(r.Context(), token); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	resp := createRunnerTokenResponse{
		ID:          token.ID,
		Name:        token.Name,
		Token:       plainToken,
		TokenPrefix: token.TokenPrefix,
		ExpiresAt:   token.ExpiresAt,
		CreatedAt:   token.CreatedAt,
	}
	jsonResponse(w, http.StatusCreated, resp)
}

func (s *Server) handleListRepoRunnerTokens(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	tokens, err := s.db.ListRepoRunnerTokens(r.Context(), repo.ID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, tokens)
}

func (s *Server) handleDeleteRepoRunnerToken(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	tokenID, ok := parsePathPositiveInt64(w, r, "id", "runner token id")
	if !ok {
		return
	}
	if err := s.db.DeleteRepoRunnerToken(r.Context(), repo.ID, tokenID); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUpdateWorkflowRunLogByRunnerToken(w http.ResponseWriter, r *http.Request) {
	repo, _, ok := s.authorizeRunnerTokenRepoRequest(w, r)
	if !ok {
		return
	}

	runID, ok := parsePathPositiveInt64(w, r, "run_id", "workflow run id")
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxWorkflowRunLogUploadSize)
	logBytes, err := io.ReadAll(r.Body)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			jsonError(w, "workflow run log exceeds upload limit", http.StatusRequestEntityTooLarge)
			return
		}
		jsonError(w, "invalid workflow run log", http.StatusBadRequest)
		return
	}

	if err := s.prSvc.UpdateWorkflowRunLog(r.Context(), repo.ID, runID, string(logBytes)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "workflow run not found", http.StatusNotFound)
			return
		}
		slog.Error("update workflow run log", "repo_id", repo.ID, "run_id", runID, "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUploadWorkflowRunArtifactByRunnerToken(w http.ResponseWriter, r *http.Request) {
	repo, token, ok := s.authorizeRunnerTokenRepoRequest(w, r)
	if !ok {
		return
	}

	runID, ok := parsePathPositiveInt64(w, r, "run_id", "workflow run id")
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxReleaseAssetUploadSize)
	if err := r.ParseMultipartForm(maxReleaseAssetFormMemory); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			jsonError(w, "workflow artifact exceeds upload limit", http.StatusRequestEntityTooLarge)
			return
		}
		jsonError(w, "invalid multipart form", http.StatusBadRequest)
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		jsonError(w, "file is required", http.StatusBadRequest)
		return
	}
	defer file.Close()

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = header.Filename
	}

	artifact, err := s.prSvc.UploadWorkflowRunArtifact(
		r.Context(),
		repo,
		runID,
		name,
		header.Header.Get("Content-Type"),
		file,
		token.CreatedByUserID,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "workflow run not found", http.StatusNotFound)
			return
		}
		slog.Error("upload workflow run artifact", "repo_id", repo.ID, "run_id", runID, "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	jsonResponse(w, http.StatusCreated, artifact)
}

func (s *Server) handleUpsertPRCheckRunByRunnerToken(w http.ResponseWriter, r *http.Request) {
	repo, _, ok := s.authorizeRunnerTokenRepoRequest(w, r)
	if !ok {
		return
	}

	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}
	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "pull request not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	run, statusCode, msg := decodePRCheckRunUpsertRequest(r, pr.ID)
	if statusCode != 0 {
		jsonError(w, msg, statusCode)
		return
	}
	if strings.TrimSpace(run.HeadCommit) == "" {
		if store, openErr := s.repoSvc.OpenStore(r.Context(), repo.OwnerName, repo.Name); openErr == nil {
			if h, refErr := store.Refs.Get("heads/" + pr.SourceBranch); refErr == nil && strings.TrimSpace(string(h)) != "" {
				run.HeadCommit = string(h)
			}
		}
		if strings.TrimSpace(run.HeadCommit) == "" {
			run.HeadCommit = strings.TrimSpace(pr.SourceCommit)
		}
	}
	if err := s.prSvc.UpsertPRCheckRun(r.Context(), run); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, run)
}

func (s *Server) authorizeRunnerTokenRepoRequest(w http.ResponseWriter, r *http.Request) (*models.Repository, *models.RepoRunnerToken, bool) {
	owner := strings.TrimSpace(r.PathValue("owner"))
	repoName := strings.TrimSpace(r.PathValue("repo"))
	if owner == "" || repoName == "" {
		jsonError(w, "repository is required", http.StatusBadRequest)
		return nil, nil, false
	}
	repo, err := s.repoSvc.Get(r.Context(), owner, repoName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "repository not found", http.StatusNotFound)
			return nil, nil, false
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return nil, nil, false
	}
	if repo.IsArchived {
		jsonError(w, "repository is archived", http.StatusConflict)
		return nil, nil, false
	}

	tokenValue := extractRunnerTokenValue(r)
	if tokenValue == "" {
		jsonError(w, "runner token required", http.StatusUnauthorized)
		return nil, nil, false
	}
	token, err := s.db.GetRepoRunnerTokenByHash(r.Context(), hashRunnerToken(tokenValue))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "invalid runner token", http.StatusUnauthorized)
			return nil, nil, false
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return nil, nil, false
	}
	if token.RepoID != repo.ID || token.RevokedAt != nil || (token.ExpiresAt != nil && time.Now().UTC().After(*token.ExpiresAt)) {
		jsonError(w, "invalid runner token", http.StatusUnauthorized)
		return nil, nil, false
	}
	if err := s.db.TouchRepoRunnerTokenUsed(r.Context(), token.ID, time.Now().UTC()); err != nil {
		slog.Warn("runner: failed to touch token last-used timestamp", "error", err, "token_id", token.ID)
	}
	return repo, token, true
}

func decodePRCheckRunUpsertRequest(r *http.Request, prID int64) (*models.PRCheckRun, int, string) {
	var req upsertPRCheckRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return nil, http.StatusBadRequest, "invalid request body"
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return nil, http.StatusBadRequest, "name is required"
	}

	status := strings.TrimSpace(strings.ToLower(req.Status))
	switch status {
	case "":
		if strings.TrimSpace(req.Conclusion) != "" {
			status = "completed"
		} else {
			status = "queued"
		}
	case "queued", "in_progress", "completed":
	default:
		return nil, http.StatusBadRequest, "status must be one of queued, in_progress, completed"
	}

	conclusion := strings.TrimSpace(strings.ToLower(req.Conclusion))
	if conclusion != "" {
		switch conclusion {
		case "success", "failure", "neutral", "cancelled", "skipped", "timed_out", "action_required":
		default:
			return nil, http.StatusBadRequest, "conclusion must be one of success, failure, neutral, cancelled, skipped, timed_out, action_required"
		}
	}

	run := &models.PRCheckRun{
		PRID:       prID,
		Name:       req.Name,
		Status:     status,
		Conclusion: conclusion,
		DetailsURL: req.DetailsURL,
		ExternalID: req.ExternalID,
		HeadCommit: req.HeadCommit,
	}
	return run, 0, ""
}

func extractRunnerTokenValue(r *http.Request) string {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if authHeader != "" {
		lower := strings.ToLower(authHeader)
		if strings.HasPrefix(lower, runnerTokenAuthScheme) {
			if value := strings.TrimSpace(authHeader[len(runnerTokenAuthScheme):]); value != "" {
				return value
			}
		}
	}
	return strings.TrimSpace(r.Header.Get("X-Orchard-Runner-Token"))
}

func generateRunnerToken() (plain, tokenHash, prefix string, err error) {
	raw := make([]byte, 24)
	if _, err = rand.Read(raw); err != nil {
		return "", "", "", err
	}
	tokenValue := "grt_" + base64.RawURLEncoding.EncodeToString(raw)
	return tokenValue, hashRunnerToken(tokenValue), tokenValue[:min(len(tokenValue), 12)], nil
}

func hashRunnerToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
