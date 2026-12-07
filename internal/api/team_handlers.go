package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

type orgTeamMemberResponse struct {
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
}

type orgTeamResponse struct {
	ID          int64                   `json:"id"`
	Slug        string                  `json:"slug"`
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	CreatedAt   string                  `json:"created_at"`
	Members     []orgTeamMemberResponse `json:"members"`
}

type repoTeamAccessResponse struct {
	TeamID            int64  `json:"team_id"`
	TeamSlug          string `json:"team_slug"`
	TeamName          string `json:"team_name"`
	Role              string `json:"role"`
	CanPush           bool   `json:"can_push"`
	CanMerge          bool   `json:"can_merge"`
	CanManageIssues   bool   `json:"can_manage_issues"`
	CanManageSettings bool   `json:"can_manage_settings"`
}

func (s *Server) loadOrgForTeamRequest(w http.ResponseWriter, r *http.Request, requireOwner bool) (*models.Org, *models.OrgMember, bool) {
	orgName := r.PathValue("org")
	org, err := s.db.GetOrg(r.Context(), orgName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "org not found", http.StatusNotFound)
			return nil, nil, false
		}
		jsonError(w, "failed to get org", http.StatusInternalServerError)
		return nil, nil, false
	}

	claims := auth.GetClaims(r.Context())
	member, err := s.db.GetOrgMember(r.Context(), org.ID, claims.UserID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "forbidden", http.StatusForbidden)
			return nil, nil, false
		}
		jsonError(w, "failed to verify org membership", http.StatusInternalServerError)
		return nil, nil, false
	}
	if requireOwner && !strings.EqualFold(strings.TrimSpace(member.Role), "owner") {
		jsonError(w, "only org owners can manage teams", http.StatusForbidden)
		return nil, nil, false
	}
	return org, member, true
}

func (s *Server) loadOrgTeam(w http.ResponseWriter, r *http.Request, orgID int64) (*models.OrgTeam, bool) {
	teamSlug := models.NormalizeTeamSlug(r.PathValue("team"))
	if teamSlug == "" {
		jsonError(w, "team is required", http.StatusBadRequest)
		return nil, false
	}
	team, err := s.db.GetOrgTeam(r.Context(), orgID, teamSlug)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "team not found", http.StatusNotFound)
			return nil, false
		}
		jsonError(w, "failed to get team", http.StatusInternalServerError)
		return nil, false
	}
	return team, true
}

func orgTeamResponseFromModel(team models.OrgTeam, members []models.OrgTeamMember) orgTeamResponse {
	resp := orgTeamResponse{
		ID:          team.ID,
		Slug:        team.Slug,
		Name:        team.Name,
		Description: team.Description,
		CreatedAt:   team.CreatedAt.UTC().Format(time.RFC3339),
		Members:     make([]orgTeamMemberResponse, 0, len(members)),
	}
	for _, member := range members {
		resp.Members = append(resp.Members, orgTeamMemberResponse{
			UserID:   member.UserID,
			Username: member.Username,
		})
	}
	return resp
}

func repoTeamAccessResponseFromModel(access models.RepoTeamAccess) repoTeamAccessResponse {
	return repoTeamAccessResponse{
		TeamID:            access.TeamID,
		TeamSlug:          access.TeamSlug,
		TeamName:          access.TeamName,
		Role:              access.Role,
		CanPush:           access.CanPush,
		CanMerge:          access.CanMerge,
		CanManageIssues:   access.CanManageIssues,
		CanManageSettings: access.CanManageSettings,
	}
}

func (s *Server) handleListOrgTeams(w http.ResponseWriter, r *http.Request) {
	org, _, ok := s.loadOrgForTeamRequest(w, r, false)
	if !ok {
		return
	}
	page, perPage := parsePagination(r, 50, 200)
	teams, err := s.db.ListOrgTeamsPage(r.Context(), org.ID, perPage, (page-1)*perPage)
	if err != nil {
		jsonError(w, "failed to list teams", http.StatusInternalServerError)
		return
	}
	resp := make([]orgTeamResponse, 0, len(teams))
	for _, team := range teams {
		members, err := s.db.ListOrgTeamMembers(r.Context(), team.ID)
		if err != nil {
			jsonError(w, "failed to list team members", http.StatusInternalServerError)
			return
		}
		resp = append(resp, orgTeamResponseFromModel(team, members))
	}
	jsonResponse(w, http.StatusOK, resp)
}

