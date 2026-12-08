package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

type createPRRequest struct {
	Title        string `json:"title"`
	Body         string `json:"body"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	Draft        bool   `json:"draft"`
}

type mergePRRequest struct {
	MergeMethod        string `json:"merge_method"`
	DeleteSourceBranch *bool  `json:"delete_source_branch"`
}

func (s *Server) handleCreatePR(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
	if !ok {
		return
	}

	var req createPRRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Title == "" || req.SourceBranch == "" {
		jsonError(w, "title and source_branch are required", http.StatusBadRequest)
		return
	}
	if req.TargetBranch == "" {
		req.TargetBranch = repo.DefaultBranch
	}

	pr, err := s.prSvc.Create(r.Context(), repo.ID, claims.UserID, req.Title, req.Body, req.SourceBranch, req.TargetBranch, req.Draft)
	if err != nil {
		slog.Error("create pull request", "error", err, "repo_id", repo.ID)
		jsonError(w, "failed to create pull request", http.StatusBadRequest)
		return
	}
	if err := s.notifySvc.NotifyPullRequestOpened(r.Context(), repo, pr, claims.UserID); err != nil {
		slog.Error("notify pr opened", "error", err, "repo_id", repo.ID, "pr", pr.Number)
	}
	s.runAsync(r.Context(), "email pr opened", []any{"repo_id", repo.ID, "pr", pr.Number}, func(taskCtx context.Context) error {
		s.emailNotifyPROpened(taskCtx, repo, pr, claims.UserID)
		return nil
	})

	if err := s.webhookSvc.EmitPullRequestEvent(r.Context(), repo.ID, models.WebhookActionOpened, pr); err != nil {
		slog.Error("enqueue pr opened webhook", "error", err, "repo_id", repo.ID, "pr", pr.Number)
	}
	s.publishRepoEvent(repo.ID, "pull_request.opened", map[string]any{
		"number":        pr.Number,
		"title":         pr.Title,
		"state":         pr.State,
		"source_branch": pr.SourceBranch,
		"target_branch": pr.TargetBranch,
	})

	jsonResponse(w, http.StatusCreated, pr)
}

func (s *Server) handleListPRs(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	state := r.URL.Query().Get("state")
	page, perPage := parsePagination(r, 30, 200)
	prs, err := s.prSvc.List(r.Context(), repo.ID, state, page, perPage)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, prs)
}

func (s *Server) handleGetPR(w http.ResponseWriter, r *http.Request) {
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoRequest(w, r, false)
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
	jsonResponse(w, http.StatusOK, pr)
}

func (s *Server) handlePRDiff(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}

	result, err := s.prSvc.Diff(r.Context(), owner, repoName, pr)
	if err != nil {
		slog.Error("compute pr diff", "error", err, "repo", owner+"/"+repoName, "pr", pr.Number)
		jsonError(w, "failed to compute diff", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, result)
}

func (s *Server) handleMergePreview(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}

	preview, err := s.prSvc.MergePreview(r.Context(), owner, repoName, pr)
	if err != nil {
		slog.Error("merge preview", "error", err, "repo", owner+"/"+repoName, "pr", pr.Number)
		jsonError(w, "failed to compute merge preview", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, preview)
}

func (s *Server) handlePRMergeGate(w http.ResponseWriter, r *http.Request) {
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}

	gate, err := s.prSvc.EvaluateMergeGate(r.Context(), repo.ID, pr)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, gate)
}

func (s *Server) handleMergePR(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionMerge)
	if !ok {
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}
	if pr.State != models.PullRequestStateOpen {
		jsonError(w, "pull request is not open", http.StatusBadRequest)
		return
	}
	if pr.IsDraft {
		jsonError(w, "pull request is a draft", http.StatusConflict)
		return
	}

	var req mergePRRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
	}

	mergeMethod := service.NormalizeMergeMethod(req.MergeMethod)
	if mergeMethod == "" {
		jsonError(w, "invalid merge_method", http.StatusBadRequest)
		return
	}
	allowedMethod, err := s.repoMergeMethodAllowed(repo, mergeMethod)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !allowedMethod {
		jsonError(w, "merge method is not allowed for this repository", http.StatusForbidden)
		return
	}
	deleteSourceBranch := database.BoolValue(repo.DeleteSourceBranchOnMerge, true)
	if req.DeleteSourceBranch != nil {
		deleteSourceBranch = *req.DeleteSourceBranch
	}

	gate, err := s.prSvc.EvaluateMergeGate(r.Context(), repo.ID, pr)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !gate.Allowed {
		jsonResponse(w, http.StatusConflict, map[string]any{
			"error":   "merge blocked by branch protection",
			"reasons": gate.Reasons,
			"detail":  strings.Join(gate.Reasons, "; "),
		})
		return
	}

	mergerName := s.resolveMergeActorName(r.Context(), claims)

	mergeHash, sourceBranchDeleted, err := s.prSvc.Merge(r.Context(), owner, repoName, pr, mergerName, service.MergeOptions{
		Method:               mergeMethod,
		DeleteSourceBranch:   deleteSourceBranch,
		ExpectedSourceCommit: object.Hash(gate.SourceCommit),
		ExpectedTargetCommit: object.Hash(gate.TargetCommit),
	})
	if err != nil {
		slog.Error("merge pull request", "error", err, "repo", owner+"/"+repoName, "pr", pr.Number)
		writeAppErr(w, err)
		return
	}

	jsonResponse(w, http.StatusOK, map[string]any{
		"merge_commit":          string(mergeHash),
		"status":                models.PullRequestStateMerged,
		"merge_method":          pr.MergeMethod,
		"source_branch_deleted": sourceBranchDeleted,
	})
	s.publishRepoEvent(repo.ID, "pull_request.merged", map[string]any{
		"number":                pr.Number,
		"title":                 pr.Title,
		"state":                 models.PullRequestStateMerged,
		"merge_commit":          string(mergeHash),
		"merge_method":          pr.MergeMethod,
		"source_branch":         pr.SourceBranch,
		"target_branch":         pr.TargetBranch,
		"source_branch_deleted": sourceBranchDeleted,
	})

	if err := s.webhookSvc.EmitPullRequestEvent(r.Context(), repo.ID, models.WebhookActionMerged, pr); err != nil {
		slog.Error("enqueue pr merged webhook", "error", err, "repo_id", repo.ID, "pr", pr.Number)
	}
}

func (s *Server) handleUpdatePR(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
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
	if pr.State == models.PullRequestStateMerged {
		jsonError(w, "cannot update a merged pull request", http.StatusConflict)
		return
	}

	// Only the PR author or repo owner can edit
	if pr.AuthorID != claims.UserID {
		if repo.OwnerUserID == nil || *repo.OwnerUserID != claims.UserID {
			jsonError(w, "forbidden", http.StatusForbidden)
			return
		}
	}

	var req struct {
		Title *string `json:"title"`
		Body  *string `json:"body"`
		State *string `json:"state"`
		Draft *bool   `json:"draft"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Title != nil {
		pr.Title = strings.TrimSpace(*req.Title)
	}
	if req.Body != nil {
		pr.Body = strings.TrimSpace(*req.Body)
	}
	if req.State != nil {
		newState := strings.TrimSpace(*req.State)
		switch {
		case pr.State == models.PullRequestStateOpen && newState == models.PullRequestStateClosed:
			pr.State = models.PullRequestStateClosed
		case pr.State == models.PullRequestStateClosed && newState == models.PullRequestStateOpen:
			pr.State = models.PullRequestStateOpen
		case pr.State == newState:
			// no-op
		default:
			jsonError(w, "invalid state transition", http.StatusBadRequest)
			return
		}
	}
	if req.Draft != nil {
		pr.IsDraft = *req.Draft
	}
	if err := s.db.UpdatePullRequest(r.Context(), pr); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "cannot update a merged pull request", http.StatusConflict)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, pr)
}

