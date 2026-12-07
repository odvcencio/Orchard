package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	prIntelligenceTool = "orchard_pr_intelligence"
	coordStatusTool    = "orchard_coord_status"
	maxMCPMessageSize  = 10 << 20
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

// RunStdio runs the MCP server over stdin/stdout, automatically supporting both
// newline-delimited JSON (standard MCP stdio transport) and Content-Length
// framing (LSP-style framing) and replying in the same wire framing received.
func RunStdio(svc *Service, in io.Reader, out io.Writer, _ io.Writer) error {
	reader := bufio.NewReader(in)
	for {
		body, useContentLength, err := readMCPMessage(reader)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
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
		if useContentLength {
			if _, err := fmt.Fprintf(out, "Content-Length: %d\r\n\r\n%s", len(data), data); err != nil {
				return fmt.Errorf("write MCP response: %w", err)
			}
		} else {
			if _, err := fmt.Fprintf(out, "%s\n", data); err != nil {
				return fmt.Errorf("write MCP response: %w", err)
			}
		}
	}
}

func readLineBounded(reader *bufio.Reader, maxBytes int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(line)+len(chunk) > maxBytes {
			return nil, fmt.Errorf("MCP message exceeds %d byte limit", maxBytes)
		}
		line = append(line, chunk...)
		if err == bufio.ErrBufferFull {
			continue
		}
		return line, err
	}
}

func readMCPMessage(reader *bufio.Reader) ([]byte, bool, error) {
	for {
		line, err := readLineBounded(reader, maxMCPMessageSize)
		if err != nil {
			if errors.Is(err, io.EOF) && len(bytes.TrimSpace(line)) == 0 {
				return nil, false, io.EOF
			}
			if !errors.Is(err, io.EOF) {
				return nil, false, fmt.Errorf("read MCP message: %w", err)
			}
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			if errors.Is(err, io.EOF) {
				return nil, false, io.EOF
			}
			continue
		}
		if len(trimmed) > maxMCPMessageSize {
			return nil, false, fmt.Errorf("MCP message exceeds %d byte limit", maxMCPMessageSize)
		}
		// Standard MCP stdio transport: newline-delimited JSON-RPC object or batch.
		if trimmed[0] == '{' || trimmed[0] == '[' {
			return trimmed, false, nil
		}

		// Legacy Content-Length header framing.
		contentLength := -1
		parseHeader := func(rawLine string) error {
			colon := strings.IndexByte(rawLine, ':')
			if colon < 0 {
				return fmt.Errorf("read MCP headers: malformed header %q", rawLine)
			}
			key := strings.TrimSpace(rawLine[:colon])
			val := strings.TrimSpace(rawLine[colon+1:])
			if strings.EqualFold(key, "Content-Length") {
				size, convErr := strconv.Atoi(val)
				if convErr != nil || size <= 0 || size > maxMCPMessageSize {
					return fmt.Errorf("invalid MCP content length %q", val)
				}
				contentLength = size
			}
			return nil
		}
		if hdrErr := parseHeader(string(trimmed)); hdrErr != nil {
			return nil, true, hdrErr
		}
		for {
			hdrBytes, hdrReadErr := readLineBounded(reader, 16<<10)
			if hdrReadErr != nil {
				return nil, true, fmt.Errorf("read MCP headers: %w", hdrReadErr)
			}
			hdrTrimmed := strings.TrimSpace(string(hdrBytes))
			if hdrTrimmed == "" {
				break
			}
			if hdrErr := parseHeader(hdrTrimmed); hdrErr != nil {
				return nil, true, hdrErr
			}
		}
		if contentLength <= 0 {
			return nil, true, fmt.Errorf("invalid MCP content length \"\"")
		}
		body := make([]byte, contentLength)
		if _, readErr := io.ReadFull(reader, body); readErr != nil {
			return nil, true, fmt.Errorf("read MCP request: %w", readErr)
		}
		return body, true, nil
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
