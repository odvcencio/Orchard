package orchardmcp

import (
	"fmt"
	"net/url"
)

func codeIntelTools() []Tool {
	return []Tool{
		{
			Name:        "orchard_search_symbols",
			Description: "Search for code symbols (functions, types, methods, classes) in a repository using structural selectors. Supports wildcards and kind filters.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":    {Type: "string", Description: "Repository owner"},
					"repo":     {Type: "string", Description: "Repository name"},
					"ref":      {Type: "string", Description: "Branch, tag, or commit hash"},
					"selector": {Type: "string", Description: "Symbol selector (e.g. '*', 'ParseConfig', 'function_definition[name=/Parse/]'). Default: '*'"},
				},
				Required: []string{"owner", "ref", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_find_references",
			Description: "Find all references to a symbol by name. Returns file locations and reference kinds.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"ref":   {Type: "string", Description: "Branch, tag, or commit hash"},
					"name":  {Type: "string", Description: "Symbol name to find references for"},
				},
				Required: []string{"name", "owner", "ref", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_call_graph",
			Description: "Get the call graph for a symbol. Shows who calls this function and what it calls. Supports forward (callees) and reverse (callers) traversal.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":   {Type: "string", Description: "Repository owner"},
					"repo":    {Type: "string", Description: "Repository name"},
					"ref":     {Type: "string", Description: "Branch, tag, or commit hash"},
					"symbol":  {Type: "string", Description: "Symbol name to build call graph for"},
					"depth":   {Type: "integer", Description: "Traversal depth (1-16, default: 3)"},
					"reverse": {Type: "boolean", Description: "If true, show callers instead of callees"},
				},
				Required: []string{"owner", "ref", "repo", "symbol"},
			}.ToMap(),
		},
		{
			Name:        "orchard_impact_analysis",
			Description: "Analyze the impact of changing a symbol. Shows matched definitions, direct callers, and impact summary. Use this before modifying a function to understand blast radius.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":  {Type: "string", Description: "Repository owner"},
					"repo":   {Type: "string", Description: "Repository name"},
					"ref":    {Type: "string", Description: "Branch, tag, or commit hash"},
					"symbol": {Type: "string", Description: "Symbol name to analyze impact for"},
				},
				Required: []string{"owner", "ref", "repo", "symbol"},
			}.ToMap(),
		},
		{
			Name:        "orchard_entity_blame",
			Description: "Show who last modified a specific code entity (function, type, etc.) and when. Entity-level git blame.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"ref":   {Type: "string", Description: "Branch, tag, or commit hash"},
					"key":   {Type: "string", Description: "Entity key (from orchard_list_entities)"},
					"path":  {Type: "string", Description: "File path containing the entity"},
				},
				Required: []string{"key", "owner", "ref", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_diff",
			Description: "Get a structural diff between two refs. Shows entity-level changes (added, removed, modified functions/types), not just line changes.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"base":  {Type: "string", Description: "Base ref (branch, tag, or commit hash)"},
					"head":  {Type: "string", Description: "Head ref (branch, tag, or commit hash)"},
				},
				Required: []string{"base", "head", "owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_grep",
			Description: "Structural code search using tree-sitter patterns. Find code structures like 'func $NAME($$$) error' with metavariable captures. Returns matched text, line numbers, captures, and enclosing entity context.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":        {Type: "string", Description: "Repository owner"},
					"repo":         {Type: "string", Description: "Repository name"},
					"ref":          {Type: "string", Description: "Branch, tag, or commit hash"},
					"pattern":      {Type: "string", Description: "Structural pattern with metavariables (e.g. 'func $NAME($$$) error', 'if err != nil { return $$$ERR }')"},
					"lang":         {Type: "string", Description: "Language filter (e.g. 'go', 'python'). If omitted, searches all supported languages."},
					"path_pattern": {Type: "string", Description: "Glob pattern to filter files (e.g. '*.go', 'pkg/**/*.go')"},
				},
				Required: []string{"owner", "pattern", "ref", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_grep_replace",
			Description: "Structural search and replace using tree-sitter patterns. Finds matches and computes replacement edits using capture references ($NAME, $$$PARAMS) in the replacement template. Returns preview of changes.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":        {Type: "string", Description: "Repository owner"},
					"repo":         {Type: "string", Description: "Repository name"},
					"ref":          {Type: "string", Description: "Branch, tag, or commit hash"},
					"pattern":      {Type: "string", Description: "Structural pattern with metavariables"},
					"replacement":  {Type: "string", Description: "Replacement template using capture references (e.g. 'func $NAME($$$PARAMS) ($$$RETURNS, error)')"},
					"lang":         {Type: "string", Description: "Language filter (e.g. 'go', 'python')"},
					"path_pattern": {Type: "string", Description: "Glob pattern to filter files (e.g. '*.go')"},
					"preview":      {Type: "boolean", Description: "If true, only preview changes without applying them (default: true)"},
				},
				Required: []string{"owner", "pattern", "ref", "replacement", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_grep_diff",
			Description: "Search within a structural diff — find pattern matches that appear only in changed files between two refs. Useful for reviewing PRs by searching only the code that changed.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":   {Type: "string", Description: "Repository owner"},
					"repo":    {Type: "string", Description: "Repository name"},
					"base":    {Type: "string", Description: "Base ref"},
					"head":    {Type: "string", Description: "Head ref"},
					"pattern": {Type: "string", Description: "Structural pattern to search for in changed code"},
					"lang":    {Type: "string", Description: "Language filter"},
				},
				Required: []string{"base", "head", "owner", "pattern", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_entity_edit",
			Description: "Symbol-level edit operations on code entities. Supports replace_body, insert_before, insert_after, and delete operations on entities identified by their key. Creates a commit with the change.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner":      {Type: "string", Description: "Repository owner"},
					"repo":       {Type: "string", Description: "Repository name"},
					"ref":        {Type: "string", Description: "Branch, tag, or commit hash to read from"},
					"file":       {Type: "string", Description: "File path containing the entity"},
					"entity_key": {Type: "string", Description: "Entity key to edit (from orchard_list_entities or orchard_grep)"},
					"operation":  {Type: "string", Description: "Operation to perform", Enum: []string{"replace_body", "insert_before", "insert_after", "delete"}},
					"content":    {Type: "string", Description: "New content for replace_body/insert_before/insert_after (not needed for delete)"},
					"branch":     {Type: "string", Description: "Branch to commit to (defaults to ref)"},
					"message":    {Type: "string", Description: "Commit message (auto-generated if empty)"},
				},
				Required: []string{"entity_key", "file", "operation", "owner", "ref", "repo"},
			}.ToMap(),
		},
	}
}

