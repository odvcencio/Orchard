package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/odvcencio/orchard/internal/models"
)

type addCollaboratorRequest struct {
	Username          string `json:"username"`
	Role              string `json:"role"` // "read", "write", "admin", "custom"
	CanPush           *bool  `json:"can_push,omitempty"`
	CanMerge          *bool  `json:"can_merge,omitempty"`
	CanManageIssues   *bool  `json:"can_manage_issues,omitempty"`
	CanManageSettings *bool  `json:"can_manage_settings,omitempty"`
}

type collaboratorResponse struct {
	UserID            int64  `json:"user_id"`
	Username          string `json:"username"`
	Role              string `json:"role"`
	CanPush           bool   `json:"can_push"`
	CanMerge          bool   `json:"can_merge"`
	CanManageIssues   bool   `json:"can_manage_issues"`
	CanManageSettings bool   `json:"can_manage_settings"`
}

func (s *Server) handleAddCollaborator(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}

	var req addCollaboratorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" {
		jsonError(w, "username is required", http.StatusBadRequest)
		return
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role == "" {
		role = models.CollaboratorRoleRead
	}
	switch role {
	case models.CollaboratorRoleRead, models.CollaboratorRoleWrite, models.CollaboratorRoleAdmin, models.CollaboratorRoleCustom:
	default:
		jsonError(w, "role must be one of read, write, admin, custom", http.StatusBadRequest)
		return
	}

	user, err := s.db.GetUserByUsername(r.Context(), req.Username)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "user not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	perms := models.CollaboratorPermissionsForRole(role)
	if req.CanPush != nil {
		perms.CanPush = *req.CanPush
	}
	if req.CanMerge != nil {
		perms.CanMerge = *req.CanMerge
	}
	if req.CanManageIssues != nil {
		perms.CanManageIssues = *req.CanManageIssues
	}
	if req.CanManageSettings != nil {
		perms.CanManageSettings = *req.CanManageSettings
	}
	c := &models.Collaborator{
		RepoID:            repo.ID,
		UserID:            user.ID,
		Role:              models.InferCollaboratorRole(perms),
		CanPush:           perms.CanPush,
		CanMerge:          perms.CanMerge,
		CanManageIssues:   perms.CanManageIssues,
		CanManageSettings: perms.CanManageSettings,
	}
	if err := s.db.AddCollaborator(r.Context(), c); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusCreated, collaboratorResponse{
		UserID:            user.ID,
		Username:          user.Username,
		Role:              c.Role,
		CanPush:           c.CanPush,
		CanMerge:          c.CanMerge,
		CanManageIssues:   c.CanManageIssues,
		CanManageSettings: c.CanManageSettings,
	})
}

func (s *Server) handleListCollaborators(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	page, perPage := parsePagination(r, 50, 200)
	limit := perPage
	offset := (page - 1) * perPage
	collabs, err := s.db.ListCollaboratorsPage(r.Context(), repo.ID, limit, offset)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	userIDs := make([]int64, len(collabs))
	for i, c := range collabs {
		userIDs[i] = c.UserID
	}
	users, err := s.db.GetUsersByIDs(r.Context(), userIDs)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	resp := make([]collaboratorResponse, 0, len(collabs))
	for _, c := range collabs {
		u, ok := users[c.UserID]
		if !ok {
			continue
		}
		resp = append(resp, collaboratorResponse{
			UserID:            c.UserID,
			Username:          u.Username,
			Role:              c.Role,
			CanPush:           c.CanPush,
			CanMerge:          c.CanMerge,
			CanManageIssues:   c.CanManageIssues,
			CanManageSettings: c.CanManageSettings,
		})
	}
	jsonResponse(w, http.StatusOK, resp)
}

func (s *Server) handleRemoveCollaborator(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	username := strings.TrimSpace(r.PathValue("username"))
	if username == "" {
		jsonError(w, "username is required", http.StatusBadRequest)
		return
	}

	user, err := s.db.GetUserByUsername(r.Context(), username)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "user not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	if err := s.db.RemoveCollaborator(r.Context(), repo.ID, user.ID); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
