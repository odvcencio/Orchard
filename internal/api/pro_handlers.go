package api

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

func (s *Server) handlePRIntelligence(w http.ResponseWriter, r *http.Request) {
	repoModel, ok := s.authorizeProRepoRead(w, r)
	if !ok {
		return
	}
	if !s.checkProFeatureAccess(w, r, models.EntitlementFeatureMergeIntel, repoModel.IsPrivate) {
		return
	}
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}
	owner, repo := r.PathValue("owner"), r.PathValue("repo")
	report, err := s.prSvc.AnalyzePRIntelligence(r.Context(), owner, repo, number)
	if errors.Is(err, sql.ErrNoRows) {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}
	if err != nil {
		slog.Error("analyze pull request", "error", err, "repo", owner+"/"+repo, "number", number)
		jsonError(w, "failed to analyze pull request", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, report)
}

func (s *Server) handleCoordStatus(w http.ResponseWriter, r *http.Request) {
	repoModel, ok := s.authorizeProRepoRead(w, r)
	if !ok {
		return
	}
	if !s.checkProFeatureAccess(w, r, models.EntitlementFeatureCoordRelay, repoModel.IsPrivate) {
		return
	}
	owner, repo := r.PathValue("owner"), r.PathValue("repo")
	status, err := s.repoSvc.GetRepoCoordStatus(r.Context(), owner, repo)
	if err != nil {
		slog.Error("read hosted coordination status", "error", err, "repo", owner+"/"+repo)
		jsonError(w, "failed to read coordination status", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, status)
}

func (s *Server) authorizeProRepoRead(w http.ResponseWriter, r *http.Request) (*models.Repository, bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		jsonError(w, "authentication required", http.StatusUnauthorized)
		return nil, false
	}
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionRead)
	if !ok {
		return nil, false
	}
	if !claims.CanAccessRepo(repo.ID) {
		jsonError(w, "token is scoped to a different repository", http.StatusForbidden)
		return nil, false
	}
	if claims.IsAgent() && !claims.HasScope("read") && !claims.HasScope("write") && !claims.HasScope("*") {
		jsonError(w, "agent token scope insufficient", http.StatusForbidden)
		return nil, false
	}
	return repo, true
}
