package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/odvcencio/graft/pkg/pqc"
	"github.com/odvcencio/orchard/internal/api"
	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/config"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/gitinterop"
	"github.com/odvcencio/orchard/internal/service"
	"golang.org/x/crypto/ssh"
)

var legacyTrustAllProxyCIDRs = []string{
	"0.0.0.0/0",
	"::/0",
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, `Usage: orchard <command>

Server commands:
  serve      Start the server
  migrate    Run database migrations
  mcp        Start MCP server (stdin/stdout)

Client commands:
  whoami     Show current user
  repos      List your repositories
  repo       Repository management (create)
  prs        List pull requests
  pr         Pull request management (create, merge, view)
  issues     List issues
  token      Agent token management (create, list, revoke)
`)
		os.Exit(1)
	}

	switch os.Args[1] {
	case "serve":
		cmdServe(os.Args[2:])
	case "migrate":
		cmdMigrate(os.Args[2:])
	case "mcp":
		cmdMCP(os.Args[2:])
	case "whoami":
		cmdWhoami(os.Args[2:])
	case "repos":
		cmdRepos(os.Args[2:])
	case "repo":
		cmdRepo(os.Args[2:])
	case "prs":
		cmdPRs(os.Args[2:])
	case "pr":
		cmdPR(os.Args[2:])
	case "issues":
		cmdIssues(os.Args[2:])
	case "token":
		cmdToken(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		os.Exit(1)
	}
}

