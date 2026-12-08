package orchardmcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolCallResult struct {
	Content []toolContent  `json:"content,omitempty"`
	IsError bool           `json:"isError,omitempty"`
	Meta    map[string]any `json:"_meta,omitempty"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolsCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

type server struct {
	service *Service
	reader  *bufio.Reader
	writer  io.Writer
	log     io.Writer
	mu      sync.Mutex
}

// RunStdio runs the MCP server over stdin/stdout using JSON-RPC 2.0
// with Content-Length framing.
func RunStdio(svc *Service, in io.Reader, out io.Writer, log io.Writer) error {
	s := &server{
		service: svc,
		reader:  bufio.NewReader(in),
		writer:  out,
		log:     log,
	}
	return s.run()
}

func (s *server) run() error {
	for {
		msg, useContentLength, err := s.readMessage()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("read message: %w", err)
		}

		var req rpcRequest
		if err := json.Unmarshal(msg, &req); err != nil {
			s.writeResponse(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			}, useContentLength)
			continue
		}

		if req.Method == "exit" {
			return nil
		}

		if req.ID == nil || string(req.ID) == "null" {
			continue
		}

		result, rpcErr := s.handleRequest(req)
		resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
		if rpcErr != nil {
			resp.Error = rpcErr
		} else {
			resp.Result = result
		}
		s.writeResponse(resp, useContentLength)
	}
}

func (s *server) handleRequest(req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{
				"name":    "orchard",
				"version": "0.1.0",
			},
		}, nil

	case "shutdown":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{"tools": s.service.Tools()}, nil

	case "tools/call":
		var params toolsCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		started := time.Now()
		result, err := s.service.Call(context.Background(), params.Name, params.Arguments)
		ms := time.Since(started).Milliseconds()
		meta := map[string]any{
			"tool":        params.Name,
			"duration_ms": ms,
			"ok":          err == nil,
		}
		if err != nil {
			return toolCallResult{
				Content: []toolContent{{Type: "text", Text: err.Error()}},
				IsError: true,
				Meta:    meta,
			}, nil
		}
		data, err := json.Marshal(result)
		if err != nil {
			slog.Warn("mcp: marshal tool result", "error", err, "tool", params.Name)
			return toolCallResult{
				Content: []toolContent{{Type: "text", Text: fmt.Sprintf("internal error: failed to serialize result: %v", err)}},
				IsError: true,
				Meta:    meta,
			}, nil
		}
		return toolCallResult{
			Content: []toolContent{{Type: "text", Text: string(data)}},
			Meta:    meta,
		}, nil

	default:
		return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}
}

func readBoundedMCPLine(r *bufio.Reader, maxBytes int) (string, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > maxBytes {
			return "", fmt.Errorf("message exceeds %d byte limit", maxBytes)
		}
		buf = append(buf, chunk...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return string(buf), err
		}
		return string(buf), nil
	}
}

func (s *server) readMessage() ([]byte, bool, error) {
	const maxMessageSize = 10 << 20 // 10MB
	const maxHeaderLineSize = 64 << 10
	for {
		line, err := readBoundedMCPLine(s.reader, maxMessageSize)
		if err != nil && !(err == io.EOF && strings.TrimSpace(line) != "") {
			return nil, false, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			if err == io.EOF {
				return nil, false, io.EOF
			}
			continue
		}
		if line[0] == '{' || line[0] == '[' {
			return []byte(line), false, nil
		}
		if !strings.HasPrefix(strings.ToLower(line), "content-length:") {
			continue
		}
		sizeStr := strings.TrimSpace(line[len("content-length:"):])
		size, err := strconv.Atoi(sizeStr)
		if err != nil {
			return nil, true, fmt.Errorf("invalid content-length: %s", sizeStr)
		}
		// Read until blank line separator with bounded header line size.
		for {
			sep, err := readBoundedMCPLine(s.reader, maxHeaderLineSize)
			if err != nil {
				return nil, true, err
			}
			if strings.TrimSpace(sep) == "" {
				break
			}
		}
		if size <= 0 || size > maxMessageSize {
			return nil, true, fmt.Errorf("invalid message size: %d (max %d)", size, maxMessageSize)
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(s.reader, body); err != nil {
			return nil, true, err
		}
		return body, true, nil
	}
}

func (s *server) writeResponse(resp rpcResponse, useContentLength bool) {
	data, err := json.Marshal(resp)
	if err != nil {
		fmt.Fprintf(s.log, "marshal error: %v\n", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if useContentLength {
		fmt.Fprintf(s.writer, "Content-Length: %d\r\n\r\n%s", len(data), data)
		return
	}
	fmt.Fprintf(s.writer, "%s\n", data)
}
