package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/odvcencio/orchard/pkg/orchardmcp"
)

func TestMCPCodeIntelToolsOverStdio(t *testing.T) {
	svc := newCodeIntelTestService("test-token", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("missing bearer credentials")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /api/v1/repos/alice/repo/semantic/feature%2Fwork":
			params := r.URL.Query()
			for k, want := range map[string]string{
				"q": "parse & validate", "top": "7", "hybrid": "false", "lang": "go", "file": "src/a.go", "kind": "function_definition",
			} {
				if got := params.Get(k); got != want {
					t.Errorf("query parameter %s = %q, want %q", k, got, want)
				}
			}
			fmt.Fprint(w, `[{"name":"Parse"}]`)
		case "POST /api/v1/repos/alice/repo/context/feature%2Fwork":
			if r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("missing JSON content type")
			}
			var body struct {
				Query    string   `json:"query"`
				Focus    []string `json:"focus_symbols"`
				Budget   int      `json:"budget_tokens"`
				Semantic *bool    `json:"semantic"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.Query != "parser" || !slices.Equal(body.Focus, []string{"Parse"}) || body.Budget != 1200 ||
				body.Semantic == nil || *body.Semantic {
				t.Errorf("unexpected context body: %+v", body)
			}
			fmt.Fprint(w, `{"items":[{"name":"Parse"}],"budget_used":200}`)
		case "GET /api/v1/repos/alice/repo/pulls/7/intelligence":
			fmt.Fprint(w, `{"number":7,"changes":[]}`)
		case "GET /api/v1/repos/alice/repo/coord/status":
			fmt.Fprint(w, `{"agent_feeds":[],"integration_queue":[]}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	var in, out bytes.Buffer
	for _, data := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"orchard_semantic_search","arguments":{"owner":"alice","repo":"repo","ref":"feature/work","query":"parse & validate","top":7,"hybrid":false,"lang":"go","file":"src/a.go","kind":"function_definition"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"orchard_context_pack","arguments":{"owner":"alice","repo":"repo","ref":"feature/work","query":"parser","focus_symbols":["Parse"],"budget_tokens":1200,"semantic":false}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"orchard_pr_intelligence","arguments":{"owner":"alice","repo":"repo","number":7}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"orchard_coord_status","arguments":{"owner":"alice","repo":"repo"}}}`,
	} {
		fmt.Fprintf(&in, "Content-Length: %d\r\n\r\n%s", len(data), data)
	}
	if err := RunStdio(svc, &in, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(&out)
	var list struct {
		Result struct {
			Tools []Tool `json:"tools"`
		} `json:"result"`
	}
	readCodeIntelRPC(t, reader, &list)
	for _, want := range []string{"orchard_search_symbols", "orchard_semantic_search", "orchard_context_pack", "orchard_pr_intelligence", "orchard_coord_status"} {
		if !slices.ContainsFunc(list.Result.Tools, func(tool Tool) bool { return tool.Name == want }) {
			t.Fatalf("missing %s from tools/list", want)
		}
	}

	for id, want := range []string{
		`[{"name":"Parse"}]`, `{"items":[{"name":"Parse"}],"budget_used":200}`,
		`{"number":7,"changes":[]}`, `{"agent_feeds":[],"integration_queue":[]}`,
	} {
		var reply struct {
			ID     int `json:"id"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		readCodeIntelRPC(t, reader, &reply)
		if reply.ID != id+2 || reply.Result.IsError || len(reply.Result.Content) != 1 || reply.Result.Content[0].Text != want {
			t.Fatalf("unexpected tool response: %+v", reply)
		}
	}
}

func TestMCPCodeIntelToolReturnsAPIError(t *testing.T) {
	svc := newCodeIntelTestService("", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("hybrid") || r.URL.Query().Has("top") {
			t.Errorf("omitted options were forwarded: %s", r.URL.RawQuery)
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":"ref not found"}`)
	})
	args := map[string]any{"owner": "alice", "repo": "repo", "ref": "missing", "query": "parser"}
	_, err := svc.Call(t.Context(), "orchard_semantic_search", args)
	if err == nil || !strings.Contains(err.Error(), "404 Not Found: ref not found") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestMCPProToolsValidateArgumentsAndReturnAPIErrors(t *testing.T) {
	svc := newCodeIntelTestService("", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v1/repos/alice/repo/pulls/999/intelligence":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"pull request not found"}`)
		case "/api/v1/repos/alice/repo/coord/status":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":"forbidden"}`)
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
	})
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{prIntelligenceTool, map[string]any{"owner": "alice", "repo": "repo"}, "positive pull request number"},
		{prIntelligenceTool, map[string]any{"owner": "alice", "repo": "repo", "number": 1.5}, "invalid tool arguments"},
		{prIntelligenceTool, map[string]any{"owner": "alice", "repo": "repo", "number": 999}, "404 Not Found: pull request not found"},
		{coordStatusTool, map[string]any{"owner": "alice", "repo": "repo"}, "403 Forbidden: forbidden"},
		{coordStatusTool, map[string]any{"owner": "alice"}, "valid repo is required"},
	} {
		_, err := svc.Call(t.Context(), tc.tool, tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s(%v) = %v, want %q", tc.tool, tc.args, err, tc.want)
		}
	}
}

type codeIntelTestTransport http.HandlerFunc

func (transport codeIntelTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	w := httptest.NewRecorder()
	transport(w, r)
	return w.Result(), nil
}

func newCodeIntelTestService(token string, handler http.HandlerFunc) *Service {
	svc := NewService(orchardmcp.NewHTTPClient("http://orchard.test", token))
	svc.httpClient = &http.Client{Transport: codeIntelTestTransport(handler)}
	return svc
}

func readCodeIntelRPC(t *testing.T, reader *bufio.Reader, result any) {
	t.Helper()
	header, err := textproto.NewReader(reader).ReadMIMEHeader()
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(header.Get("Content-Length"))
	if err != nil || n <= 0 {
		t.Fatalf("invalid content length: %v", header)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(reader, data); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, result); err != nil {
		t.Fatal(err)
	}
}
