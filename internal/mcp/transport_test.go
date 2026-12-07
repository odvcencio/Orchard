package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestRunStdioSupportsNDJSONAndContentLength(t *testing.T) {
	svc := NewService(nil)

	// 1. Standard MCP NDJSON stdio transport.
	ndjsonIn := strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}` + "\n",
	)
	var ndjsonOut bytes.Buffer
	if err := RunStdio(svc, ndjsonIn, &ndjsonOut, nil); err != nil {
		t.Fatalf("RunStdio NDJSON: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(ndjsonOut.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 NDJSON response lines, got %d: %q", len(lines), ndjsonOut.String())
	}
	var listResp struct {
		Result struct {
			Tools []Tool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("decode NDJSON tools/list response: %v", err)
	}
	if len(listResp.Result.Tools) != 36 {
		t.Fatalf("expected 36 unified MCP tools, got %d", len(listResp.Result.Tools))
	}
	toolNames := make(map[string]bool, len(listResp.Result.Tools))
	for _, tool := range listResp.Result.Tools {
		toolNames[tool.Name] = true
	}
	for _, want := range []string{"orchard_semantic_search", "orchard_context_pack", "orchard_pr_intelligence", "orchard_coord_status"} {
		if !toolNames[want] {
			t.Fatalf("missing expected unified MCP tool %q", want)
		}
	}

	// 2. Legacy Content-Length framed transport.
	body := `{"jsonrpc":"2.0","id":3,"method":"initialize","params":{}}`
	clIn := strings.NewReader(fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body))
	var clOut bytes.Buffer
	if err := RunStdio(svc, clIn, &clOut, nil); err != nil {
		t.Fatalf("RunStdio Content-Length: %v", err)
	}
	if !strings.HasPrefix(clOut.String(), "Content-Length: ") {
		t.Fatalf("expected Content-Length framed response, got %q", clOut.String())
	}
}
