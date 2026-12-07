package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/odvcencio/orchard/pkg/orchardmcp"
)

// Client provides the Orchard API location and credentials.
type Client = orchardmcp.Client

// NewClient loads credentials from environment variables or ~/.graftconfig.
func NewClient() (*Client, error) {
	return orchardmcp.NewClient()
}

var defaultCodeIntelHTTPClient = &http.Client{Timeout: 30 * time.Second}

func repoAPIPath(owner, repo string) string {
	return "/api/v1/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
}

func (s *Service) getPRIntelligence(ctx context.Context, owner, repo string, number int) (json.RawMessage, error) {
	return s.requestCodeIntel(ctx, http.MethodGet, repoAPIPath(owner, repo)+"/pulls/"+strconv.Itoa(number)+"/intelligence", nil)
}

func (s *Service) getCoordStatus(ctx context.Context, owner, repo string) (json.RawMessage, error) {
	return s.requestCodeIntel(ctx, http.MethodGet, repoAPIPath(owner, repo)+"/coord/status", nil)
}

func (s *Service) requestCodeIntel(ctx context.Context, method, path string, body []byte) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.client.BaseURL()+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token := s.client.Token(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Orchard request: %w", err)
	}
	defer resp.Body.Close()

	const maxResponse = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponse {
		return nil, fmt.Errorf("Orchard response exceeds %d bytes", maxResponse)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
			return nil, fmt.Errorf("Orchard %s: %s", resp.Status, failure.Error)
		}
		return nil, fmt.Errorf("Orchard %s", resp.Status)
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("Orchard returned invalid JSON")
	}
	return json.RawMessage(data), nil
}
