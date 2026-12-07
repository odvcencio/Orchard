package orchardmcp

import (
	"fmt"
	"net/url"
)

func forgeTools() []Tool {
	return []Tool{
		{
			Name:        "orchard_get_repo",
			Description: "Get repository details including description, visibility, default branch, and star count.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
				},
				Required: []string{"owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_list_repos",
			Description: "List repositories for the authenticated user.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"limit": {Type: "integer", Description: "Max repos to return (default: 30)"},
					"page":  {Type: "integer", Description: "Page number (default: 1)"},
				},
			}.ToMap(),
		},
		{
			Name:        "orchard_create_pr",
			Description: "Create a pull request.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":         {Type: "string", Description: "Repository owner"},
					"repo":          {Type: "string", Description: "Repository name"},
					"title":         {Type: "string", Description: "PR title"},
					"body":          {Type: "string", Description: "PR description (markdown)"},
					"source_branch": {Type: "string", Description: "Source branch name"},
					"target_branch": {Type: "string", Description: "Target branch name (default: default branch)"},
				},
				Required: []string{"owner", "repo", "source_branch", "title"},
			}.ToMap(),
		},
		{
			Name:        "orchard_list_prs",
			Description: "List pull requests for a repository.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"state": {Type: "string", Description: "Filter by state", Enum: []string{"open", "closed", "merged", "all"}},
					"limit": {Type: "integer", Description: "Max PRs to return (default: 30)"},
					"page":  {Type: "integer", Description: "Page number (default: 1)"},
				},
				Required: []string{"owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_get_pr",
			Description: "Get details of a specific pull request.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":  {Type: "string", Description: "Repository owner"},
					"repo":   {Type: "string", Description: "Repository name"},
					"number": {Type: "integer", Description: "PR number"},
				},
				Required: []string{"number", "owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_pr_diff",
			Description: "Get the structural diff for a pull request. Shows entity-level changes.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":  {Type: "string", Description: "Repository owner"},
					"repo":   {Type: "string", Description: "Repository name"},
					"number": {Type: "integer", Description: "PR number"},
				},
				Required: []string{"number", "owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_merge_preview",
			Description: "Preview what a merge would look like without actually merging. Shows potential conflicts and file merge statuses.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":  {Type: "string", Description: "Repository owner"},
					"repo":   {Type: "string", Description: "Repository name"},
					"number": {Type: "integer", Description: "PR number"},
				},
				Required: []string{"number", "owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_merge_pr",
			Description: "Merge a pull request. Only succeeds if all merge gates pass.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":  {Type: "string", Description: "Repository owner"},
					"repo":   {Type: "string", Description: "Repository name"},
					"number": {Type: "integer", Description: "PR number"},
				},
				Required: []string{"number", "owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_comment_on_pr",
			Description: "Add a comment to a pull request. Supports entity-scoped comments.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":      {Type: "string", Description: "Repository owner"},
					"repo":       {Type: "string", Description: "Repository name"},
					"number":     {Type: "integer", Description: "PR number"},
					"body":       {Type: "string", Description: "Comment text (markdown)"},
					"file_path":  {Type: "string", Description: "File path for inline comment (optional)"},
					"entity_key": {Type: "string", Description: "Entity key for entity-scoped comment (optional)"},
				},
				Required: []string{"body", "number", "owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_review_pr",
			Description: "Submit a review on a pull request.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":  {Type: "string", Description: "Repository owner"},
					"repo":   {Type: "string", Description: "Repository name"},
					"number": {Type: "integer", Description: "PR number"},
					"state":  {Type: "string", Description: "Review state", Enum: []string{"approved", "changes_requested", "commented"}},
					"body":   {Type: "string", Description: "Review comment (optional)"},
				},
				Required: []string{"number", "owner", "repo", "state"},
			}.ToMap(),
		},
		{
			Name:        "orchard_create_issue",
			Description: "Create an issue in a repository.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"title": {Type: "string", Description: "Issue title"},
					"body":  {Type: "string", Description: "Issue body (markdown)"},
				},
				Required: []string{"owner", "repo", "title"},
			}.ToMap(),
		},
		{
			Name:        "orchard_list_issues",
			Description: "List issues in a repository.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"state": {Type: "string", Description: "Filter by state", Enum: []string{"open", "closed", "all"}},
					"limit": {Type: "integer", Description: "Max issues to return (default: 30)"},
					"page":  {Type: "integer", Description: "Page number (default: 1)"},
				},
				Required: []string{"owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_get_issue",
			Description: "Get details of a specific issue.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":  {Type: "string", Description: "Repository owner"},
					"repo":   {Type: "string", Description: "Repository name"},
					"number": {Type: "integer", Description: "Issue number"},
				},
				Required: []string{"number", "owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_comment_on_issue",
			Description: "Add a comment to an issue.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":  {Type: "string", Description: "Repository owner"},
					"repo":   {Type: "string", Description: "Repository name"},
					"number": {Type: "integer", Description: "Issue number"},
					"body":   {Type: "string", Description: "Comment text (markdown)"},
				},
				Required: []string{"body", "number", "owner", "repo"},
			}.ToMap(),
		},
	}
}