func (s *Service) callSearchSymbols(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	ref, err := requiredStringArg(args, "ref")
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	if sel := stringArg(args, "selector", ""); sel != "" {
		params.Set("q", sel)
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/symbols/%s", owner, repo, ref), params)
}

func (s *Service) callFindReferences(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	ref, err := requiredStringArg(args, "ref")
	if err != nil {
		return nil, err
	}
	name, err := requiredStringArg(args, "name")
	if err != nil {
		return nil, err
	}

	params := url.Values{"name": {name}}
	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/references/%s", owner, repo, ref), params)
}

func (s *Service) callCallGraph(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	ref, err := requiredStringArg(args, "ref")
	if err != nil {
		return nil, err
	}
	symbol, err := requiredStringArg(args, "symbol")
	if err != nil {
		return nil, err
	}

	params := url.Values{"symbol": {symbol}}
	if depth := intArg(args, "depth", 0); depth > 0 {
		params.Set("depth", fmt.Sprintf("%d", depth))
	}
	if boolArg(args, "reverse", false) {
		params.Set("reverse", "true")
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/callgraph/%s", owner, repo, ref), params)
}

func (s *Service) callImpactAnalysis(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	ref, err := requiredStringArg(args, "ref")
	if err != nil {
		return nil, err
	}
	symbol, err := requiredStringArg(args, "symbol")
	if err != nil {
		return nil, err
	}

	params := url.Values{"symbol": {symbol}}
	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/impact/%s", owner, repo, ref), params)
}

func (s *Service) callEntityBlame(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	ref, err := requiredStringArg(args, "ref")
	if err != nil {
		return nil, err
	}
	key, err := requiredStringArg(args, "key")
	if err != nil {
		return nil, err
	}

	params := url.Values{"key": {key}}
	if path := stringArg(args, "path", ""); path != "" {
		params.Set("path", path)
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/entity-blame/%s", owner, repo, ref), params)
}

func (s *Service) callDiff(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	base, err := requiredStringArg(args, "base")
	if err != nil {
		return nil, err
	}
	head, err := requiredStringArg(args, "head")
	if err != nil {
		return nil, err
	}

	spec := base + "..." + head
	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/diff/%s", owner, repo, spec), nil)
}

func (s *Service) callGrep(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	ref, err := requiredStringArg(args, "ref")
	if err != nil {
		return nil, err
	}
	pattern, err := requiredStringArg(args, "pattern")
	if err != nil {
		return nil, err
	}

	body := map[string]any{"pattern": pattern}
	if lang := stringArg(args, "lang", ""); lang != "" {
		body["lang"] = lang
	}
	if pp := stringArg(args, "path_pattern", ""); pp != "" {
		body["path_pattern"] = pp
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/grep/%s", owner, repo, ref), body)
}

func (s *Service) callGrepReplace(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	ref, err := requiredStringArg(args, "ref")
	if err != nil {
		return nil, err
	}
	pattern, err := requiredStringArg(args, "pattern")
	if err != nil {
		return nil, err
	}
	replacement, err := requiredStringArg(args, "replacement")
	if err != nil {
		return nil, err
	}

	body := map[string]any{
		"pattern":     pattern,
		"replacement": replacement,
		"preview":     boolArg(args, "preview", true),
	}
	if lang := stringArg(args, "lang", ""); lang != "" {
		body["lang"] = lang
	}
	if pp := stringArg(args, "path_pattern", ""); pp != "" {
		body["path_pattern"] = pp
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/grep/replace/%s", owner, repo, ref), body)
}

func (s *Service) callGrepDiff(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	base, err := requiredStringArg(args, "base")
	if err != nil {
		return nil, err
	}
	head, err := requiredStringArg(args, "head")
	if err != nil {
		return nil, err
	}
	pattern, err := requiredStringArg(args, "pattern")
	if err != nil {
		return nil, err
	}

	body := map[string]any{"pattern": pattern}
	if lang := stringArg(args, "lang", ""); lang != "" {
		body["lang"] = lang
	}

	spec := base + "..." + head
	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/grep/diff/%s", owner, repo, spec), body)
}

func (s *Service) callEntityEdit(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	ref, err := requiredStringArg(args, "ref")
	if err != nil {
		return nil, err
	}
	file, err := requiredStringArg(args, "file")
	if err != nil {
		return nil, err
	}
	entityKey, err := requiredStringArg(args, "entity_key")
	if err != nil {
		return nil, err
	}
	operation, err := requiredStringArg(args, "operation")
	if err != nil {
		return nil, err
	}

	body := map[string]any{
		"ref":        ref,
		"file":       file,
		"entity_key": entityKey,
		"operation":  operation,
	}
	if content := stringArg(args, "content", ""); content != "" {
		body["content"] = content
	}
	if branch := stringArg(args, "branch", ""); branch != "" {
		body["branch"] = branch
	}
	if message := stringArg(args, "message", ""); message != "" {
		body["message"] = message
	}

	return s.client.post(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/entity/edit", owner, repo), body)
}