func (s *Server) handleDeletePRComment(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	commentID, ok := parsePathPositiveInt64(w, r, "comment_id", "comment id")
	if !ok {
		return
	}
	if err := s.db.DeletePRComment(r.Context(), commentID, claims.UserID); err != nil {
		slog.Error("delete pr comment", "error", err, "comment_id", commentID)
		jsonError(w, "comment not found", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) resolveMergeActorName(ctx context.Context, claims *auth.Claims) string {
	if claims == nil {
		return "user-unknown"
	}
	fallbackName := "user-" + strconv.FormatInt(claims.UserID, 10)
	if mergerName := strings.TrimSpace(claims.Username); mergerName != "" {
		return mergerName
	}
	if s.db != nil {
		user, err := s.db.GetUserByID(ctx, claims.UserID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				slog.Warn("merge actor lookup returned no rows", "user_id", claims.UserID)
			} else {
				slog.Warn("merge actor lookup failed", "user_id", claims.UserID, "error", err)
			}
		} else if user == nil {
			slog.Warn("merge actor lookup returned nil user", "user_id", claims.UserID)
		} else if mergerName := strings.TrimSpace(user.Username); mergerName != "" {
			return mergerName
		}
	}
	return fallbackName
}

// PR Comments

type createPRCommentRequest struct {
	Body           string `json:"body"`
	FilePath       string `json:"file_path"`
	EntityKey      string `json:"entity_key"`
	EntityStableID string `json:"entity_stable_id"`
	LineNumber     *int   `json:"line_number"`
	CommitHash     string `json:"commit_hash"`
	ReplyTo        *int64 `json:"reply_to"`
}

func (s *Server) handleCreatePRComment(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
	if !ok {
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}

	var req createPRCommentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Body == "" {
		jsonError(w, "body is required", http.StatusBadRequest)
		return
	}

	if req.ReplyTo != nil {
		parent, err := s.db.GetPRComment(r.Context(), *req.ReplyTo)
		if err != nil || parent.PRID != pr.ID {
			jsonError(w, "parent comment not found on this pull request", http.StatusBadRequest)
			return
		}
	}

	comment := &models.PRComment{
		PRID:            pr.ID,
		AuthorID:        claims.UserID,
		Body:            req.Body,
		FilePath:        req.FilePath,
		EntityKey:       req.EntityKey,
		EntityStableID:  req.EntityStableID,
		LineNumber:      req.LineNumber,
		CommitHash:      req.CommitHash,
		ParentCommentID: req.ReplyTo,
	}
	if err := s.prSvc.CreateComment(r.Context(), comment); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	comment.AuthorName = claims.Username
	if err := s.notifySvc.NotifyPullRequestComment(r.Context(), repo, pr, comment, claims.UserID); err != nil {
		slog.Error("notify pr comment", "error", err, "repo_id", repo.ID, "pr", pr.Number)
	}
	s.runAsync(r.Context(), "email pr comment", []any{"repo_id", repo.ID, "pr", pr.Number}, func(taskCtx context.Context) error {
		s.emailNotifyPRComment(taskCtx, repo, pr, comment, claims.UserID)
		return nil
	})
	jsonResponse(w, http.StatusCreated, comment)
}

func (s *Server) handleListPRComments(w http.ResponseWriter, r *http.Request) {
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}

	page, perPage := parsePagination(r, 50, 200)
	comments, err := s.prSvc.ListComments(r.Context(), pr.ID, page, perPage)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, comments)
}

