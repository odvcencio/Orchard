package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

type createRepoRequest struct {
	Name                 string `json:"name"`
	Description          string `json:"description"`
	Private              bool   `json:"private"`
	InitializeWithReadme bool   `json:"initialize_with_readme"`
	InitReadme           bool   `json:"init_readme"`
}

type forkRepoRequest struct {
	Name string `json:"name"`
}

type transferRepoRequest struct {
	Owner string  `json:"owner"`
	Name  *string `json:"name,omitempty"`
}

type updateRepoRequest struct {
	Name                            *string  `json:"name"`
	Description                     *string  `json:"description"`
	DefaultBranch                   *string  `json:"default_branch"`
	Private                         *bool    `json:"private"`
	AllowedMergeMethods             []string `json:"allowed_merge_methods"`
	DefaultDeleteSourceBranch       *bool    `json:"default_delete_source_branch"`
	DeleteSourceBranchOnMergeLegacy *bool    `json:"delete_source_branch_on_merge"`
}

type repoCreationPolicyResponse struct {
	CanCreatePublic     bool     `json:"can_create_public"`
	CanCreatePrivate    bool     `json:"can_create_private"`
	PublicRepoCount     int      `json:"public_repo_count"`
	PrivateRepoCount    int      `json:"private_repo_count"`
	MaxPublicRepos      int      `json:"max_public_repos"`
	MaxPrivateRepos     int      `json:"max_private_repos"`
	RestrictToPublic    bool     `json:"restrict_to_public"`
	RequirePrivatePlan  bool     `json:"require_private_plan"`
	PrivatePlanEligible bool     `json:"private_plan_eligible"`
	PublicReason        string   `json:"public_reason,omitempty"`
	PrivateReason       string   `json:"private_reason,omitempty"`
	Reasons             []string `json:"reasons,omitempty"`
}

type repoCreationPolicy struct {
	CanCreatePublic     bool
	CanCreatePrivate    bool
	PublicRepoCount     int
	PrivateRepoCount    int
	MaxPublicRepos      int
	MaxPrivateRepos     int
	RestrictToPublic    bool
	RequirePrivatePlan  bool
	PrivatePlanEligible bool
	PublicReason        string
	PrivateReason       string
}

type repoTransferTarget struct {
	OwnerName       string
	OwnerUserID     *int64
	OwnerOrgID      *int64
	TargetExists    bool
	TargetIsUser    bool
	TargetIsOrg     bool
	ActorIsOrgOwner bool
}

var errRepoTransferTargetNotFound = errors.New("repo transfer target not found")

func (s *Server) handleCreateRepo(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if !s.ensureAccountOnboarding(w, r, claims.UserID) {
		return
	}
	var req createRepoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		jsonError(w, "name is required", http.StatusBadRequest)
		return
	}
	if status, message := s.validateRepoVisibilityPolicy(r.Context(), claims.UserID, req.Private); status != 0 {
		jsonError(w, message, status)
		return
	}

	initializeReadme := req.InitializeWithReadme || req.InitReadme
	repo, err := s.repoSvc.Create(r.Context(), claims.UserID, req.Name, req.Description, req.Private, initializeReadme)
	if err != nil {
		slog.Error("create repository", "error", err, "user_id", claims.UserID)
		jsonError(w, "failed to create repository", http.StatusBadRequest)
		return
	}
	repo.OwnerName = claims.Username
	jsonResponse(w, http.StatusCreated, repo)
}

func (s *Server) handleGetRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	if repo.ParentRepoID != nil && *repo.ParentRepoID > 0 && (repo.ParentOwner == "" || repo.ParentName == "") {
		if parent, err := s.repoSvc.GetByID(r.Context(), *repo.ParentRepoID); err == nil {
			repo.ParentOwner = parent.OwnerName
			repo.ParentName = parent.Name
		}
	}
	jsonResponse(w, http.StatusOK, repo)
}

func (s *Server) handleListUserRepos(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	page, perPage := parsePagination(r, 30, 200)
	repos, err := s.repoSvc.ListPage(r.Context(), claims.UserID, page, perPage)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if repos == nil {
		repos = []models.Repository{}
	}
	jsonResponse(w, http.StatusOK, repos)
}