func cmdServe(args []string) {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	configPath := fs.String("config", "", "path to config file")
	fs.Parse(args)

	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("load config", "error", err)
		os.Exit(1)
	}
	if err := validateServeConfig(cfg); err != nil {
		slog.Error("invalid config", "error", err)
		os.Exit(1)
	}

	traceShutdown, err := initTracing(context.Background())
	if err != nil {
		slog.Error("init tracing", "error", err)
		os.Exit(1)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := traceShutdown(ctx); err != nil {
			slog.Error("shutdown tracing", "error", err)
		}
	}()

	db, err := openDB(cfg)
	if err != nil {
		slog.Error("open database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	// Auto-migrate on startup
	if err := db.Migrate(context.Background()); err != nil {
		slog.Error("migrate", "error", err)
		os.Exit(1)
	}

	dur, err := time.ParseDuration(cfg.Auth.TokenDuration)
	if err != nil {
		dur = 15 * time.Minute
	}
	authSvc := auth.NewService(cfg.Auth.JWTSecret, dur)
	repoSvc := service.NewRepoService(db, cfg.Storage.Path)
	configuredBaseURL := strings.TrimSpace(os.Getenv("ORCHARD_BASE_URL"))
	defaultBaseURL := fmt.Sprintf("http://localhost:%d", cfg.Server.Port)
	if cfg.Launch.HostedMode {
		defaultBaseURL = "https://orchard.m31labs.dev"
	}
	tlsEnabled := strings.TrimSpace(cfg.Server.TLSCertPath) != "" && strings.TrimSpace(cfg.Server.TLSKeyPath) != ""
	serverOpts := api.ServerOptions{
		EnableAsyncIndexing:      envBoolDefault("ORCHARD_ENABLE_ASYNC_INDEXING", true),
		IndexWorkerCount:         envInt("ORCHARD_INDEX_WORKER_COUNT", 2),
		IndexWorkerPoll:          envDuration("ORCHARD_INDEX_WORKER_POLL_INTERVAL", 250*time.Millisecond),
		EnableAdminHealth:        envBool("ORCHARD_ENABLE_ADMIN_HEALTH"),
		EnablePprof:              envBool("ORCHARD_ENABLE_PPROF"),
		AdminAllowedCIDRs:        parseAdminCIDRs("ORCHARD_ADMIN_ALLOWED_CIDRS"),
		CORSAllowedOrigins:       cfg.Server.CORSAllowedOrigins,
		TrustedProxyCIDRs:        trustedProxyCIDRs(cfg),
		EnableTenantContext:      cfg.Tenancy.Enabled,
		TenantHeader:             cfg.Tenancy.Header,
		DefaultTenantID:          cfg.Tenancy.DefaultTenantID,
		HostedMode:               cfg.Launch.HostedMode,
		RestrictToPublic:         cfg.Launch.RestrictToPublicRepos,
		MaxPublicRepos:           cfg.Launch.MaxPublicReposPerUser,
		RequirePrivatePlan:       cfg.Launch.RequirePrivateRepoPlan,
		MaxPrivateRepos:          cfg.Launch.MaxPrivateReposPerUser,
		PrivateRepoAllowed:       cfg.Launch.PrivateRepoAllowedUsers,
		ReleaseAllowed:           cfg.Launch.ReleaseAllowedUsers,
		RequireVerifiedEmail:     envBool("ORCHARD_REQUIRE_VERIFIED_EMAIL"),
		RequirePasskeyEnrollment: envBool("ORCHARD_REQUIRE_PASSKEY_ENROLLMENT"),
		EnableOrganizations:      envBool("ORCHARD_ENABLE_ORGANIZATIONS"),
		BootstrapSSHToken:        strings.TrimSpace(os.Getenv("ORCHARD_BOOTSTRAP_SSH_TOKEN")),
		PolarWebhookSecret:       strings.TrimSpace(os.Getenv("ORCHARD_POLAR_WEBHOOK_SECRET")),
		PolarProductIDs:          parseCSVEnv("ORCHARD_POLAR_PRIVATE_REPO_PRODUCT_IDS"),
		ResendAPIKey:             envStringDefault("ORCHARD_RESEND_API_KEY", os.Getenv("RESEND_API_KEY")),
		EmailFromAddress:         os.Getenv("ORCHARD_EMAIL_FROM"),
		MirrorEncryptionKey:      envStringDefault("ORCHARD_MIRROR_ENCRYPTION_KEY", cfg.Auth.JWTSecret),
		AllowPrivateOutbound:     envBool("ORCHARD_ALLOW_PRIVATE_OUTBOUND"),
		BaseURL:                  envStringDefault("ORCHARD_BASE_URL", defaultBaseURL),
		GitSSHEnabled:            cfg.Server.SSHPort > 0,
		GitSSHAdvertisedHost:     gitSSHAdvertisedHost(cfg, configuredBaseURL),
		GitSSHAdvertisedPort:     gitSSHAdvertisedPort(cfg),
		GitSSHUser:               gitSSHUser(cfg),
		TLSEnabled:               tlsEnabled,
	}
	server := api.NewServerWithOptions(db, authSvc, repoSvc, serverOpts)
	workerCtx, workerCancel := context.WithCancel(context.Background())
	defer workerCancel()
	if err := server.StartBackgroundWorkers(workerCtx); err != nil {
		slog.Error("start background workers", "error", err)
		os.Exit(1)
	}
	defer server.StopBackgroundWorkersNow()

	httpServer := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           server,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	if tlsEnabled {
		httpServer.TLSConfig = pqc.NewTLSConfig()
	}

	var sshServer *gitinterop.SSHServer
	if cfg.Server.SSHPort > 0 {
		signer, err := loadOrCreateSSHHostSigner(cfg.Server.SSHHostKeyPath)
		if err != nil {
			slog.Error("load ssh host key", "error", err)
			os.Exit(1)
		}
		sshServer, err = server.NewGitSSHServer([]ssh.Signer{signer})
		if err != nil {
			slog.Error("init ssh server", "error", err)
			os.Exit(1)
		}
	}

	// Graceful shutdown
	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(done)

	go func() {
		if tlsEnabled {
			slog.Info("orchard listening with post-quantum TLS 1.3", "addr", cfg.Addr(), "pqc_kem", "X25519MLKEM768")
			if err := httpServer.ListenAndServeTLS(cfg.Server.TLSCertPath, cfg.Server.TLSKeyPath); err != http.ErrServerClosed {
				slog.Error("listen tls", "error", err)
				os.Exit(1)
			}
			return
		}
		slog.Info("orchard listening", "addr", cfg.Addr())
		if err := httpServer.ListenAndServe(); err != http.ErrServerClosed {
			slog.Error("listen", "error", err)
			os.Exit(1)
		}
	}()
	if sshServer != nil {
		go func() {
			slog.Info("orchard ssh listening", "addr", cfg.SSHAddr())
			if err := sshServer.ListenAndServe(cfg.SSHAddr()); err != nil {
				slog.Error("ssh listen", "error", err)
				os.Exit(1)
			}
		}()
	}

	<-done
	slog.Info("shutting down")
	workerCancel()
	server.StopBackgroundWorkersNow()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if sshServer != nil {
		_ = sshServer.Close()
	}
	httpServer.Shutdown(ctx)
}

func cmdMigrate(args []string) {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	fs := flag.NewFlagSet("migrate", flag.ExitOnError)
	configPath := fs.String("config", "", "path to config file")
	fs.Parse(args)

	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("load config", "error", err)
		os.Exit(1)
	}

	db, err := openDB(cfg)
	if err != nil {
		slog.Error("open database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.Migrate(context.Background()); err != nil {
		slog.Error("migrate", "error", err)
		os.Exit(1)
	}
	slog.Info("migrations complete")
}

func openDB(cfg *config.Config) (database.DB, error) {
	switch cfg.Database.Driver {
	case "sqlite":
		return database.OpenSQLite(cfg.Database.DSN)
	case "postgres":
		pool := database.PoolConfig{
			MaxConns:        cfg.Database.MaxConns,
			MinConns:        cfg.Database.MinConns,
			MaxConnLifetime: cfg.Database.MaxConnLifetime,
			MaxConnIdleTime: cfg.Database.MaxConnIdleTime,
		}
		return database.OpenPostgres(cfg.Database.DSN, pool)
	default:
		return nil, fmt.Errorf("unsupported database driver: %s", cfg.Database.Driver)
	}
}

func validateServeConfig(cfg *config.Config) error {
	if cfg == nil {
		return fmt.Errorf("config is required")
	}
	return cfg.ValidateServe()
}

func parseAdminCIDRs(name string) []string {
	return parseCSVEnv(name)
}

func trustedProxyCIDRs(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	cidrs := append([]string(nil), cfg.Server.TrustedProxies...)
	if len(cidrs) > 0 {
		return cidrs
	}
	if envBool("ORCHARD_TRUST_PROXY") {
		return append(cidrs, legacyTrustAllProxyCIDRs...)
	}
	return cidrs
}

func parseCSVEnv(name string) []string {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}

func gitSSHAdvertisedHost(cfg *config.Config, baseURL string) string {
	if cfg != nil && strings.TrimSpace(cfg.Server.SSHAdvertisedHost) != "" {
		return strings.TrimSpace(cfg.Server.SSHAdvertisedHost)
	}
	if parsed, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	if cfg != nil {
		host := strings.TrimSpace(cfg.Server.Host)
		switch host {
		case "", "0.0.0.0", "::":
			return ""
		default:
			return host
		}
	}
	return ""
}

func gitSSHAdvertisedPort(cfg *config.Config) int {
	if cfg != nil && cfg.Server.SSHAdvertisedPort > 0 {
		return cfg.Server.SSHAdvertisedPort
	}
	if cfg != nil && cfg.Server.SSHPort > 0 {
		return cfg.Server.SSHPort
	}
	return 22
}

func gitSSHUser(cfg *config.Config) string {
	if cfg != nil && strings.TrimSpace(cfg.Server.SSHUser) != "" {
		return strings.TrimSpace(cfg.Server.SSHUser)
	}
	return "git"
}

func loadOrCreateSSHHostSigner(path string) (ssh.Signer, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return ssh.ParsePrivateKey(data)
	}
	if !os.IsNotExist(err) {
		return nil, err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	block := &pem.Block{Type: "PRIVATE KEY", Bytes: der}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(priv)
}

func envInt(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func envDuration(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func envStringDefault(name, fallback string) string {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	return raw
}
