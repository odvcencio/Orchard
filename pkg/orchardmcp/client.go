package orchardmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Client is an HTTP client for the Orchard API.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// BaseURL returns the configured API base URL.
func (c *Client) BaseURL() string { return c.baseURL }

// Token returns the configured auth token.
func (c *Client) Token() string { return c.token }

// NewClient creates a Client using credentials from environment variables
// or ~/.graftconfig.
func NewClient() (*Client, error) {
	baseURL, token, err := resolveAuth()
	if err != nil {
		return nil, err
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}, nil
}

// NewHTTPClient creates a Client with an explicit base URL and token.
func NewHTTPClient(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// graftConfig mirrors the relevant fields of ~/.graftconfig.
type graftConfig struct {
	OrchardURL      string                    `json:"OrchardURL"`
	Token           string                    `json:"Token"`
	OrchardProfiles map[string]orchardProfile `json:"OrchardProfiles"`
}

type orchardProfile struct {
	Token string `json:"Token"`
}

func resolveAuth() (string, string, error) {
	baseURL := os.Getenv("ORCHARD_URL")
	token := os.Getenv("ORCHARD_TOKEN")
	if baseURL != "" && token != "" {
		return baseURL, token, nil
	}

	cfg, err := loadGraftConfig()
	if err != nil {
		if baseURL == "" {
			return "", "", fmt.Errorf("ORCHARD_URL not set and cannot load ~/.graftconfig: %w", err)
		}
		return baseURL, token, nil
	}

	if baseURL == "" {
		baseURL = cfg.OrchardURL
		if baseURL == "" {
			return "", "", fmt.Errorf("no Orchard URL configured; set ORCHARD_URL or run 'graft auth setup'")
		}
	}
	if token == "" {
		// Check host-specific profiles first, fall back to top-level token.
		normalized := normalizeHost(baseURL)
		if p, ok := cfg.OrchardProfiles[normalized]; ok && p.Token != "" {
			token = p.Token
		} else if cfg.Token != "" {
			token = cfg.Token
		}
	}
	if token == "" {
		return "", "", fmt.Errorf("no auth token for %s; set ORCHARD_TOKEN or run 'graft auth setup'", baseURL)
	}
	return baseURL, token, nil
}

func loadGraftConfig() (*graftConfig, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(home, ".graftconfig"))
	if err != nil {
		return nil, err
	}
	var cfg graftConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func normalizeHost(rawURL string) string {
	u := strings.TrimRight(rawURL, "/")
	u = strings.ToLower(u)
	if !strings.Contains(u, "://") {
		u = "https://" + u
	}
	return u
}

func (c *Client) get(ctx context.Context, path string, params url.Values) (json.RawMessage, error) {
	u := c.baseURL + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	return c.do(req)
}

func (c *Client) post(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return c.withBody(ctx, http.MethodPost, path, body)
}

func (c *Client) patch(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return c.withBody(ctx, http.MethodPatch, path, body)
}

func (c *Client) del(ctx context.Context, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	_, err = c.do(req)
	return err
}

func (c *Client) withBody(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}

func (c *Client) do(req *http.Request) (json.RawMessage, error) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode == http.StatusNoContent {
		return json.RawMessage(`{"ok":true}`), nil
	}

	if resp.StatusCode >= 400 {
		var errResp struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("%s: %s", resp.Status, errResp.Error)
		}
		return nil, fmt.Errorf("%s: %s", resp.Status, string(body))
	}

	return json.RawMessage(body), nil
}
