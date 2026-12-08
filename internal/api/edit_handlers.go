package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/service"
)

const maxEditBodyBytes = 50 << 20 // 50MB per-route override

func (s *Server) handleCreateCommit(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxEditBodyBytes)

	var req service.CreateCommitRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Branch == "" || req.Message == "" || len(req.Changes) == 0 {
		jsonError(w, "branch, message, and changes are required", http.StatusBadRequest)
		return
	}
	if req.Author == "" {
		req.Author = claims.Username
	}

	// Enforce branch protection rules on direct web commits (web commits are
	// unsigned and bypass PR review/check gates).
	if s.prSvc != nil && repo != nil {
		rule, err := s.prSvc.GetBranchProtectionRule(r.Context(), repo.ID, req.Branch)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			slog.Error("check branch protection", "error", err)
			jsonError(w, "internal error", http.StatusInternalServerError)
			return
		}
		if rule != nil && rule.Enabled && (rule.RequireApprovals || rule.RequireStatusChecks ||
			rule.RequireEntityOwnerApproval || rule.RequireLintPass ||
			rule.RequireNoNewDeadCode || rule.RequireSignedCommits) {
			jsonError(w, "direct commits are blocked on protected branch "+req.Branch+"; open a pull request", http.StatusForbidden)
			return
		}
	}

	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")
	store, err := s.repoSvc.OpenStore(r.Context(), owner, repoName)
	if err != nil {
		slog.Error("open store", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	reqCtx := context.WithoutCancel(r.Context())
	req.OnSuccess = func(branch string, _ object.Hash, _ object.Hash) {
		ctx, cancel := context.WithTimeout(reqCtx, 15*time.Second)
		defer cancel()
		if err := s.prSvc.DismissStaleReviews(ctx, repo.ID, branch); err != nil {
			slog.Error("web commit: dismiss stale reviews", "error", err, "repo_id", repo.ID, "branch", branch)
		}
	}

	jobID, err := s.editSvc.CreateCommit(r.Context(), store, req, claims.UserID)
	if err != nil {
		writeAppErr(w, err)
		return
	}

	jsonResponse(w, http.StatusAccepted, map[string]any{
		"job_id": jobID,
		"status": "queued",
	})
}

func (s *Server) handleCreateBranch(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1MB
	var req service.CreateBranchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" || req.SourceRef == "" {
		jsonError(w, "name and source_ref are required", http.StatusBadRequest)
		return
	}

	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")
	store, err := s.repoSvc.OpenStore(r.Context(), owner, repoName)
	if err != nil {
		slog.Error("open store", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	branchReqCtx := context.WithoutCancel(r.Context())
	req.BeforePush = func(sourceHash object.Hash) error {
		ctx, cancel := context.WithTimeout(branchReqCtx, 15*time.Second)
		defer cancel()
		return s.validateProtectedRefUpdate(ctx, repo.ID, "heads/"+req.Name, "", sourceHash)
	}

	jobID, err := s.editSvc.CreateBranch(r.Context(), store, req, claims.UserID)
	if err != nil {
		slog.Error("create branch", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	jsonResponse(w, http.StatusAccepted, map[string]any{
		"job_id": jobID,
		"status": "queued",
	})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())

	jobID := r.PathValue("job_id")
	if jobID == "" {
		jsonError(w, "job_id is required", http.StatusBadRequest)
		return
	}

	job, ok := s.opJobStore.GetForUser(jobID, claims.UserID)
	if !ok {
		jsonError(w, "job not found", http.StatusNotFound)
		return
	}

	jsonResponse(w, http.StatusOK, job)
}

func (s *Server) handleGetEditContext(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")
	ref := r.PathValue("ref")
	filePath := r.PathValue("path")

	blob, err := s.browseSvc.GetBlob(r.Context(), owner, repoName, ref, filePath)
	if err != nil {
		slog.Error("get blob", "error", err)
		jsonError(w, "not found", http.StatusNotFound)
		return
	}

	claims := auth.GetClaims(r.Context())
	canWrite := false
	if claims != nil {
		allowed, err := s.userHasRepoPermission(r.Context(), repo, claims.UserID, repoActionPush)
		if err == nil && allowed {
			if claims.IsAgent() && !claims.HasScope("write") && !claims.HasScope("*") {
				canWrite = false
			} else {
				canWrite = true
			}
		}
	}

	branchProtected := false
	if rule, err := s.prSvc.GetBranchProtectionRule(r.Context(), repo.ID, ref); err == nil && rule != nil {
		branchProtected = true
	}

	headCommit := ""
	store, err := s.repoSvc.OpenStore(r.Context(), owner, repoName)
	if err == nil {
		if h, err := store.Refs.Get("heads/" + ref); err == nil {
			headCommit = string(h)
		}
	}

	jsonResponse(w, http.StatusOK, map[string]any{
		"blob":             blob,
		"branch_protected": branchProtected,
		"can_write":        canWrite,
		"head_commit":      headCommit,
	})
}

func (s *Server) handleRepoHighlight(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		slog.Error("read highlight body", "error", err)
		jsonError(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	var req struct {
		Filename string `json:"filename"`
		Source   string `json:"source"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Filename == "" || req.Source == "" {
		jsonError(w, "filename and source are required", http.StatusBadRequest)
		return
	}

	result := s.highlightSvc.Highlight(req.Filename, []byte(req.Source))

	jsonResponse(w, http.StatusOK, map[string]any{
		"highlights": result.Highlights,
		"entities":   result.Entities,
	})
}
