package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

type createRepoWorkflowRequest struct {
	Name                string `json:"name"`
	Slug                string `json:"slug"`
	Description         string `json:"description"`
	Enabled             *bool  `json:"enabled"`
	AllowManualDispatch *bool  `json:"allow_manual_dispatch"`
	DefaultRef          string `json:"default_ref"`
}

type dispatchWorkflowRequest struct {
	Ref string `json:"ref"`
}

func (s *Server) handleListRepoWorkflows(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	workflows, err := s.prSvc.ListRepoWorkflows(r.Context(), repo.ID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, workflows)
}

func (s *Server) handleCreateRepoWorkflow(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	if !s.authorizeWorkflowManagement(w, r, repo, "manage") {
		return
	}

	var req createRepoWorkflowRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	claims := auth.GetClaims(r.Context())
	workflow := &models.RepoWorkflow{
		RepoID:          repo.ID,
		Name:            strings.TrimSpace(req.Name),
		Slug:            strings.TrimSpace(req.Slug),
		Description:     strings.TrimSpace(req.Description),
		DefaultRef:      strings.TrimSpace(req.DefaultRef),
		CreatedByUserID: claims.UserID,
	}
	if req.Enabled != nil {
		workflow.Enabled = *req.Enabled
	} else {
		workflow.Enabled = true
	}
	if req.AllowManualDispatch != nil {
		workflow.AllowManualDispatch = *req.AllowManualDispatch
	} else {
		workflow.AllowManualDispatch = true
	}

	if err := s.prSvc.CreateRepoWorkflow(r.Context(), workflow); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonResponse(w, http.StatusCreated, workflow)
}

func (s *Server) handleListWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	page, perPage := parsePagination(r, 50, 200)
	runs, err := s.prSvc.ListWorkflowRuns(r.Context(), repo.ID, page, perPage)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, runs)
}

func (s *Server) handleGetWorkflowRun(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	runID, ok := parsePathPositiveInt64(w, r, "run_id", "workflow run id")
	if !ok {
		return
	}

	run, err := s.prSvc.GetWorkflowRunDetail(r.Context(), repo.ID, runID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "workflow run not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, run)
}

func (s *Server) handleGetWorkflowRunLog(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	runID, ok := parsePathPositiveInt64(w, r, "run_id", "workflow run id")
	if !ok {
		return
	}

	run, err := s.prSvc.GetWorkflowRunDetail(r.Context(), repo.ID, runID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "workflow run not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, run.LogText)
}

func (s *Server) handleGetWorkflowRunArtifact(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	runID, ok := parsePathPositiveInt64(w, r, "run_id", "workflow run id")
	if !ok {
		return
	}
	artifactID, ok := parsePathPositiveInt64(w, r, "artifact_id", "workflow artifact id")
	if !ok {
		return
	}

	artifact, file, err := s.prSvc.OpenWorkflowRunArtifact(r.Context(), repo, runID, artifactID)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			jsonError(w, "not found", http.StatusNotFound)
		case errors.Is(err, os.ErrNotExist):
			slog.Error("workflow run artifact file missing", "repo_id", repo.ID, "run_id", runID, "artifact_id", artifactID, "error", err)
			jsonError(w, "not found", http.StatusNotFound)
		default:
			slog.Error("get workflow run artifact", "repo_id", repo.ID, "run_id", runID, "artifact_id", artifactID, "error", err)
			jsonError(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	defer file.Close()

	contentType := strings.TrimSpace(artifact.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(artifact.Name, `"`, "")+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, artifact.Name, artifact.CreatedAt, file)
}

func (s *Server) handleDispatchRepoWorkflow(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
	if !ok {
		return
	}
	if !s.authorizeWorkflowAction(w, r, repo, "dispatch") {
		return
	}

	workflowID, ok := parsePathPositiveInt64(w, r, "workflow_id", "workflow id")
	if !ok {
		return
	}
	workflow, err := s.prSvc.GetRepoWorkflow(r.Context(), repo.ID, workflowID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "workflow not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	var req dispatchWorkflowRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
	}
	claims := auth.GetClaims(r.Context())
	run, err := s.prSvc.DispatchWorkflow(r.Context(), workflow, claims.UserID, strings.TrimSpace(req.Ref))
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonResponse(w, http.StatusCreated, run)
}

func (s *Server) handleRerunWorkflowRun(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
	if !ok {
		return
	}
	if !s.authorizeWorkflowAction(w, r, repo, "rerun") {
		return
	}

	runID, ok := parsePathPositiveInt64(w, r, "run_id", "workflow run id")
	if !ok {
		return
	}
	claims := auth.GetClaims(r.Context())
	run, err := s.prSvc.RerunWorkflowRun(r.Context(), repo.ID, runID, claims.UserID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "workflow run not found", http.StatusNotFound)
			return
		}
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonResponse(w, http.StatusCreated, run)
}

func (s *Server) authorizeWorkflowManagement(w http.ResponseWriter, r *http.Request, repo *models.Repository, action string) bool {
	return s.authorizeWorkflowAction(w, r, repo, action)
}

func (s *Server) authorizeWorkflowAction(w http.ResponseWriter, r *http.Request, repo *models.Repository, action string) bool {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		jsonError(w, "authentication required", http.StatusUnauthorized)
		return false
	}
	if !claims.CanAccessRepo(repo.ID) {
		jsonError(w, "token is scoped to a different repository", http.StatusForbidden)
		return false
	}
	if claims.IsAgent() && !claims.HasScope("write") && !claims.HasScope("*") {
		jsonError(w, "token does not have write access", http.StatusForbidden)
		return false
	}
	facts, err := s.collectRepoAccessFacts(r.Context(), repo, claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return false
	}
	facts.Action = action
	allowed, err := s.launchPolicy.workflowActionAllowed(facts)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return false
	}
	if !allowed {
		jsonError(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}
