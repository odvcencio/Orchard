package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"time"
)

const (
	prIntelligenceTool = "orchard_pr_intelligence"
	coordStatusTool    = "orchard_coord_status"
)

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type toolReply struct {
	Content []map[string]string `json:"content"`
	IsError bool                `json:"isError,omitempty"`
	Meta    map[string]any      `json:"_meta"`
}

// RunStdio runs the MCP server using the Orchard CLI's Content-Length framing.
func RunStdio(svc *Service, in io.Reader, out io.Writer, _ io.Writer) error {
	reader := bufio.NewReader(in)
	headers := textproto.NewReader(reader)
	for {
		header, err := headers.ReadMIMEHeader()
		if errors.Is(err, io.EOF) && len(header) == 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read MCP headers: %w", err)
		}
		size, err := strconv.Atoi(header.Get("Content-Length"))
		const maxMessageSize = 10 << 20
		if err != nil || size <= 0 || size > maxMessageSize {
			return fmt.Errorf("invalid MCP content length %q", header.Get("Content-Length"))
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(reader, body); err != nil {
			return fmt.Errorf("read MCP request: %w", err)
		}
		response := rpcResponse{JSONRPC: "2.0"}
		var req rpcRequest
		if err := json.Unmarshal(body, &req); err != nil {
			response.Error = &rpcError{Code: -32700, Message: "parse error"}
		} else {
			if req.Method == "exit" {
				return nil
			}
			if len(req.ID) == 0 || string(req.ID) == "null" {
				continue
			}
			response.ID = req.ID
			response.Result, response.Error = svc.handleRequest(req)
		}
		data, err := json.Marshal(response)
		if err != nil {
			return fmt.Errorf("encode MCP response: %w", err)
		}
		if _, err := fmt.Fprintf(out, "Content-Length: %d\r\n\r\n%s", len(data), data); err != nil {
			return fmt.Errorf("write MCP response: %w", err)
		}
	}
}

func (s *Service) handleRequest(req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": "orchard", "version": "0.1.0"},
		}, nil
	case "shutdown":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.Tools()}, nil
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		started := time.Now()
		result, callErr := s.Call(context.Background(), params.Name, params.Arguments)
		var text string
		if callErr != nil {
			text = callErr.Error()
		} else if data, err := json.Marshal(result); err != nil {
			callErr = err
			text = "internal error: failed to serialize result"
		} else {
			text = string(data)
		}
		return toolReply{
			Content: []map[string]string{{"type": "text", "text": text}},
			IsError: callErr != nil,
			Meta: map[string]any{
				"tool": params.Name, "duration_ms": time.Since(started).Milliseconds(), "ok": callErr == nil,
			},
		}, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found: " + req.Method}
	}
}
