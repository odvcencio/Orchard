package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

type repoAction string

const (
	repoActionRead           repoAction = "read"
	repoActionPush           repoAction = "push"
	repoActionMerge          repoAction = "merge"
	repoActionManageIssues   repoAction = "manage_issues"
	repoActionManageSettings repoAction = "manage_settings"
)

// authorizeRepoRequest resolves {owner}/{repo} and enforces repo visibility/access.
// write=true requires authenticated push access.
func (s *Server) authorizeRepoRequest(w http.ResponseWriter, r *http.Request, write bool) (*models.Repository, bool) {
	action := repoActionRead
	if write {
		action = repoActionPush
	}
	return s.authorizeRepoActionRequest(w, r, action)
}

func (s *Server) authorizeRepoActionRequest(w http.ResponseWriter, r *http.Request, action repoAction) (*models.Repository, bool) {
	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")

	repo, err := s.repoSvc.Get(r.Context(), owner, repoName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "repository not found", http.StatusNotFound)
			return nil, false
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return nil, false
	}

	claims := auth.GetClaims(r.Context())

	// Public read is always allowed.
	if action == repoActionRead && !repo.IsPrivate {
		return repo, true
	}

	if claims == nil {
		if action != repoActionRead {
			jsonError(w, "authentication required", http.StatusUnauthorized)
		} else {
			// Hide private repository existence.
			jsonError(w, "repository not found", http.StatusNotFound)
		}
		return nil, false
	}
	if action != repoActionRead && !s.ensureAccountOnboarding(w, r, claims.UserID) {
		return nil, false
	}

	// Enforce repo-scoped agent token restrictions.
	if !claims.CanAccessRepo(repo.ID) {
		jsonError(w, "token is scoped to a different repository", http.StatusForbidden)
		return nil, false
	}

	// Enforce agent token scope restrictions.
	if claims.IsAgent() {
		if action != repoActionRead && !claims.HasScope("write") && !claims.HasScope("*") {
			jsonError(w, "token does not have write access", http.StatusForbidden)
			return nil, false
		}
	}

	allowed, err := s.userHasRepoPermission(r.Context(), repo, claims.UserID, action)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return nil, false
	}
	if !allowed {
		if repo.IsPrivate {
			jsonError(w, "repository not found", http.StatusNotFound)
		} else {
			jsonError(w, "forbidden", http.StatusForbidden)
		}
		return nil, false
	}
	return repo, true
}

func (s *Server) userHasRepoPermission(ctx context.Context, repo *models.Repository, userID int64, action repoAction) (bool, error) {
	facts, err := s.collectRepoAccessFacts(ctx, repo, userID)
	if err != nil {
		return false, err
	}
	facts.Action = string(action)
	return s.launchPolicy.repoActionAllowed(facts)
}

func (s *Server) collectRepoAccessFacts(ctx context.Context, repo *models.Repository, userID int64) (repoAccessPolicyFacts, error) {
	user, err := s.db.GetUserByID(ctx, userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return repoAccessPolicyFacts{}, err
	}
	facts := repoAccessPolicyFacts{
		IsInstanceAdmin: err == nil && user.IsAdmin,
		IsUserOwner:     repo.OwnerUserID != nil && *repo.OwnerUserID == userID,
		RepoIsArchived:  repo.IsArchived,
	}

	if repo.OwnerOrgID != nil {
		member, err := s.db.GetOrgMember(ctx, *repo.OwnerOrgID, userID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return repoAccessPolicyFacts{}, err
		}
		if err == nil {
			facts.IsOrgMember = true
			facts.IsOrgOwner = strings.EqualFold(strings.TrimSpace(member.Role), "owner")
		}

		hasTeamRules, err := s.db.HasRepoTeamAccessRules(ctx, repo.ID)
		if err != nil {
			return repoAccessPolicyFacts{}, err
		}
		facts.RepoHasTeamRules = hasTeamRules

		teamPerms, ok, err := s.db.GetRepoTeamPermissions(ctx, repo.ID, userID)
		if err != nil {
			return repoAccessPolicyFacts{}, err
		}
		if ok {
			facts.HasTeamAccess = true
			facts.TeamCanPush = teamPerms.CanPush
			facts.TeamCanMerge = teamPerms.CanMerge
			facts.TeamCanManageIssues = teamPerms.CanManageIssues
			facts.TeamCanManageSettings = teamPerms.CanManageSettings
		}
	}

	collab, err := s.db.GetCollaborator(ctx, repo.ID, userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return repoAccessPolicyFacts{}, err
	}
	if err == nil {
		perms := collab.Permissions()
		facts.HasCollaborator = true
		facts.CollaboratorCanPush = perms.CanPush
		facts.CollaboratorCanMerge = perms.CanMerge
		facts.CollaboratorCanManageIssues = perms.CanManageIssues
		facts.CollaboratorCanManageSettings = perms.CanManageSettings
	}

	return facts, nil
}

