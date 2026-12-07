package orchardmcp

import (
	"context"
	"fmt"
	"sort"
)

// callCtx carries a context through a tool dispatch.
type callCtx = context.Context

// Tool describes an MCP tool with its input schema.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Service implements the MCP tool registry and dispatch.
type Service struct {
	client *Client
}

// NewService creates a new MCP service backed by the given API client.
func NewService(client *Client) *Service {
	return &Service{client: client}
}

// Tools returns all registered tool definitions sorted by name.
func (s *Service) Tools() []Tool {
	var tools []Tool
	tools = append(tools, browseTools()...)
	tools = append(tools, codeIntelTools()...)
	tools = append(tools, forgeTools()...)
	tools = append(tools, editTools()...)
	sort.Slice(tools, func(i, j int) bool {
		return tools[i].Name < tools[j].Name
	})
	return tools
}

// Call dispatches a tool invocation by name.
func (s *Service) Call(ctx callCtx, name string, args map[string]any) (any, error) {
	switch name {
	// Browse
	case "orchard_list_files":
		return s.callListFiles(ctx, args)
	case "orchard_list_entities":
		return s.callListEntities(ctx, args)
	case "orchard_read_entities":
		return s.callReadEntities(ctx, args)
	case "orchard_read_file":
		return s.callReadFile(ctx, args)
	case "orchard_list_branches":
		return s.callListBranches(ctx, args)
	case "orchard_list_commits":
		return s.callListCommits(ctx, args)

	// Code Intelligence
	case "orchard_search_symbols":
		return s.callSearchSymbols(ctx, args)
	case "orchard_find_references":
		return s.callFindReferences(ctx, args)
	case "orchard_call_graph":
		return s.callCallGraph(ctx, args)
	case "orchard_impact_analysis":
		return s.callImpactAnalysis(ctx, args)
	case "orchard_entity_blame":
		return s.callEntityBlame(ctx, args)
	case "orchard_diff":
		return s.callDiff(ctx, args)
	case "orchard_grep":
		return s.callGrep(ctx, args)
	case "orchard_grep_replace":
		return s.callGrepReplace(ctx, args)
	case "orchard_grep_diff":
		return s.callGrepDiff(ctx, args)
	case "orchard_entity_edit":
		return s.callEntityEdit(ctx, args)

	// Forge
	case "orchard_get_repo":
		return s.callGetRepo(ctx, args)
	case "orchard_list_repos":
		return s.callListRepos(ctx, args)
	case "orchard_create_pr":
		return s.callCreatePR(ctx, args)
	case "orchard_list_prs":
		return s.callListPRs(ctx, args)
	case "orchard_get_pr":
		return s.callGetPR(ctx, args)
	case "orchard_pr_diff":
		return s.callPRDiff(ctx, args)
	case "orchard_merge_preview":
		return s.callMergePreview(ctx, args)
	case "orchard_merge_pr":
		return s.callMergePR(ctx, args)
	case "orchard_comment_on_pr":
		return s.callCommentOnPR(ctx, args)
	case "orchard_review_pr":
		return s.callReviewPR(ctx, args)
	case "orchard_create_issue":
		return s.callCreateIssue(ctx, args)
	case "orchard_list_issues":
		return s.callListIssues(ctx, args)
	case "orchard_get_issue":
		return s.callGetIssue(ctx, args)
	case "orchard_comment_on_issue":
		return s.callCommentOnIssue(ctx, args)

	// Edit
	case "orchard_create_commit":
		return s.callCreateCommit(ctx, args)
	case "orchard_create_branch":
		return s.callCreateBranch(ctx, args)

	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}
