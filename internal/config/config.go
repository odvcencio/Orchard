package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	Storage  StorageConfig  `yaml:"storage"`
	Auth     AuthConfig     `yaml:"auth"`
	Tenancy  TenancyConfig  `yaml:"tenancy"`
	Launch   LaunchConfig   `yaml:"launch"`
	Billing  BillingConfig  `yaml:"-"`
}

type ServerConfig struct {
	Host               string   `yaml:"host"`
	Port               int      `yaml:"port"`
	SSHHost            string   `yaml:"ssh_host"`
	SSHPort            int      `yaml:"ssh_port"`
	SSHHostKeyPath     string   `yaml:"ssh_host_key_path"`
	SSHAdvertisedHost  string   `yaml:"ssh_advertised_host"`
	SSHAdvertisedPort  int      `yaml:"ssh_advertised_port"`
	SSHUser            string   `yaml:"ssh_user"`
	TLSCertPath        string   `yaml:"tls_cert_path"`
	TLSKeyPath         string   `yaml:"tls_key_path"`
	TrustedProxies     []string `yaml:"trusted_proxies"`
	CORSAllowedOrigins []string `yaml:"cors_allowed_origins"`
}

type DatabaseConfig struct {
	Driver string `yaml:"driver"` // "sqlite" or "postgres"
	DSN    string `yaml:"dsn"`    // file path for sqlite, connection string for postgres

	// Connection pool settings (postgres only).
	MaxConns        int           `yaml:"max_conns"`
	MinConns        int           `yaml:"min_conns"`
	MaxConnLifetime time.Duration `yaml:"max_conn_lifetime"`
	MaxConnIdleTime time.Duration `yaml:"max_conn_idle_time"`
}

type StorageConfig struct {
	Path string `yaml:"path"` // local filesystem path for repos
}

type AuthConfig struct {
	JWTSecret     string `yaml:"jwt_secret"`
	TokenDuration string `yaml:"token_duration"` // e.g. "24h"
}

type TenancyConfig struct {
	Enabled         bool   `yaml:"enabled"`
	Header          string `yaml:"header"`
	DefaultTenantID string `yaml:"default_tenant_id"`
}

type LaunchConfig struct {
	HostedMode              bool     `yaml:"hosted_mode"`
	RestrictToPublicRepos   bool     `yaml:"restrict_to_public_repos"`
	MaxPublicReposPerUser   int      `yaml:"max_public_repos_per_user"`
	RequirePrivateRepoPlan  bool     `yaml:"require_private_repo_plan"`
	MaxPrivateReposPerUser  int      `yaml:"max_private_repos_per_user"`
	PrivateRepoAllowedUsers []string `yaml:"private_repo_allowed_users"`
	ReleaseAllowedUsers     []string `yaml:"release_allowed_users"`
}

type BillingConfig struct {
	PolarProductIDs        []string
	PolarProProductIDs     []string
	PolarTeamProductIDs    []string
	EnforceProEntitlements bool
	ProUpgradeURL          string
	FreeSemanticDailyLimit int
	FreeContextDailyLimit  int
}

func defaultBillingConfig() BillingConfig {
	return BillingConfig{FreeSemanticDailyLimit: 100, FreeContextDailyLimit: 50}
}

// BillingFromEnv loads the billing settings shared by config loading and the API.
func BillingFromEnv() BillingConfig {
	cfg := defaultBillingConfig()
	cfg.PolarProductIDs = parseCSV(os.Getenv("ORCHARD_POLAR_PRODUCT_IDS"))
	cfg.PolarProProductIDs = parseCSV(os.Getenv("ORCHARD_POLAR_PRO_PRODUCT_IDS"))
	cfg.PolarTeamProductIDs = parseCSV(os.Getenv("ORCHARD_POLAR_TEAM_PRODUCT_IDS"))
	cfg.EnforceProEntitlements, _ = strconv.ParseBool(strings.TrimSpace(os.Getenv("ORCHARD_ENFORCE_PRO_ENTITLEMENTS")))
	cfg.ProUpgradeURL = strings.TrimSpace(os.Getenv("ORCHARD_PRO_UPGRADE_URL"))
	if limit, err := strconv.Atoi(strings.TrimSpace(os.Getenv("ORCHARD_FREE_SEMANTIC_DAILY_LIMIT"))); err == nil && limit >= 0 {
		cfg.FreeSemanticDailyLimit = limit
	}
	if limit, err := strconv.Atoi(strings.TrimSpace(os.Getenv("ORCHARD_FREE_CONTEXT_DAILY_LIMIT"))); err == nil && limit >= 0 {
		cfg.FreeContextDailyLimit = limit
	}
	return cfg
}

