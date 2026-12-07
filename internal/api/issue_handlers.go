package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

type createIssueRequest struct {
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	Labels    []string `json:"labels"`
	Assignees []string `json:"assignees"`
}

func (s *Server) handleCreateIssue(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageIssues)
	if !ok {
		return
	}

	var req createIssueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	issue, err := s.issueSvc.Create(r.Context(), repo.ID, claims.UserID, req.Title, req.Body, req.Labels, req.Assignees)
	if err != nil {
		slog.Error("create issue", "error", err, "repo_id", repo.ID)
		jsonError(w, "failed to create issue", http.StatusBadRequest)
		return
	}
	issue.AuthorName = claims.Username
	if err := s.notifySvc.NotifyIssueOpened(r.Context(), repo, issue, claims.UserID); err != nil {
		slog.Error("notify issue opened", "error", err, "repo_id", repo.ID, "issue", issue.Number)
	}
	s.runAsync(r.Context(), "email issue opened", []any{"repo_id", repo.ID, "issue", issue.Number}, func(taskCtx context.Context) error {
		s.emailNotifyIssueOpened(taskCtx, repo, issue, claims.UserID)
		return nil
	})

	if err := s.webhookSvc.EmitIssueEvent(r.Context(), repo.ID, models.WebhookActionOpened, issue.Number, issue.Title, issue.Body, models.IssueStateOpen); err != nil {
		slog.Error("enqueue issue opened webhook", "error", err, "repo_id", repo.ID, "issue", issue.Number)
	}
	s.publishRepoEvent(repo.ID, "issue.opened", map[string]any{
		"number": issue.Number,
		"title":  issue.Title,
		"state":  issue.State,
	})

	jsonResponse(w, http.StatusCreated, issue)
}

func (s *Server) handleListIssues(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	state := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("state")))
	if state == "all" {
		state = ""
	}
	page, perPage := parsePagination(r, 30, 200)
	issues, err := s.issueSvc.List(r.Context(), repo.ID, state, page, perPage)
	if err != nil {
		slog.Error("list issues", "error", err, "repo_id", repo.ID)
		jsonError(w, "failed to list issues", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, issues)
}

func (s *Server) handleGetIssue(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	number, ok := parsePathPositiveInt(w, r, "number", "issue number")
	if !ok {
		return
	}
	issue, err := s.issueSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "issue not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, issue)
}

type updateIssueRequest struct {
	Title     *string  `json:"title"`
	Body      *string  `json:"body"`
	State     *string  `json:"state"` // "open"|"closed"
	Labels    []string `json:"labels"`
	Assignees []string `json:"assignees"`
}

func (s *Server) handleUpdateIssue(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageIssues)
	if !ok {
		return
	}
	number, ok := parsePathPositiveInt(w, r, "number", "issue number")
	if !ok {
		return
	}
	issue, err := s.issueSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "issue not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	beforeState := issue.State

	var req updateIssueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Title != nil {
		issue.Title = strings.TrimSpace(*req.Title)
	}
	if req.Body != nil {
		issue.Body = strings.TrimSpace(*req.Body)
	}
	if req.State != nil {
		newState := strings.ToLower(strings.TrimSpace(*req.State))
		if !models.IsIssueState(newState) {
			jsonError(w, "invalid state: must be 'open' or 'closed'", http.StatusBadRequest)
			return
		}
		issue.State = newState
	}

	if err := s.issueSvc.Update(r.Context(), issue, req.Labels, req.Assignees); err != nil {
		slog.Error("update issue", "error", err, "issue_id", issue.ID)
		jsonError(w, "failed to update issue", http.StatusBadRequest)
		return
	}

	action := issueWebhookAction(beforeState, issue.State)
	if err := s.webhookSvc.EmitIssueEvent(r.Context(), repo.ID, action, issue.Number, issue.Title, issue.Body, issue.State); err != nil {
		slog.Error("enqueue issue webhook", "error", err, "repo_id", repo.ID, "issue", issue.Number, "action", action)
	}
	s.publishRepoEvent(repo.ID, "issue."+action, map[string]any{
		"number": issue.Number,
		"title":  issue.Title,
		"state":  issue.State,
	})

	jsonResponse(w, http.StatusOK, issue)
}

type createIssueCommentRequest struct {
	Body string `json:"body"`
}

func (s *Server) handleCreateIssueComment(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageIssues)
	if !ok {
		return
	}
	number, ok := parsePathPositiveInt(w, r, "number", "issue number")
	if !ok {
		return
	}
	issue, err := s.issueSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "issue not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	var req createIssueCommentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	comment, err := s.issueSvc.CreateComment(r.Context(), issue.ID, claims.UserID, req.Body)
	if err != nil {
		slog.Error("create issue comment", "error", err, "issue_id", issue.ID)
		jsonError(w, "failed to create comment", http.StatusBadRequest)
		return
	}
	comment.AuthorName = claims.Username
	if err := s.notifySvc.NotifyIssueComment(r.Context(), repo, issue, comment, claims.UserID); err != nil {
		slog.Error("notify issue comment", "error", err, "repo_id", repo.ID, "issue", issue.Number)
	}
	s.runAsync(r.Context(), "email issue comment", []any{"repo_id", repo.ID, "issue", issue.Number}, func(taskCtx context.Context) error {
		s.emailNotifyIssueComment(taskCtx, repo, issue, comment, claims.UserID)
		return nil
	})
	jsonResponse(w, http.StatusCreated, comment)
}

func (s *Server) handleDeleteIssueComment(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	commentID, ok := parsePathPositiveInt64(w, r, "comment_id", "comment id")
	if !ok {
		return
	}
	if err := s.db.DeleteIssueComment(r.Context(), commentID, claims.UserID); err != nil {
		slog.Error("delete issue comment", "error", err, "comment_id", commentID)
		jsonError(w, "comment not found", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListIssueComments(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	number, ok := parsePathPositiveInt(w, r, "number", "issue number")
	if !ok {
		return
	}
	issue, err := s.issueSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "issue not found", http.StatusNotFound)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	page, perPage := parsePagination(r, 50, 200)
	comments, err := s.issueSvc.ListComments(r.Context(), issue.ID, page, perPage)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, comments)
}

func issueWebhookAction(beforeState, afterState string) string {
	if beforeState == afterState {
		return models.WebhookActionEdited
	}
	switch afterState {
	case models.IssueStateClosed:
		return models.WebhookActionClosed
	case models.IssueStateOpen:
		return models.WebhookActionReopened
	default:
		return models.WebhookActionEdited
	}
}
