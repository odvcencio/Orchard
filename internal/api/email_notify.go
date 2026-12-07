package api

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/odvcencio/orchard/internal/models"
)

// emailNotifyPROpened sends email notifications to repo maintainers about a new PR.
func (s *Server) emailNotifyPROpened(ctx context.Context, repo *models.Repository, pr *models.PullRequest, actorID int64) {
	if !s.emailSvc.Enabled() {
		return
	}
	repoFullName := repo.OwnerName + "/" + repo.Name
	prURL := fmt.Sprintf("%s/%s/pulls/%d", s.baseURL, repoFullName, pr.Number)
	actorName := s.resolveUsername(ctx, actorID)

	recipients := s.notifyRecipientEmails(ctx, repo, actorID)
	for _, email := range recipients {
		if err := s.emailSvc.PROpened(ctx, email, repoFullName, pr.Title, pr.Number, actorName, prURL); err != nil {
			slog.Error("email pr opened", "error", err, "to", email)
		}
	}
}

// emailNotifyPRComment sends email notification to the PR author about a new comment.
func (s *Server) emailNotifyPRComment(ctx context.Context, repo *models.Repository, pr *models.PullRequest, comment *models.PRComment, actorID int64) {
	if !s.emailSvc.Enabled() || pr.AuthorID == actorID {
		return
	}
	author, err := s.db.GetUserByID(ctx, pr.AuthorID)
	if err != nil || author.Email == "" {
		return
	}
	repoFullName := repo.OwnerName + "/" + repo.Name
	prURL := fmt.Sprintf("%s/%s/pulls/%d", s.baseURL, repoFullName, pr.Number)
	actorName := s.resolveUsername(ctx, actorID)

	if err := s.emailSvc.PRComment(ctx, author.Email, repoFullName, pr.Title, pr.Number, actorName, comment.Body, prURL); err != nil {
		slog.Error("email pr comment", "error", err, "to", author.Email)
	}
}

// emailNotifyPRReview sends email notification to the PR author about a review.
func (s *Server) emailNotifyPRReview(ctx context.Context, repo *models.Repository, pr *models.PullRequest, review *models.PRReview, actorID int64) {
	if !s.emailSvc.Enabled() || pr.AuthorID == actorID {
		return
	}
	author, err := s.db.GetUserByID(ctx, pr.AuthorID)
	if err != nil || author.Email == "" {
		return
	}
	repoFullName := repo.OwnerName + "/" + repo.Name
	prURL := fmt.Sprintf("%s/%s/pulls/%d", s.baseURL, repoFullName, pr.Number)
	actorName := s.resolveUsername(ctx, actorID)

	if err := s.emailSvc.PRReview(ctx, author.Email, repoFullName, pr.Title, pr.Number, actorName, review.State, prURL); err != nil {
		slog.Error("email pr review", "error", err, "to", author.Email)
	}
}

// emailNotifyIssueComment sends email notification to the issue author about a new comment.
func (s *Server) emailNotifyIssueComment(ctx context.Context, repo *models.Repository, issue *models.Issue, comment *models.IssueComment, actorID int64) {
	if !s.emailSvc.Enabled() || issue.AuthorID == actorID {
		return
	}
	author, err := s.db.GetUserByID(ctx, issue.AuthorID)
	if err != nil || author.Email == "" {
		return
	}
	repoFullName := repo.OwnerName + "/" + repo.Name
	issueURL := fmt.Sprintf("%s/%s/issues/%d", s.baseURL, repoFullName, issue.Number)
	actorName := s.resolveUsername(ctx, actorID)

	if err := s.emailSvc.IssueComment(ctx, author.Email, repoFullName, issue.Title, issue.Number, actorName, comment.Body, issueURL); err != nil {
		slog.Error("email issue comment", "error", err, "to", author.Email)
	}
}

// emailNotifyIssueOpened sends email notifications to repo maintainers about a new issue.
func (s *Server) emailNotifyIssueOpened(ctx context.Context, repo *models.Repository, issue *models.Issue, actorID int64) {
	if !s.emailSvc.Enabled() {
		return
	}
	repoFullName := repo.OwnerName + "/" + repo.Name
	issueURL := fmt.Sprintf("%s/%s/issues/%d", s.baseURL, repoFullName, issue.Number)
	actorName := s.resolveUsername(ctx, actorID)

	recipients := s.notifyRecipientEmails(ctx, repo, actorID)
	for _, email := range recipients {
		if err := s.emailSvc.IssueOpened(ctx, email, repoFullName, issue.Title, issue.Number, actorName, issueURL); err != nil {
			slog.Error("email issue opened", "error", err, "to", email)
		}
	}
}

// emailNotifySecurityTokenCreated sends a security alert email when a new agent token is created.
func (s *Server) emailNotifySecurityTokenCreated(ctx context.Context, userID int64, tokenName, agentType, scope string) {
	if !s.emailSvc.Enabled() {
		return
	}
	user, err := s.db.GetUserByID(ctx, userID)
	if err != nil || user.Email == "" {
		return
	}
	settingsURL := s.baseURL + "/settings"
	if err := s.emailSvc.SecurityTokenCreated(ctx, user.Email, tokenName, agentType, scope, settingsURL); err != nil {
		slog.Error("email security token created", "error", err, "to", user.Email)
	}
}

// notifyRecipientEmails returns email addresses for repo maintainers, excluding the actor.
func (s *Server) notifyRecipientEmails(ctx context.Context, repo *models.Repository, excludeID int64) []string {
	var userIDs []int64
	if repo.OwnerUserID != nil {
		userIDs = append(userIDs, *repo.OwnerUserID)
	}
	emails := make([]string, 0)
	seen := make(map[int64]bool)
	for _, id := range userIDs {
		if id == excludeID || seen[id] {
			continue
		}
		seen[id] = true
		user, err := s.db.GetUserByID(ctx, id)
		if err != nil || user.Email == "" {
			continue
		}
		emails = append(emails, user.Email)
	}
	return emails
}

func (s *Server) resolveUsername(ctx context.Context, userID int64) string {
	user, err := s.db.GetUserByID(ctx, userID)
	if err != nil {
		return "someone"
	}
	return user.Username
}