func (c *Config) Addr() string {
	return fmt.Sprintf("%s:%d", c.Server.Host, c.Server.Port)
}

func (c *Config) SSHAddr() string {
	return fmt.Sprintf("%s:%d", c.Server.SSHHost, c.Server.SSHPort)
}

var forbiddenJWTSecrets = map[string]struct{}{
	"change-me-in-production":             {},
	"dev-jwt-secret-change-this":          {},
	"replace-with-a-strong-random-secret": {},
	"replace-with-random-secret":          {},
}

func (c *Config) ValidateServe() error {
	if c == nil {
		return fmt.Errorf("config is required")
	}
	trimmedSecret := strings.TrimSpace(c.Auth.JWTSecret)
	if trimmedSecret == "" {
		return fmt.Errorf("ORCHARD_JWT_SECRET must be set to a strong random value (generate with: openssl rand -hex 32)")
	}
	if _, forbidden := forbiddenJWTSecrets[strings.ToLower(trimmedSecret)]; forbidden {
		return fmt.Errorf("ORCHARD_JWT_SECRET must be set to a non-default value (generate with: openssl rand -hex 32)")
	}
	if len(trimmedSecret) < 16 {
		return fmt.Errorf("ORCHARD_JWT_SECRET must be at least 16 characters (current length: %d)", len(trimmedSecret))
	}
	if c.Storage.Path == "" {
		return fmt.Errorf("storage.path must be configured")
	}
	if c.Server.SSHPort > 0 && strings.TrimSpace(c.Server.SSHHostKeyPath) == "" {
		return fmt.Errorf("server.ssh_host_key_path must be configured when SSH is enabled")
	}
	if (strings.TrimSpace(c.Server.TLSCertPath) == "") != (strings.TrimSpace(c.Server.TLSKeyPath) == "") {
		return fmt.Errorf("both server.tls_cert_path (ORCHARD_TLS_CERT) and server.tls_key_path (ORCHARD_TLS_KEY) must be configured together")
	}
	if c.Tenancy.Enabled && c.Database.Driver == "sqlite" {
		return fmt.Errorf("tenancy requires postgres; sqlite deployments are single-tenant only")
	}
	return nil
}

func Default() *Config {
	return &Config{
		Server: ServerConfig{
			Host:    "0.0.0.0",
			Port:    3000,
			SSHHost: "0.0.0.0",
			SSHUser: "git",
		},
		Database: DatabaseConfig{
			Driver: "sqlite",
			DSN:    "orchard.db",
		},
		Storage: StorageConfig{
			Path: "data/repos",
		},
		Auth: AuthConfig{
			JWTSecret:     "change-me-in-production",
			TokenDuration: "15m",
		},
		Tenancy: TenancyConfig{
			Enabled: false,
			Header:  "X-Orchard-Tenant-ID",
		},
		Launch: LaunchConfig{
			HostedMode:             false,
			RestrictToPublicRepos:  false,
			MaxPublicReposPerUser:  0,
			RequirePrivateRepoPlan: false,
			MaxPrivateReposPerUser: 0,
		},
		Billing: defaultBillingConfig(),
	}
}

func Load(path string) (*Config, error) {
	cfg := Default()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config: %w", err)
		}
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse config: %w", err)
		}
	}

	applyEnv(cfg)
	return cfg, nil
}

