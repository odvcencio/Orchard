package service

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

type IssueService struct {
	db database.IssueStore
}

func NewIssueService(db database.IssueStore) *IssueService {
	return &IssueService{db: db}
}

func (s *IssueService) Create(ctx context.Context, repoID, authorID int64, title, body string, labels, assignees []string) (*models.Issue, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("title is required")
	}
	issue := &models.Issue{
		RepoID:    repoID,
		Title:     title,
		Body:      body,
		State:     models.IssueStateOpen,
		AuthorID:  authorID,
		Labels:    normalizeIssueLabels(labels),
		Assignees: normalizeIssueAssignees(assignees),
	}
	if err := s.db.CreateIssue(ctx, issue); err != nil {
		return nil, err
	}
	return issue, nil
}

func (s *IssueService) Get(ctx context.Context, repoID int64, number int) (*models.Issue, error) {
	issue, err := s.db.GetIssue(ctx, repoID, number)
	if err != nil {
		return nil, err
	}
	if err := s.attachIssueMetadata(ctx, []*models.Issue{issue}); err != nil {
		return nil, err
	}
	return issue, nil
}

func (s *IssueService) List(ctx context.Context, repoID int64, state string, page, perPage int) ([]models.Issue, error) {
	if state != "" && !models.IsIssueState(state) {
		return nil, fmt.Errorf("state must be open or closed")
	}
	limit, offset := normalizePage(page, perPage, 30, 200)
	issues, err := s.db.ListIssuesPage(ctx, repoID, state, limit, offset)
	if err != nil {
		return nil, err
	}
	if err := s.attachIssueMetadata(ctx, issuesToPtrs(issues)); err != nil {
		return nil, err
	}
	return issues, nil
}

func (s *IssueService) Update(ctx context.Context, issue *models.Issue, labels, assignees []string) error {
	if strings.TrimSpace(issue.Title) == "" {
		return fmt.Errorf("title is required")
	}
	switch issue.State {
	case models.IssueStateOpen:
		issue.ClosedAt = nil
	case models.IssueStateClosed:
		if issue.ClosedAt == nil {
			now := time.Now()
			issue.ClosedAt = &now
		}
	default:
		return fmt.Errorf("state must be open or closed")
	}
	if labels == nil {
		labels = labelNamesFromIssue(issue.Labels)
	}
	if assignees == nil {
		assignees = assigneeNamesFromIssue(issue.Assignees)
	}
	issue.Labels = normalizeIssueLabels(labels)
	issue.Assignees = normalizeIssueAssignees(assignees)
	return s.db.UpdateIssue(ctx, issue)
}

func (s *IssueService) CreateComment(ctx context.Context, issueID, authorID int64, body string) (*models.IssueComment, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, fmt.Errorf("body is required")
	}
	c := &models.IssueComment{
		IssueID:  issueID,
		AuthorID: authorID,
		Body:     body,
	}
	if err := s.db.CreateIssueComment(ctx, c); err != nil {
		return nil, err
	}
	return c, nil
}

func (s *IssueService) ListComments(ctx context.Context, issueID int64, page, perPage int) ([]models.IssueComment, error) {
	limit, offset := normalizePage(page, perPage, 50, 200)
	return s.db.ListIssueCommentsPage(ctx, issueID, limit, offset)
}

func (s *IssueService) attachIssueMetadata(ctx context.Context, issues []*models.Issue) error {
	if len(issues) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(issues))
	for _, issue := range issues {
		if issue != nil {
			ids = append(ids, issue.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	labelsByIssue, err := s.db.ListIssueLabelsForIssues(ctx, ids)
	if err != nil {
		return err
	}
	assigneesByIssue, err := s.db.ListIssueAssigneesForIssues(ctx, ids)
	if err != nil {
		return err
	}
	for _, issue := range issues {
		if issue == nil {
			continue
		}
		issue.Labels = labelsByIssue[issue.ID]
		if issue.Labels == nil {
			issue.Labels = []models.IssueLabel{}
		}
		issue.Assignees = assigneesByIssue[issue.ID]
		if issue.Assignees == nil {
			issue.Assignees = []models.IssueAssignee{}
		}
	}
	return nil
}

func issuesToPtrs(issues []models.Issue) []*models.Issue {
	ptrs := make([]*models.Issue, 0, len(issues))
	for i := range issues {
		ptrs = append(ptrs, &issues[i])
	}
	return ptrs
}

func normalizeIssueLabels(names []string) []models.IssueLabel {
	if len(names) == 0 {
		return []models.IssueLabel{}
	}
	labels := make([]models.IssueLabel, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		labels = append(labels, models.IssueLabel{
			Name:  name,
			Color: issueLabelColor(name),
		})
	}
	return labels
}

func normalizeIssueAssignees(usernames []string) []models.IssueAssignee {
	if len(usernames) == 0 {
		return []models.IssueAssignee{}
	}
	assignees := make([]models.IssueAssignee, 0, len(usernames))
	seen := make(map[string]struct{}, len(usernames))
	for _, raw := range usernames {
		username := strings.TrimSpace(raw)
		if username == "" {
			continue
		}
		key := strings.ToLower(username)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		assignees = append(assignees, models.IssueAssignee{Username: username})
	}
	return assignees
}

func labelNamesFromIssue(labels []models.IssueLabel) []string {
	if len(labels) == 0 {
		return nil
	}
	names := make([]string, 0, len(labels))
	for _, label := range labels {
		if strings.TrimSpace(label.Name) != "" {
			names = append(names, label.Name)
		}
	}
	return names
}

func assigneeNamesFromIssue(assignees []models.IssueAssignee) []string {
	if len(assignees) == 0 {
		return nil
	}
	names := make([]string, 0, len(assignees))
	for _, assignee := range assignees {
		if strings.TrimSpace(assignee.Username) != "" {
			names = append(names, assignee.Username)
		}
	}
	return names
}

func issueLabelColor(name string) string {
	palette := []string{
		"#0ea5e9",
		"#10b981",
		"#f59e0b",
		"#ef4444",
		"#8b5cf6",
		"#ec4899",
		"#14b8a6",
		"#f97316",
		"#6366f1",
		"#22c55e",
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(name))))
	return palette[int(h.Sum32())%len(palette)]
}