// PR Reviews

type createPRReviewRequest struct {
	State      string `json:"state"` // "approved", "changes_requested", "commented"
	Body       string `json:"body"`
	CommitHash string `json:"commit_hash"`
}

type dismissPRReviewRequest struct {
	Reason string `json:"reason"`
}

func (s *Server) handleCreatePRReview(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
	if !ok {
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}

	var req createPRReviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if !models.IsPRReviewState(req.State) {
		jsonError(w, "invalid review state", http.StatusBadRequest)
		return
	}

	commitHash := strings.TrimSpace(req.CommitHash)
	if commitHash == "" {
		if store, openErr := s.repoSvc.OpenStore(r.Context(), repo.OwnerName, repo.Name); openErr == nil {
			if h, refErr := store.Refs.Get("heads/" + pr.SourceBranch); refErr == nil && strings.TrimSpace(string(h)) != "" {
				commitHash = string(h)
			}
		}
		if commitHash == "" {
			commitHash = strings.TrimSpace(pr.SourceCommit)
		}
	}

	review := &models.PRReview{
		PRID:       pr.ID,
		AuthorID:   claims.UserID,
		State:      req.State,
		Body:       req.Body,
		CommitHash: commitHash,
	}
	if err := s.prSvc.CreateReview(r.Context(), review); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if err := s.notifySvc.NotifyPullRequestReview(r.Context(), repo, pr, review, claims.UserID); err != nil {
		slog.Error("notify pr review", "error", err, "repo_id", repo.ID, "pr", pr.Number)
	}
	s.runAsync(r.Context(), "email pr review", []any{"repo_id", repo.ID, "pr", pr.Number}, func(taskCtx context.Context) error {
		s.emailNotifyPRReview(taskCtx, repo, pr, review, claims.UserID)
		return nil
	})
	jsonResponse(w, http.StatusCreated, review)
}

func (s *Server) handleDismissPRReview(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.IsAgent() {
		jsonError(w, "authentication required", http.StatusUnauthorized)
		return
	}
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}
	reviewID, ok := parsePathPositiveInt64(w, r, "review_id", "review id")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	allowed, err := s.userHasRepoAdminAccess(r.Context(), repo, claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !allowed {
		jsonError(w, "only repository administrators can dismiss reviews", http.StatusForbidden)
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}
	reviews, err := s.db.ListPRReviews(r.Context(), pr.ID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	var review *models.PRReview
	for i := range reviews {
		if reviews[i].ID == reviewID {
			review = &reviews[i]
			break
		}
	}
	if review == nil {
		jsonError(w, "review not found", http.StatusNotFound)
		return
	}
	if review.DismissedAt != nil {
		jsonError(w, "review already dismissed", http.StatusConflict)
		return
	}

	var req dismissPRReviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if err := s.prSvc.DismissReview(r.Context(), pr.ID, reviewID, claims.UserID, req.Reason); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]string{"status": "dismissed"})
}

func (s *Server) handleListPRReviews(w http.ResponseWriter, r *http.Request) {
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}

	page, perPage := parsePagination(r, 50, 200)
	reviews, err := s.prSvc.ListReviews(r.Context(), pr.ID, page, perPage)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, reviews)
}
