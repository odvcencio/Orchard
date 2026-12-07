package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/odvcencio/orchard/pkg/orchardmcp"
)

type Tool = orchardmcp.Tool

type Service struct {
	legacy     *orchardmcp.Service
	client     *Client
	httpClient *http.Client
}

func NewService(client *Client) *Service {
	return &Service{legacy: orchardmcp.NewService(client), client: client, httpClient: defaultCodeIntelHTTPClient}
}

func (s *Service) Tools() []Tool {
	tools := append(s.legacy.Tools(),
		codeIntelTool("orchard_semantic_search", "Find code using ranked semantic and keyword search.", []string{"query"}, map[string]any{
			"query":  map[string]any{"type": "string"},
			"top":    map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 10},
			"hybrid": map[string]any{"type": "boolean", "default": true},
			"lang":   map[string]any{"type": "string", "description": "Language filter"},
			"file":   map[string]any{"type": "string", "description": "Repository-relative file or directory"},
			"kind":   map[string]any{"type": "string", "description": "Symbol kind filter"},
		}),
		codeIntelTool("orchard_context_pack", "Get ranked function bodies and signatures within a token budget.", nil, map[string]any{
			"query":         map[string]any{"type": "string"},
			"focus_symbols": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"budget_tokens": map[string]any{"type": "integer", "minimum": 1, "maximum": 32000, "default": 4000},
			"semantic":      map[string]any{"type": "boolean", "default": true},
		}),
		repoTool(prIntelligenceTool, "Review structural PR changes, semantic duplicates, and downstream callers.", []string{"number"}, map[string]any{
			"number": map[string]any{"type": "integer", "minimum": 1, "description": "Pull request number"},
		}),
		repoTool(coordStatusTool, "Read hosted agent feeds and the integration queue.", nil, map[string]any{}),
	)
	slices.SortFunc(tools, func(a, b Tool) int { return strings.Compare(a.Name, b.Name) })
	return tools
}

func codeIntelTool(name, description string, required []string, properties map[string]any) Tool {
	properties["ref"] = map[string]any{"type": "string", "description": "Branch, tag, or commit hash"}
	tool := repoTool(name, description, append([]string{"ref"}, required...), properties)
	if name == "orchard_context_pack" {
		tool.InputSchema["anyOf"] = []map[string]any{
			{"required": []string{"query"}},
			{"required": []string{"focus_symbols"}},
		}
	}
	return tool
}

func repoTool(name, description string, required []string, properties map[string]any) Tool {
	properties["owner"] = map[string]any{"type": "string", "description": "Repository owner"}
	properties["repo"] = map[string]any{"type": "string", "description": "Repository name"}
	return Tool{Name: name, Description: description, InputSchema: map[string]any{
		"type":       "object",
		"properties": properties,
		"required":   append([]string{"owner", "repo"}, required...),
	}}
}

type codeIntelArgs struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Ref    string `json:"ref"`
	Query  string `json:"query"`
	Number int    `json:"number"`

	Top    *int   `json:"top"`
	Hybrid *bool  `json:"hybrid"`
	Lang   string `json:"lang"`
	File   string `json:"file"`
	Kind   string `json:"kind"`

	FocusSymbols []string `json:"focus_symbols"`
	BudgetTokens int      `json:"budget_tokens"`
	Semantic     *bool    `json:"semantic"`
}

func (s *Service) Call(ctx context.Context, name string, args map[string]any) (any, error) {
	switch name {
	case "orchard_semantic_search", "orchard_context_pack", prIntelligenceTool, coordStatusTool:
	default:
		return s.legacy.Call(ctx, name, args)
	}
	payload, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("invalid tool arguments: %w", err)
	}
	var input codeIntelArgs
	if err := json.Unmarshal(payload, &input); err != nil {
		return nil, fmt.Errorf("invalid tool arguments: %w", err)
	}
	for _, arg := range []struct{ name, value string }{
		{"owner", input.Owner}, {"repo", input.Repo},
	} {
		if strings.TrimSpace(arg.value) == "" || arg.value == "." || arg.value == ".." {
			return nil, fmt.Errorf("valid %s is required", arg.name)
		}
	}
	switch name {
	case prIntelligenceTool:
		if input.Number <= 0 {
			return nil, fmt.Errorf("positive pull request number is required")
		}
		return s.getPRIntelligence(ctx, input.Owner, input.Repo, input.Number)
	case coordStatusTool:
		return s.getCoordStatus(ctx, input.Owner, input.Repo)
	}
	if strings.TrimSpace(input.Ref) == "" || input.Ref == "." || input.Ref == ".." {
		return nil, fmt.Errorf("valid ref is required")
	}
	base := repoAPIPath(input.Owner, input.Repo)
	ref := url.PathEscape(input.Ref)
	if name == "orchard_semantic_search" {
		if strings.TrimSpace(input.Query) == "" {
			return nil, fmt.Errorf("query is required")
		}
		params := url.Values{"q": {input.Query}}
		for key, value := range map[string]string{"lang": input.Lang, "file": input.File, "kind": input.Kind} {
			if value != "" {
				params.Set(key, value)
			}
		}
		if input.Top != nil {
			params.Set("top", strconv.Itoa(*input.Top))
		}
		if input.Hybrid != nil {
			params.Set("hybrid", strconv.FormatBool(*input.Hybrid))
		}
		return s.requestCodeIntel(ctx, http.MethodGet, base+"/semantic/"+ref+"?"+params.Encode(), nil)
	}

	body := struct {
		Query        string   `json:"query,omitempty"`
		FocusSymbols []string `json:"focus_symbols,omitempty"`
		BudgetTokens int      `json:"budget_tokens,omitempty"`
		Semantic     *bool    `json:"semantic,omitempty"`
	}{input.Query, input.FocusSymbols, input.BudgetTokens, input.Semantic}
	if strings.TrimSpace(input.Query) == "" && len(input.FocusSymbols) == 0 {
		return nil, fmt.Errorf("query or focus_symbols is required")
	}
	payload, err = json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return s.requestCodeIntel(ctx, http.MethodPost, base+"/context/"+ref, payload)
}