func (s *Service) callGetRepo(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s", owner, repo), nil)
}

func (s *Service) callListRepos(ctx callCtx, args map[string]any) (any, error) {
	params := url.Values{}
	if limit := intArg(args, "limit", 0); limit > 0 {
		params.Set("limit", fmt.Sprintf("%d", limit))
	}
	if page := intArg(args, "page", 0); page > 0 {
		params.Set("page", fmt.Sprintf("%d", page))
	}
	return s.client.get(ctx, "/api/v1/user/repos", params)
}

func (s *Service) callCreatePR(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	title, err := requiredStringArg(args, "title")
	if err != nil {
		return nil, err
	}
	sourceBranch, err := requiredStringArg(args, "source_branch")
	if err != nil {
		return nil, err
	}

	body := map[string]any{
		"title":         title,
		"source_branch": sourceBranch,
	}
	if b := stringArg(args, "body", ""); b != "" {
		body["body"] = b
	}
	if tb := stringArg(args, "target_branch", ""); tb != "" {
		body["target_branch"] = tb
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner, repo), body)
}

func (s *Service) callListPRs(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	if state := stringArg(args, "state", ""); state != "" {
		params.Set("state", state)
	}
	if limit := intArg(args, "limit", 0); limit > 0 {
		params.Set("limit", fmt.Sprintf("%d", limit))
	}
	if page := intArg(args, "page", 0); page > 0 {
		params.Set("page", fmt.Sprintf("%d", page))
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner, repo), params)
}

func (s *Service) callGetPR(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	number := intArg(args, "number", 0)
	if number <= 0 {
		return nil, fmt.Errorf("missing required argument \"number\"")
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner, repo, number), nil)
}

func (s *Service) callPRDiff(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	number := intArg(args, "number", 0)
	if number <= 0 {
		return nil, fmt.Errorf("missing required argument \"number\"")
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/diff", owner, repo, number), nil)
}

func (s *Service) callMergePreview(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	number := intArg(args, "number", 0)
	if number <= 0 {
		return nil, fmt.Errorf("missing required argument \"number\"")
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/merge-preview", owner, repo, number), nil)
}

func (s *Service) callMergePR(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	number := intArg(args, "number", 0)
	if number <= 0 {
		return nil, fmt.Errorf("missing required argument \"number\"")
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/merge", owner, repo, number), nil)
}

func (s *Service) callCommentOnPR(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	number := intArg(args, "number", 0)
	if number <= 0 {
		return nil, fmt.Errorf("missing required argument \"number\"")
	}
	commentBody, err := requiredStringArg(args, "body")
	if err != nil {
		return nil, err
	}

	body := map[string]any{"body": commentBody}
	if fp := stringArg(args, "file_path", ""); fp != "" {
		body["file_path"] = fp
	}
	if ek := stringArg(args, "entity_key", ""); ek != "" {
		body["entity_key"] = ek
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/comments", owner, repo, number), body)
}

func (s *Service) callReviewPR(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	number := intArg(args, "number", 0)
	if number <= 0 {
		return nil, fmt.Errorf("missing required argument \"number\"")
	}
	state, err := requiredStringArg(args, "state")
	if err != nil {
		return nil, err
	}

	body := map[string]any{"state": state}
	if b := stringArg(args, "body", ""); b != "" {
		body["body"] = b
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/reviews", owner, repo, number), body)
}

func (s *Service) callCreateIssue(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	title, err := requiredStringArg(args, "title")
	if err != nil {
		return nil, err
	}

	body := map[string]any{"title": title}
	if b := stringArg(args, "body", ""); b != "" {
		body["body"] = b
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/issues", owner, repo), body)
}

func (s *Service) callListIssues(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	if state := stringArg(args, "state", ""); state != "" {
		params.Set("state", state)
	}
	if limit := intArg(args, "limit", 0); limit > 0 {
		params.Set("limit", fmt.Sprintf("%d", limit))
	}
	if page := intArg(args, "page", 0); page > 0 {
		params.Set("page", fmt.Sprintf("%d", page))
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/issues", owner, repo), params)
}

func (s *Service) callGetIssue(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	number := intArg(args, "number", 0)
	if number <= 0 {
		return nil, fmt.Errorf("missing required argument \"number\"")
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/issues/%d", owner, repo, number), nil)
}

func (s *Service) callCommentOnIssue(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	number := intArg(args, "number", 0)
	if number <= 0 {
		return nil, fmt.Errorf("missing required argument \"number\"")
	}
	commentBody, err := requiredStringArg(args, "body")
	if err != nil {
		return nil, err
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/issues/%d/comments", owner, repo, number), map[string]any{
		"body": commentBody,
	})
}