func (s *Server) userHasRepoAdminAccess(ctx context.Context, repo *models.Repository, userID int64) (bool, error) {
	return s.userHasRepoPermission(ctx, repo, userID, repoActionManageSettings)
}

func (s *Server) userHasRepoOwnershipControl(ctx context.Context, repo *models.Repository, userID int64) (bool, error) {
	user, err := s.db.GetUserByID(ctx, userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err == nil && user.IsAdmin {
		return true, nil
	}

	if repo.OwnerUserID != nil && *repo.OwnerUserID == userID {
		return true, nil
	}

	if repo.OwnerOrgID != nil {
		member, err := s.db.GetOrgMember(ctx, *repo.OwnerOrgID, userID)
		if err == nil {
			return strings.EqualFold(strings.TrimSpace(member.Role), "owner"), nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}

	return false, nil
}

func (s *Server) authorizeRepoOwnershipControlRequest(w http.ResponseWriter, r *http.Request) (*models.Repository, bool) {
	owner := strings.TrimSpace(r.PathValue("owner"))
	repoName := strings.TrimSpace(r.PathValue("repo"))
	if owner == "" || repoName == "" {
		jsonError(w, "repository is required", http.StatusBadRequest)
		return nil, false
	}

	repo, err := s.repoSvc.Get(r.Context(), owner, repoName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "repository not found", http.StatusNotFound)
			return nil, false
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return nil, false
	}

	claims := auth.GetClaims(r.Context())
	if claims == nil {
		jsonError(w, "authentication required", http.StatusUnauthorized)
		return nil, false
	}
	if !s.ensureAccountOnboarding(w, r, claims.UserID) {
		return nil, false
	}
	if !claims.CanAccessRepo(repo.ID) {
		jsonError(w, "token is scoped to a different repository", http.StatusForbidden)
		return nil, false
	}
	if claims.IsAgent() && !claims.HasScope("write") && !claims.HasScope("*") {
		jsonError(w, "token does not have write access", http.StatusForbidden)
		return nil, false
	}

	hasManageSettings, err := s.userHasRepoPermission(r.Context(), repo, claims.UserID, repoActionManageSettings)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return nil, false
	}
	hasOwnershipControl, err := s.userHasRepoOwnershipControl(r.Context(), repo, claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return nil, false
	}
	if hasOwnershipControl {
		return repo, true
	}
	if !hasManageSettings {
		if repo.IsPrivate {
			jsonError(w, "repository not found", http.StatusNotFound)
		} else {
			jsonError(w, "forbidden", http.StatusForbidden)
		}
		return nil, false
	}

	jsonError(w, "forbidden", http.StatusForbidden)
	return nil, false
}

func (s *Server) viewerCanRepoAction(ctx context.Context, repo *models.Repository, action repoAction) bool {
	claims := auth.GetClaims(ctx)
	if claims == nil || repo == nil {
		return false
	}

	if action != repoActionRead {
		ready, _, err := s.accountOnboardingStatus(ctx, claims.UserID)
		if err != nil || !ready {
			return false
		}
	}

	if !claims.CanAccessRepo(repo.ID) {
		return false
	}

	if claims.IsAgent() && action != repoActionRead && !claims.HasScope("write") && !claims.HasScope("*") {
		return false
	}

	allowed, err := s.userHasRepoPermission(ctx, repo, claims.UserID, action)
	return err == nil && allowed
}
