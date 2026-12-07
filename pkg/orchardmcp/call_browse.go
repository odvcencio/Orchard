package orchardmcp

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func browseTools() []Tool {
	return []Tool{
		{
			Name:        "orchard_list_files",
			Description: "List files and directories in a repository at a given ref and path.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"ref":   {Type: "string", Description: "Branch, tag, or commit hash (default: default branch)"},
					"path":  {Type: "string", Description: "Directory path (default: root)"},
				},
				Required: []string{"owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_list_entities",
			Description: "List structural code entities (functions, types, methods, classes) in a file. Returns an outline with entity keys, kinds, signatures, and line ranges.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"ref":   {Type: "string", Description: "Branch, tag, or commit hash"},
					"path":  {Type: "string", Description: "File path"},
				},
				Required: []string{"owner", "path", "ref", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_read_entities",
			Description: "Read specific code entities by key from a file. Returns the source code content, signature, and metadata for each requested entity. If no keys are specified, returns all entities in the file. Much more token-efficient than reading the entire file.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"ref":   {Type: "string", Description: "Branch, tag, or commit hash"},
					"path":  {Type: "string", Description: "File path"},
					"keys": {Type: "array", Description: "Entity keys to read (from orchard_list_entities). If empty, returns all entities.",
						Items: &Property{Type: "string"}},
				},
				Required: []string{"owner", "path", "ref", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_read_file",
			Description: "Read raw file content. Use orchard_read_entities for code files — it is more token-efficient. Use this for non-code files (configs, markdown, data).",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"ref":   {Type: "string", Description: "Branch, tag, or commit hash"},
					"path":  {Type: "string", Description: "File path"},
				},
				Required: []string{"owner", "path", "ref", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_list_branches",
			Description: "List all branches in a repository.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
				},
				Required: []string{"owner", "repo"},
			}.ToMap(),
		},
		{
			Name:        "orchard_list_commits",
			Description: "List commits on a branch or ref.",
			InputSchema: Schema{
				Properties: map[string]Property{
					"owner": {Type: "string", Description: "Repository owner"},
					"repo":  {Type: "string", Description: "Repository name"},
					"ref":   {Type: "string", Description: "Branch, tag, or commit hash"},
					"limit": {Type: "integer", Description: "Max commits to return (default: 30, max: 200)"},
					"page":  {Type: "integer", Description: "Page number (default: 1)"},
				},
				Required: []string{"owner", "ref", "repo"},
			}.ToMap(),
		},
	}
}

func (s *Service) callListFiles(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}
	ref := stringArg(args, "ref", "main")
	dirPath := stringArg(args, "path", "")

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/tree/%s/%s", owner, repo, ref, dirPath), nil)
}

func (s *Service) callListEntities(ctx callCtx, args map[string]any) (any, error) {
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
	path, err := requiredStringArg(args, "path")
	if err != nil {
		return nil, err
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/entities/%s/%s", owner, repo, ref, path), nil)
}

func (s *Service) callReadEntities(ctx callCtx, args map[string]any) (any, error) {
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
	path, err := requiredStringArg(args, "path")
	if err != nil {
		return nil, err
	}
	keys := stringSliceArg(args, "keys")

	// Fetch blob content and entity metadata.
	data, err := s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/blob/%s/%s", owner, repo, ref, path), nil)
	if err != nil {
		return nil, err
	}

	var blob struct {
		Data     []byte `json:"data"`
		Entities []struct {
			Key       string `json:"key"`
			Kind      string `json:"kind"`
			Name      string `json:"name"`
			DeclKind  string `json:"decl_kind"`
			Receiver  string `json:"receiver,omitempty"`
			Signature string `json:"signature,omitempty"`
			StartLine int    `json:"start_line"`
			EndLine   int    `json:"end_line"`
			BodyHash  string `json:"body_hash"`
		} `json:"entities"`
	}
	if err := json.Unmarshal(data, &blob); err != nil {
		return nil, fmt.Errorf("parse blob response: %w", err)
	}

	content := string(blob.Data)
	lines := strings.Split(content, "\n")

	keySet := make(map[string]bool, len(keys))
	for _, k := range keys {
		keySet[k] = true
	}

	var results []map[string]any
	for _, ent := range blob.Entities {
		if len(keys) > 0 && !keySet[ent.Key] && !keySet[ent.Name] {
			continue
		}
		start := ent.StartLine - 1
		end := ent.EndLine
		if start < 0 {
			start = 0
		}
		if end > len(lines) {
			end = len(lines)
		}
		if start >= end {
			continue
		}
		entContent := strings.Join(lines[start:end], "\n")

		result := map[string]any{
			"key":        ent.Key,
			"kind":       ent.Kind,
			"name":       ent.Name,
			"signature":  ent.Signature,
			"content":    entContent,
			"start_line": ent.StartLine,
			"end_line":   ent.EndLine,
		}
		if ent.Receiver != "" {
			result["receiver"] = ent.Receiver
		}
		results = append(results, result)
	}

	return map[string]any{
		"path":     path,
		"entities": results,
		"count":    len(results),
	}, nil
}

func (s *Service) callReadFile(ctx callCtx, args map[string]any) (any, error) {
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
	path, err := requiredStringArg(args, "path")
	if err != nil {
		return nil, err
	}

	data, err := s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/blob/%s/%s", owner, repo, ref, path), nil)
	if err != nil {
		return nil, err
	}

	// Strip highlights from the response — agents don't need them.
	var blob struct {
		Hash     string `json:"hash"`
		Data     []byte `json:"data"`
		Size     int    `json:"size"`
		Language string `json:"language,omitempty"`
	}
	if err := json.Unmarshal(data, &blob); err != nil {
		return nil, fmt.Errorf("parse blob response: %w", err)
	}

	return map[string]any{
		"hash":     blob.Hash,
		"content":  string(blob.Data),
		"size":     blob.Size,
		"language": blob.Language,
	}, nil
}

func (s *Service) callListBranches(ctx callCtx, args map[string]any) (any, error) {
	owner, err := requiredStringArg(args, "owner")
	if err != nil {
		return nil, err
	}
	repo, err := requiredStringArg(args, "repo")
	if err != nil {
		return nil, err
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/branches", owner, repo), nil)
}

func (s *Service) callListCommits(ctx callCtx, args map[string]any) (any, error) {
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
	if limit := intArg(args, "limit", 0); limit > 0 {
		params.Set("limit", fmt.Sprintf("%d", limit))
	}
	if page := intArg(args, "page", 0); page > 0 {
		params.Set("page", fmt.Sprintf("%d", page))
	}

	return s.client.get(ctx, fmt.Sprintf("/api/v1/repos/%s/%s/commits/%s", owner, repo, ref), params)
}
