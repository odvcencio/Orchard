package orchardmcp

import (
	"encoding/json"
	"fmt"
)

func editTools() []Tool {
	return []Tool{
		{
			Name:        "orchard_create_commit",
			Description: "Create a commit with file changes. Returns a job ID — the commit is created asynchronously. Use orchard_get_job to poll for completion.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":   {Type: "string", Description: "Repository owner"},
					"repo":    {Type: "string", Description: "Repository name"},
					"branch":  {Type: "string", Description: "Target branch"},
					"message": {Type: "string", Description: "Commit message"},
					"changes": {Type: "array", Description: "File changes to commit", Items: &Property{
						Type: "object",
						Properties: map[string]Property{
							"path":    {Type: "string", Description: "File path"},
							"content": {Type: "string", Description: "New file content (omit to delete)"},
							"action":  {Type: "string", Description: "Action type", Enum: []string{"create", "update", "delete"}},
						},
					}},
					"parent_hash": {Type: "string", Description: "Expected parent commit hash for CAS validation (prevents lost updates)"},
				},
				Required: []string{"branch", "changes", "message", "owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_create_branch",
			Description: "Create a new branch from a source ref. Returns a job ID — the branch is created asynchronously.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":      {Type: "string", Description: "Repository owner"},
					"repo":       {Type: "string", Description: "Repository name"},
					"name":       {Type: "string", Description: "New branch name"},
					"source_ref": {Type: "string", Description: "Source branch, tag, or commit hash to branch from"},
				},
				Required: []string{"name", "owner", "repo", "source_ref"},
			}.ToMap(),
		},
	}
}

func (s *Service) callCreateCommit(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	branch, err := requiredStringArg(args, "branch")
	if err != nil {
		return nil, err
	}
	message, err := requiredStringArg(args, "message")
	if err != nil {
		return nil, err
	}

	changesRaw, ok := args["changes"]
	if !ok {
		return nil, fmt.Errorf("missing required argument \"changes\"")
	}

	// Re-marshal changes to ensure proper JSON structure.
	changesJSON, err := json.Marshal(changesRaw)
	if err != nil {
		return nil, fmt.Errorf("invalid changes: %w", err)
	}
	var changes []any
	if err := json.Unmarshal(changesJSON, &changes); err != nil {
		return nil, fmt.Errorf("changes must be an array: %w", err)
	}

	body := map[string]any{
		"branch":  branch,
		"message": message,
		"changes": changes,
	}
	if ph := stringArg(args, "parent_hash", ""); ph != "" {
		body["parent_hash"] = ph
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/commits", owner, repo), body)
}

func (s *Service) callCreateBranch(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	name, err := requiredStringArg(args, "name")
	if err != nil {
		return nil, err
	}
	sourceRef, err := requiredStringArg(args, "source_ref")
	if err != nil {
		return nil, err
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/branches", owner, repo), map[string]any{
		"name":       name,
		"source_ref": sourceRef,
	})
}