func (s *Server) handleCreateOrgTeam(w http.ResponseWriter, r *http.Request) {
	org, _, ok := s.loadOrgForTeamRequest(w, r, true)
	if !ok {
		return
	}
	var req struct {
		Name        string `json:"name"`
		Slug        string `json:"slug"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Description = strings.TrimSpace(req.Description)
	slug := models.NormalizeTeamSlug(req.Slug)
	if slug == "" {
		slug = models.NormalizeTeamSlug(req.Name)
	}
	if req.Name == "" || slug == "" {
		jsonError(w, "team name is required", http.StatusBadRequest)
		return
	}
	team := &models.OrgTeam{
		OrgID:       org.ID,
		Slug:        slug,
		Name:        req.Name,
		Description: req.Description,
	}
	if err := s.db.CreateOrgTeam(r.Context(), team); err != nil {
		jsonError(w, "failed to create team", http.StatusBadRequest)
		return
	}
	jsonResponse(w, http.StatusCreated, orgTeamResponseFromModel(*team, nil))
}

func (s *Server) handleDeleteOrgTeam(w http.ResponseWriter, r *http.Request) {
	org, _, ok := s.loadOrgForTeamRequest(w, r, true)
	if !ok {
		return
	}
	team, ok := s.loadOrgTeam(w, r, org.ID)
	if !ok {
		return
	}
	if err := s.db.DeleteOrgTeam(r.Context(), org.ID, team.ID); err != nil {
		jsonError(w, "failed to delete team", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAddOrgTeamMember(w http.ResponseWriter, r *http.Request) {
	org, _, ok := s.loadOrgForTeamRequest(w, r, true)
	if !ok {
		return
	}
	team, ok := s.loadOrgTeam(w, r, org.ID)
	if !ok {
		return
	}
	var req struct {
		Username string `json:"username"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request", http.StatusBadRequest)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" {
		jsonError(w, "username is required", http.StatusBadRequest)
		return
	}
	user, err := s.db.GetUserByUsername(r.Context(), req.Username)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "user not found", http.StatusNotFound)
			return
		}
		jsonError(w, "failed to get user", http.StatusInternalServerError)
		return
	}
	if _, err := s.db.GetOrgMember(r.Context(), org.ID, user.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "user must be an org member before joining a team", http.StatusBadRequest)
			return
		}
		jsonError(w, "failed to verify org membership", http.StatusInternalServerError)
		return
	}
	if err := s.db.AddOrgTeamMember(r.Context(), team.ID, user.ID); err != nil {
		jsonError(w, "failed to add team member", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRemoveOrgTeamMember(w http.ResponseWriter, r *http.Request) {
	org, _, ok := s.loadOrgForTeamRequest(w, r, true)
	if !ok {
		return
	}
	team, ok := s.loadOrgTeam(w, r, org.ID)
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
		jsonError(w, "failed to get user", http.StatusInternalServerError)
		return
	}
	if err := s.db.RemoveOrgTeamMember(r.Context(), team.ID, user.ID); err != nil {
		jsonError(w, "failed to remove team member", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListRepoTeamAccess(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	if repo.OwnerOrgID == nil {
		jsonResponse(w, http.StatusOK, []repoTeamAccessResponse{})
		return
	}
	page, perPage := parsePagination(r, 50, 200)
	accessList, err := s.db.ListRepoTeamAccessPage(r.Context(), repo.ID, perPage, (page-1)*perPage)
	if err != nil {
		jsonError(w, "failed to list team access", http.StatusInternalServerError)
		return
	}
	resp := make([]repoTeamAccessResponse, 0, len(accessList))
	for _, access := range accessList {
		resp = append(resp, repoTeamAccessResponseFromModel(access))
	}
	jsonResponse(w, http.StatusOK, resp)
}

func (s *Server) handleAddRepoTeamAccess(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	if repo.OwnerOrgID == nil {
		jsonError(w, "team access is only available for organization repositories", http.StatusBadRequest)
		return
	}
	var req struct {
		Team              string `json:"team"`
		Role              string `json:"role"`
		CanPush           *bool  `json:"can_push,omitempty"`
		CanMerge          *bool  `json:"can_merge,omitempty"`
		CanManageIssues   *bool  `json:"can_manage_issues,omitempty"`
		CanManageSettings *bool  `json:"can_manage_settings,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	teamSlug := models.NormalizeTeamSlug(req.Team)
	if teamSlug == "" {
		jsonError(w, "team is required", http.StatusBadRequest)
		return
	}
	team, err := s.db.GetOrgTeam(r.Context(), *repo.OwnerOrgID, teamSlug)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "team not found", http.StatusNotFound)
			return
		}
		jsonError(w, "failed to get team", http.StatusInternalServerError)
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
	access := &models.RepoTeamAccess{
		RepoID:            repo.ID,
		TeamID:            team.ID,
		OrgID:             team.OrgID,
		TeamSlug:          team.Slug,
		TeamName:          team.Name,
		Role:              models.InferCollaboratorRole(perms),
		CanPush:           perms.CanPush,
		CanMerge:          perms.CanMerge,
		CanManageIssues:   perms.CanManageIssues,
		CanManageSettings: perms.CanManageSettings,
	}
	if err := s.db.AddRepoTeamAccess(r.Context(), access); err != nil {
		jsonError(w, "failed to grant team access", http.StatusBadRequest)
		return
	}
	jsonResponse(w, http.StatusCreated, repoTeamAccessResponseFromModel(*access))
}

func (s *Server) handleRemoveRepoTeamAccess(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	if repo.OwnerOrgID == nil {
		jsonError(w, "team access is only available for organization repositories", http.StatusBadRequest)
		return
	}
	teamSlug := models.NormalizeTeamSlug(r.PathValue("team"))
	if teamSlug == "" {
		jsonError(w, "team is required", http.StatusBadRequest)
		return
	}
	team, err := s.db.GetOrgTeam(r.Context(), *repo.OwnerOrgID, teamSlug)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "team not found", http.StatusNotFound)
			return
		}
		jsonError(w, "failed to get team", http.StatusInternalServerError)
		return
	}
	if err := s.db.RemoveRepoTeamAccess(r.Context(), repo.ID, team.ID); err != nil {
		jsonError(w, "failed to remove team access", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
