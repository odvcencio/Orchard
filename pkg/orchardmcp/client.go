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
	trimmed := strings.TrimRight(baseURL, "/")
	return &Client{
		baseURL: trimmed,
		token:   token,
		httpClient: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: strictMCPOriginRedirectPolicy(trimmed),
		},
	}, nil
}

// NewHTTPClient creates a Client with an explicit base URL and token.
func NewHTTPClient(baseURL, token string) *Client {
	trimmed := strings.TrimRight(baseURL, "/")
	return &Client{
		baseURL: trimmed,
		token:   token,
		httpClient: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: strictMCPOriginRedirectPolicy(trimmed),
		},
	}
}

func strictMCPOriginRedirectPolicy(baseURL string) func(req *http.Request, via []*http.Request) error {
	wantOrigin := normalizeOrigin(baseURL)
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		if req.URL == nil || (!strings.EqualFold(req.URL.Scheme, "http") && !strings.EqualFold(req.URL.Scheme, "https")) {
			return fmt.Errorf("redirect to disallowed scheme")
		}
		prev := via[len(via)-1]
		if prev.URL != nil && strings.EqualFold(prev.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return fmt.Errorf("refusing HTTPS to HTTP redirect")
		}
		if normalizeOrigin(req.URL.String()) != wantOrigin {
			req.Header.Del("Authorization")
			req.Header.Del("Proxy-Authorization")
			req.Header.Del("Cookie")
		}
		return nil
	}
}

// graftConfig mirrors the relevant fields of ~/.graftconfig, supporting both
// Graft's canonical snake_case schema and legacy PascalCase keys.
type graftConfig struct {
	OrchardURL            string                    `json:"orchard_url"`
	Token                 string                    `json:"token"`
	OrchardProfiles       map[string]orchardProfile `json:"orchard_profiles"`
	LegacyOrchardURL      string                    `json:"OrchardURL"`
	LegacyToken           string                    `json:"Token"`
	LegacyOrchardProfiles map[string]orchardProfile `json:"OrchardProfiles"`
}

type orchardProfile struct {
	Token       string `json:"token"`
	LegacyToken string `json:"Token"`
}

func (p orchardProfile) effectiveToken() string {
	if strings.TrimSpace(p.Token) != "" {
		return strings.TrimSpace(p.Token)
	}
	return strings.TrimSpace(p.LegacyToken)
}

func (c *graftConfig) effectiveOrchardURL() string {
	if strings.TrimSpace(c.OrchardURL) != "" {
		return strings.TrimSpace(c.OrchardURL)
	}
	return strings.TrimSpace(c.LegacyOrchardURL)
}

func (c *graftConfig) effectiveToken() string {
	if strings.TrimSpace(c.Token) != "" {
		return strings.TrimSpace(c.Token)
	}
	return strings.TrimSpace(c.LegacyToken)
}

func (c *graftConfig) lookupProfileToken(targetOrigin string) string {
	for _, profiles := range []map[string]orchardProfile{c.OrchardProfiles, c.LegacyOrchardProfiles} {
		for hostKey, prof := range profiles {
			if normalizeOrigin(hostKey) == targetOrigin {
				if tok := prof.effectiveToken(); tok != "" {
					return tok
				}
			}
		}
	}
	return ""
}

func resolveAuth() (string, string, error) {
	baseURL := strings.TrimSpace(os.Getenv("ORCHARD_URL"))
	token := strings.TrimSpace(os.Getenv("ORCHARD_TOKEN"))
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

	cfgURL := cfg.effectiveOrchardURL()
	if baseURL == "" {
		baseURL = cfgURL
		if baseURL == "" {
			return "", "", fmt.Errorf("no Orchard URL configured; set ORCHARD_URL or run 'graft auth setup'")
		}
	}
	if token == "" {
		targetOrigin := normalizeOrigin(baseURL)
		// Check origin-bound profile first; only fall back to top-level token
		// when ~/.graftconfig's orchard_url matches the exact target origin.
		if profTok := cfg.lookupProfileToken(targetOrigin); profTok != "" {
			token = profTok
		} else if cfgURL != "" && normalizeOrigin(cfgURL) == targetOrigin {
			token = cfg.effectiveToken()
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

func normalizeOrigin(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return ""
	}
	if !strings.Contains(u, "://") {
		u = "https://" + u
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" {
		return strings.ToLower(strings.TrimRight(u, "/"))
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + host + ":" + port
	}
	return scheme + "://" + host
}

func normalizeHost(rawURL string) string {
	return normalizeOrigin(rawURL)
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

	const maxMCPResponseBytes = 32 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if int64(len(body)) > maxMCPResponseBytes {
		return nil, fmt.Errorf("response exceeds %d byte limit", maxMCPResponseBytes)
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