func applyEnv(cfg *Config) {
	cfg.Billing = BillingFromEnv()
	if v := os.Getenv("ORCHARD_HOST"); v != "" {
		cfg.Server.Host = v
	}
	if v := os.Getenv("ORCHARD_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			cfg.Server.Port = p
		}
	}
	if v := os.Getenv("ORCHARD_SSH_HOST"); v != "" {
		cfg.Server.SSHHost = v
	}
	if v := os.Getenv("ORCHARD_SSH_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			cfg.Server.SSHPort = p
		}
	}
	if v := os.Getenv("ORCHARD_SSH_HOST_KEY_PATH"); v != "" {
		cfg.Server.SSHHostKeyPath = strings.TrimSpace(v)
	}
	if v := os.Getenv("ORCHARD_SSH_ADVERTISED_HOST"); v != "" {
		cfg.Server.SSHAdvertisedHost = strings.TrimSpace(v)
	}
	if v := os.Getenv("ORCHARD_SSH_ADVERTISED_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			cfg.Server.SSHAdvertisedPort = p
		}
	}
	if v := os.Getenv("ORCHARD_SSH_USER"); v != "" {
		cfg.Server.SSHUser = strings.TrimSpace(v)
	}
	if v := os.Getenv("ORCHARD_TLS_CERT"); v != "" {
		cfg.Server.TLSCertPath = strings.TrimSpace(v)
	}
	if v := os.Getenv("ORCHARD_TLS_KEY"); v != "" {
		cfg.Server.TLSKeyPath = strings.TrimSpace(v)
	}
	if v := os.Getenv("ORCHARD_TRUSTED_PROXIES"); v != "" {
		cfg.Server.TrustedProxies = parseCSV(v)
	}
	if v := os.Getenv("ORCHARD_CORS_ALLOW_ORIGINS"); v != "" {
		cfg.Server.CORSAllowedOrigins = parseCSV(v)
	}
	if v := os.Getenv("ORCHARD_DB_DRIVER"); v != "" {
		cfg.Database.Driver = v
	}
	if v := os.Getenv("ORCHARD_DB_DSN"); v != "" {
		cfg.Database.DSN = v
	}
	if v := os.Getenv("ORCHARD_DB_MAX_CONNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Database.MaxConns = n
		}
	}
	if v := os.Getenv("ORCHARD_DB_MIN_CONNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.Database.MinConns = n
		}
	}
	if v := os.Getenv("ORCHARD_DB_MAX_CONN_LIFETIME"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			cfg.Database.MaxConnLifetime = d
		}
	}
	if v := os.Getenv("ORCHARD_DB_MAX_CONN_IDLE_TIME"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			cfg.Database.MaxConnIdleTime = d
		}
	}
	if v := os.Getenv("ORCHARD_STORAGE_PATH"); v != "" {
		cfg.Storage.Path = v
	}
	if v := os.Getenv("ORCHARD_JWT_SECRET"); v != "" {
		cfg.Auth.JWTSecret = v
	}
	if v := os.Getenv("ORCHARD_TOKEN_DURATION"); v != "" {
		cfg.Auth.TokenDuration = v
	}
	if v := os.Getenv("ORCHARD_ENABLE_TENANCY"); v != "" {
		if enabled, err := strconv.ParseBool(v); err == nil {
			cfg.Tenancy.Enabled = enabled
		}
	}
	if v := os.Getenv("ORCHARD_TENANCY_HEADER"); v != "" {
		cfg.Tenancy.Header = v
	}
	if v := os.Getenv("ORCHARD_DEFAULT_TENANT_ID"); v != "" {
		cfg.Tenancy.DefaultTenantID = strings.TrimSpace(v)
	}
	if v := strings.TrimSpace(os.Getenv("ORCHARD_MODE")); v != "" {
		switch strings.ToLower(v) {
		case "hosted", "cloud":
			cfg.Launch.HostedMode = true
		case "self-hosted", "selfhosted", "self_hosted", "local":
			cfg.Launch.HostedMode = false
		}
	}
	if v := os.Getenv("ORCHARD_HOSTED_MODE"); v != "" {
		if enabled, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			cfg.Launch.HostedMode = enabled
		}
	}
	if v := os.Getenv("ORCHARD_RESTRICT_TO_PUBLIC_REPOS"); v != "" {
		if enabled, err := strconv.ParseBool(v); err == nil {
			cfg.Launch.RestrictToPublicRepos = enabled
		}
	}
	if v := os.Getenv("ORCHARD_MAX_PUBLIC_REPOS_PER_USER"); v != "" {
		if value, err := strconv.Atoi(v); err == nil && value >= 0 {
			cfg.Launch.MaxPublicReposPerUser = value
		}
	}
	if v := os.Getenv("ORCHARD_REQUIRE_PRIVATE_REPO_PLAN"); v != "" {
		if enabled, err := strconv.ParseBool(v); err == nil {
			cfg.Launch.RequirePrivateRepoPlan = enabled
		}
	}
	if v := os.Getenv("ORCHARD_MAX_PRIVATE_REPOS_PER_USER"); v != "" {
		if value, err := strconv.Atoi(v); err == nil && value >= 0 {
			cfg.Launch.MaxPrivateReposPerUser = value
		}
	}
	if v := os.Getenv("ORCHARD_PRIVATE_REPO_ALLOWED_USERS"); v != "" {
		cfg.Launch.PrivateRepoAllowedUsers = parseCSV(v)
	}
	if v := os.Getenv("ORCHARD_RELEASE_ALLOWED_USERS"); v != "" {
		cfg.Launch.ReleaseAllowedUsers = parseCSV(v)
	}
}

func parseCSV(v string) []string {
	raw := strings.TrimSpace(v)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			continue
		}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