func (s *Server) handleDeleteRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoOwnershipControlRequest(w, r)
	if !ok {
		return
	}

	if err := s.repoSvc.Delete(r.Context(), repo.ID); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUpdateRepo(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}

	var req updateRepoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			jsonError(w, "name cannot be empty", http.StatusBadRequest)
			return
		}
		repo.Name = trimmed
	}
	if req.Description != nil {
		repo.Description = strings.TrimSpace(*req.Description)
	}
	if req.DefaultBranch != nil {
		trimmed := strings.TrimSpace(*req.DefaultBranch)
		if trimmed == "" {
			jsonError(w, "default_branch cannot be empty", http.StatusBadRequest)
			return
		}
		repo.DefaultBranch = trimmed
	}
	if req.Private != nil {
		if *req.Private != repo.IsPrivate {
			allowed, err := s.userHasRepoOwnershipControl(r.Context(), repo, claims.UserID)
			if err != nil {
				jsonError(w, "internal error", http.StatusInternalServerError)
				return
			}
			if !allowed {
				jsonError(w, "only repository owners can change visibility", http.StatusForbidden)
				return
			}
			if *req.Private && !repo.IsPrivate {
				if status, message := s.validateRepoVisibilityPolicy(r.Context(), claims.UserID, true); status != 0 {
					jsonError(w, message, status)
					return
				}
			}
		}
		repo.IsPrivate = *req.Private
	}
	if req.AllowedMergeMethods != nil {
		repo.AllowedMergeMethods = req.AllowedMergeMethods
	}
	if req.DefaultDeleteSourceBranch != nil && req.DeleteSourceBranchOnMergeLegacy != nil && *req.DefaultDeleteSourceBranch != *req.DeleteSourceBranchOnMergeLegacy {
		jsonError(w, "default_delete_source_branch conflicts with delete_source_branch_on_merge", http.StatusBadRequest)
		return
	}
	deleteSourceBranch := req.DefaultDeleteSourceBranch
	if deleteSourceBranch == nil {
		deleteSourceBranch = req.DeleteSourceBranchOnMergeLegacy
	}
	if deleteSourceBranch != nil {
		repo.DeleteSourceBranchOnMerge = deleteSourceBranch
	}

	if err := s.repoSvc.Update(r.Context(), repo); err != nil {
		if errors.Is(err, service.ErrRepositoryNameConflict) {
			jsonError(w, err.Error(), http.StatusConflict)
			return
		}
		if strings.Contains(err.Error(), "repository name is required") || strings.Contains(err.Error(), "invalid repository name") || strings.Contains(err.Error(), "allowed_merge_methods must include at least one method") || strings.Contains(err.Error(), "unsupported merge method") || strings.Contains(err.Error(), "delete_source_branch_on_merge is required") {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	jsonResponse(w, http.StatusOK, repo)
}

func (s *Server) handleTransferRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoOwnershipControlRequest(w, r)
	if !ok {
		return
	}

	var req transferRepoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	req.Owner = strings.TrimSpace(req.Owner)
	if req.Owner == "" {
		jsonError(w, "owner is required", http.StatusBadRequest)
		return
	}

	transferName := ""
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			jsonError(w, "name cannot be empty", http.StatusBadRequest)
			return
		}
		req.Name = &trimmed
		transferName = trimmed
	}

	claims := auth.GetClaims(r.Context())
	actor, err := s.db.GetUserByID(r.Context(), claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	target, err := s.resolveRepoTransferTarget(r.Context(), claims.UserID, req.Owner)
	if err != nil {
		if errors.Is(err, errRepoTransferTargetNotFound) {
			jsonError(w, "transfer target not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	allowed, err := s.repoTransferAllowed(repoTransferPolicyFacts{
		HasSourceOwnershipControl: true,
		IsInstanceAdmin:           actor.IsAdmin,
		TargetExists:              target.TargetExists,
		TargetIsUser:              target.TargetIsUser,
		TargetIsOrg:               target.TargetIsOrg,
		TargetActorIsOrgOwner:     target.ActorIsOrgOwner,
	})
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !allowed {
		jsonError(w, "transfer target is not allowed", http.StatusForbidden)
		return
	}

	updated, err := s.repoSvc.Transfer(r.Context(), repo.ID, target.OwnerName, target.OwnerUserID, target.OwnerOrgID, transferName)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrRepositoryNameConflict):
			jsonError(w, err.Error(), http.StatusConflict)
		case strings.Contains(err.Error(), "repository owner is required") || strings.Contains(err.Error(), "invalid repository name"):
			jsonError(w, err.Error(), http.StatusBadRequest)
		default:
			jsonError(w, "internal error", http.StatusInternalServerError)
		}
		return
	}

	jsonResponse(w, http.StatusOK, updated)
}

