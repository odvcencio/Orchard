package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

type createPushMirrorRequest struct {
	RemoteURL  string `json:"remote_url"`
	AuthToken  string `json:"auth_token"`
	Enabled    *bool  `json:"enabled"`
	SyncOnPush *bool  `json:"sync_on_push"`
}

type pushMirrorResponse struct {
	ID         int64      `json:"id"`
	RepoID     int64      `json:"repo_id"`
	RemoteURL  string     `json:"remote_url"`
	HasToken   bool       `json:"has_token"`
	Enabled    bool       `json:"enabled"`
	SyncOnPush bool       `json:"sync_on_push"`
	LastSyncAt *time.Time `json:"last_sync_at,omitempty"`
	LastStatus string     `json:"last_status"`
	LastError  string     `json:"last_error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

func pushMirrorToResponse(m *models.PushMirror) pushMirrorResponse {
	return pushMirrorResponse{
		ID:         m.ID,
		RepoID:     m.RepoID,
		RemoteURL:  m.RemoteURL,
		HasToken:   m.HasToken || m.AuthToken != "",
		Enabled:    m.Enabled,
		SyncOnPush: m.SyncOnPush,
		LastSyncAt: m.LastSyncAt,
		LastStatus: m.LastStatus,
		LastError:  m.LastError,
		CreatedAt:  m.CreatedAt,
		UpdatedAt:  m.UpdatedAt,
	}
}

func (s *Server) handleListPushMirrors(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	mirrors, err := s.pushMirrorSvc.ListMirrors(r.Context(), repo.ID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	resp := make([]pushMirrorResponse, 0, len(mirrors))
	for i := range mirrors {
		resp = append(resp, pushMirrorToResponse(&mirrors[i]))
	}
	jsonResponse(w, http.StatusOK, resp)
}

func (s *Server) handleCreatePushMirror(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	var req createPushMirrorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.RemoteURL) == "" {
		jsonError(w, "remote_url is required", http.StatusBadRequest)
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	syncOnPush := true
	if req.SyncOnPush != nil {
		syncOnPush = *req.SyncOnPush
	}
	mirror := &models.PushMirror{
		RepoID:     repo.ID,
		RemoteURL:  req.RemoteURL,
		AuthToken:  req.AuthToken,
		Enabled:    enabled,
		SyncOnPush: syncOnPush,
	}
	if err := s.pushMirrorSvc.CreateMirror(r.Context(), mirror); err != nil {
		slog.Warn("create push mirror failed", "repo_id", repo.ID, "error", err)
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if mirror.Enabled && mirror.SyncOnPush {
		owner := r.PathValue("owner")
		repoName := r.PathValue("repo")
		s.pushMirrorSvc.SyncRepoAsync(repo.ID, owner, repoName)
	}
	jsonResponse(w, http.StatusCreated, pushMirrorToResponse(mirror))
}

func (s *Server) handleSyncPushMirror(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	mirrorID, ok := parsePathPositiveInt64(w, r, "id", "mirror id")
	if !ok {
		return
	}
	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")
	stats, err := s.pushMirrorSvc.SyncMirror(r.Context(), owner, repoName, repo.ID, mirrorID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "push mirror not found", http.StatusNotFound)
			return
		}
		jsonError(w, err.Error(), http.StatusBadGateway)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"refs_updated":   stats.RefsUpdated,
		"objects_pushed": stats.ObjectsPushed,
		"up_to_date":     stats.UpToDate,
	})
}

func (s *Server) handleDeletePushMirror(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	mirrorID, ok := parsePathPositiveInt64(w, r, "id", "mirror id")
	if !ok {
		return
	}
	if err := s.pushMirrorSvc.DeleteMirror(r.Context(), repo.ID, mirrorID); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