func (s *Server) handleArchiveRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoOwnershipControlRequest(w, r)
	if !ok {
		return
	}
	if repo.IsArchived {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	repo.IsArchived = true
	if err := s.repoSvc.Update(r.Context(), repo); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUnarchiveRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoOwnershipControlRequest(w, r)
	if !ok {
		return
	}
	if !repo.IsArchived {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	repo.IsArchived = false
	if err := s.repoSvc.Update(r.Context(), repo); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) resolveRepoTransferTarget(ctx context.Context, actorUserID int64, ownerName string) (repoTransferTarget, error) {
	target := repoTransferTarget{}
	user, err := s.db.GetUserByUsername(ctx, ownerName)
	switch {
	case err == nil:
		target.OwnerName = user.Username
		target.OwnerUserID = &user.ID
		target.TargetExists = true
		target.TargetIsUser = true
		return target, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return repoTransferTarget{}, err
	}

	org, err := s.db.GetOrg(ctx, ownerName)
	switch {
	case err == nil:
		target.OwnerName = org.Name
		target.OwnerOrgID = &org.ID
		target.TargetExists = true
		target.TargetIsOrg = true
		member, memberErr := s.db.GetOrgMember(ctx, org.ID, actorUserID)
		if memberErr == nil {
			target.ActorIsOrgOwner = strings.EqualFold(strings.TrimSpace(member.Role), "owner")
		} else if !errors.Is(memberErr, sql.ErrNoRows) {
			return repoTransferTarget{}, memberErr
		}
		return target, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return repoTransferTarget{}, err
	default:
		return repoTransferTarget{}, errRepoTransferTargetNotFound
	}
}

func (s *Server) handleForkRepo(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if !s.ensureAccountOnboarding(w, r, claims.UserID) {
		return
	}
	sourceRepo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	req := forkRepoRequest{}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
	}
	if status, message := s.validateRepoVisibilityPolicy(r.Context(), claims.UserID, sourceRepo.IsPrivate); status != 0 {
		jsonError(w, message, status)
		return
	}

	fork, err := s.repoSvc.Fork(r.Context(), sourceRepo.ID, claims.UserID, req.Name)
	if err != nil {
		slog.Error("fork repository", "error", err, "repo_id", sourceRepo.ID, "user_id", claims.UserID)
		jsonError(w, "failed to fork repository", http.StatusBadRequest)
		return
	}
	fork.OwnerName = claims.Username
	fork.ParentOwner = sourceRepo.OwnerName
	fork.ParentName = sourceRepo.Name
	jsonResponse(w, http.StatusCreated, fork)
}

func (s *Server) handleListRepoForks(w http.ResponseWriter, r *http.Request) {
	sourceRepo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	page, perPage := parsePagination(r, 30, 200)
	allForks, err := s.repoSvc.ListForks(r.Context(), sourceRepo.ID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	claims := auth.GetClaims(r.Context())
	visible := make([]models.Repository, 0, len(allForks))
	for i := range allForks {
		fork := allForks[i]
		if !fork.IsPrivate {
			visible = append(visible, fork)
			continue
		}
		if claims == nil || claims.UserID <= 0 || !claims.CanAccessRepo(fork.ID) {
			continue
		}
		allowed, permErr := s.userHasRepoPermission(r.Context(), &fork, claims.UserID, repoActionRead)
		if permErr == nil && allowed {
			visible = append(visible, fork)
		}
	}
	start := (page - 1) * perPage
	if start >= len(visible) {
		jsonResponse(w, http.StatusOK, []models.Repository{})
		return
	}
	end := start + perPage
	if end > len(visible) {
		end = len(visible)
	}
	jsonResponse(w, http.StatusOK, visible[start:end])
}

func (s *Server) handleGetRepoCreationPolicy(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	policy, err := s.evaluateRepoCreationPolicy(r.Context(), claims.UserID, claims.Username)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	resp := repoCreationPolicyResponse{
		CanCreatePublic:     policy.CanCreatePublic,
		CanCreatePrivate:    policy.CanCreatePrivate,
		PublicRepoCount:     policy.PublicRepoCount,
		PrivateRepoCount:    policy.PrivateRepoCount,
		MaxPublicRepos:      policy.MaxPublicRepos,
		MaxPrivateRepos:     policy.MaxPrivateRepos,
		RestrictToPublic:    policy.RestrictToPublic,
		RequirePrivatePlan:  policy.RequirePrivatePlan,
		PrivatePlanEligible: policy.PrivatePlanEligible,
		PublicReason:        policy.PublicReason,
		PrivateReason:       policy.PrivateReason,
	}
	if !policy.CanCreatePrivate && policy.PrivateReason != "" {
		resp.Reasons = append(resp.Reasons, policy.PrivateReason)
	}
	if !policy.CanCreatePublic && policy.PublicReason != "" && policy.PublicReason != policy.PrivateReason {
		resp.Reasons = append(resp.Reasons, policy.PublicReason)
	}
	jsonResponse(w, http.StatusOK, resp)
}
