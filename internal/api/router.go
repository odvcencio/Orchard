package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/email"
	"github.com/odvcencio/orchard/internal/gitinterop"
	"github.com/odvcencio/orchard/internal/graftprotocol"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/jobs"
	"github.com/odvcencio/orchard/internal/service"
	"github.com/odvcencio/orchard/pkg/grafthttp"
)

type Server struct {
	db                       database.DB
	authSvc                  *auth.Service
	repoSvc                  *service.RepoService
	browseSvc                *service.BrowseService
	releaseSvc               *service.ReleaseService
	highlightSvc             *service.HighlightService
	diffSvc                  *service.DiffService
	prSvc                    *service.PRService
	issueSvc                 *service.IssueService
	webhookSvc               *service.WebhookService
	webhookWorker            *service.WebhookWorker
	pushMirrorSvc            *service.PushMirrorService
	notifySvc                *service.NotificationService
	codeIntelSvc             *service.CodeIntelService
	lineageSvc               *service.EntityLineageService
	editSvc                  *service.EditService
	opJobStore               *service.OpJobStore
	indexQueue               *jobs.Queue
	indexWorker              *jobs.WorkerPool
	grammarRegistry          *service.GrammarRegistry
	asyncIndex               bool
	rateLimiter              *requestRateLimiter
	httpMetrics              *httpMetrics
	passkey                  *webauthn.WebAuthn
	oauthProviders           map[string]*oauthProviderConfig
	enableAdminHealth        bool
	enablePprof              bool
	corsAllowedOrigins       []string
	launchPolicy             launchPolicyEvaluator
	hostedMode               bool
	requireVerifiedEmail     bool
	requirePasskeyEnrollment bool
	enableOrganizations      bool
	bootstrapSSHToken        string
	polarWebhookSecret       string
	polarProductIDs          map[string]struct{}
	baseURL                  string
	emailSvc                 *email.Service
	magicLinkSink            func(email, token string)
	clientIPResolver         clientIPResolver
	tenantContext            tenantContextOptions
	adminRouteAccess         adminRouteAccess
	realtime                 *repoEventBroker
	maintenanceMu            sync.Mutex
	maintenanceCancel        context.CancelFunc
	maintenanceDone          chan struct{}
	maintenanceStarted       bool
	gitSSHEnabled            bool
	gitSSHAdvertisedHost     string
	gitSSHAdvertisedPort     int
	gitSSHUser               string
	tlsEnabled               bool
	mux                      *http.ServeMux
	handler                  http.Handler
}

type ServerOptions struct {
	EnableAsyncIndexing      bool
	IndexWorkerCount         int
	IndexWorkerPoll          time.Duration
	EnableAdminHealth        bool
	EnablePprof              bool
	AdminAllowedCIDRs        []string
	CORSAllowedOrigins       []string
	TrustedProxyCIDRs        []string
	EnableTenantContext      bool
	TenantHeader             string
	DefaultTenantID          string
	HostedMode               bool
	RestrictToPublic         bool
	MaxPublicRepos           int
	RequirePrivatePlan       bool
	MaxPrivateRepos          int
	PrivateRepoAllowed       []string
	ReleaseAllowed           []string
	RequireVerifiedEmail     bool
	RequirePasskeyEnrollment bool
	EnableOrganizations      bool
	BootstrapSSHToken        string
	PolarWebhookSecret       string
	PolarProductIDs          []string
	ResendAPIKey             string
	EmailFromAddress         string
	MagicLinkSink            func(email, token string)
	MirrorEncryptionKey      string
	AllowPrivateOutbound     bool
	BaseURL                  string
	GitSSHEnabled            bool
	GitSSHAdvertisedHost     string
	GitSSHAdvertisedPort     int
	GitSSHUser               string
	TLSEnabled               bool
}

type middlewareFunc func(http.Handler) http.Handler

func NewServer(db database.DB, authSvc *auth.Service, repoSvc *service.RepoService) *Server {
	return NewServerWithOptions(db, authSvc, repoSvc, ServerOptions{})
}

func NewServerWithOptions(db database.DB, authSvc *auth.Service, repoSvc *service.RepoService, opts ServerOptions) *Server {
	svcs := BuildServices(db, repoSvc, opts)
	httpMetrics := getDefaultHTTPMetrics()
	adminCIDRs := opts.AdminAllowedCIDRs
	if (opts.EnableAdminHealth || opts.EnablePprof) && len(adminCIDRs) == 0 {
		adminCIDRs = defaultAdminRouteCIDRs
	}
	clientIPResolver := newClientIPResolver(opts.TrustedProxyCIDRs)
	privateRepoAllowed := newUsernameSet(opts.PrivateRepoAllowed)
	releaseAllowed := newUsernameSet(opts.ReleaseAllowed)
	polarProductIDs := make(map[string]struct{}, len(opts.PolarProductIDs))
	for _, id := range opts.PolarProductIDs {
		id = strings.TrimSpace(strings.ToLower(id))
		if id == "" {
			continue
		}
		polarProductIDs[id] = struct{}{}
	}
	emailSvc := email.New(strings.TrimSpace(opts.ResendAPIKey), strings.TrimSpace(opts.EmailFromAddress))
	baseURL := strings.TrimSpace(opts.BaseURL)
	if baseURL == "" {
		if opts.HostedMode {
			baseURL = "https://orchard.m31labs.dev"
		} else {
			baseURL = "http://localhost:3000"
		}
	}
	if !opts.EnableAsyncIndexing {
		slog.Warn("sync indexing is deprecated and will be removed; set ORCHARD_ENABLE_ASYNC_INDEXING=true")
	}
	launchPolicy := newLaunchPolicy(db, launchPolicyConfig{
		HostedMode:               opts.HostedMode,
		RestrictPublicOnly:       opts.RestrictToPublic,
		MaxPublicRepos:           opts.MaxPublicRepos,
		RequirePrivatePlan:       opts.RequirePrivatePlan,
		MaxPrivateRepos:          opts.MaxPrivateRepos,
		PrivateRepoAllowed:       privateRepoAllowed,
		ReleaseAllowed:           releaseAllowed,
		RequireVerifiedEmail:     opts.RequireVerifiedEmail,
		RequirePasskeyEnrollment: opts.RequirePasskeyEnrollment,
	})
	s := &Server{
		db:                       db,
		authSvc:                  authSvc,
		repoSvc:                  svcs.Repo,
		browseSvc:                svcs.Browse,
		releaseSvc:               svcs.Release,
		highlightSvc:             svcs.Highlight,
		diffSvc:                  svcs.Diff,
		prSvc:                    svcs.PR,
		issueSvc:                 svcs.Issue,
		webhookSvc:               svcs.Webhook,
		webhookWorker:            svcs.WebhookWorker,
		pushMirrorSvc:            svcs.PushMirror,
		notifySvc:                svcs.Notify,
		codeIntelSvc:             svcs.CodeIntel,
		lineageSvc:               svcs.Lineage,
		editSvc:                  svcs.Edit,
		opJobStore:               svcs.OpJobs,
		indexQueue:               svcs.IndexQueue,
		grammarRegistry:          svcs.GrammarRegistry,
		asyncIndex:               opts.EnableAsyncIndexing,
		rateLimiter:              newRequestRateLimiter(),
		httpMetrics:              httpMetrics,
		passkey:                  initWebAuthn(),
		oauthProviders:           loadOAuthProvidersFromEnv(),
		enableAdminHealth:        opts.EnableAdminHealth,
		enablePprof:              opts.EnablePprof,
		corsAllowedOrigins:       append([]string(nil), opts.CORSAllowedOrigins...),
		launchPolicy:             launchPolicy,
		hostedMode:               opts.HostedMode,
		requireVerifiedEmail:     opts.RequireVerifiedEmail,
		requirePasskeyEnrollment: opts.RequirePasskeyEnrollment,
		enableOrganizations:      opts.EnableOrganizations,
		bootstrapSSHToken:        strings.TrimSpace(opts.BootstrapSSHToken),
		polarWebhookSecret:       strings.TrimSpace(opts.PolarWebhookSecret),
		polarProductIDs:          polarProductIDs,
		baseURL:                  baseURL,
		gitSSHEnabled:            opts.GitSSHEnabled,
		gitSSHAdvertisedHost:     strings.TrimSpace(opts.GitSSHAdvertisedHost),
		gitSSHAdvertisedPort:     opts.GitSSHAdvertisedPort,
		gitSSHUser:               strings.TrimSpace(opts.GitSSHUser),
		tlsEnabled:               opts.TLSEnabled,
		emailSvc:                 emailSvc,
		magicLinkSink:            opts.MagicLinkSink,
		clientIPResolver:         clientIPResolver,
		tenantContext:            newTenantContextOptions(opts.EnableTenantContext, opts.TenantHeader, opts.DefaultTenantID),
		adminRouteAccess:         newAdminRouteAccess(adminCIDRs, clientIPResolver),
		realtime:                 newRepoEventBroker(),
		mux:                      http.NewServeMux(),
	}
	if s.asyncIndex {
		s.indexWorker = s.newIndexWorker(opts.IndexWorkerCount, opts.IndexWorkerPoll)
	}
	s.routes()
	s.handler = s.buildHandler()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) handleOrganizationsDisabled(w http.ResponseWriter, r *http.Request) {
	jsonError(w, "organizations feature is disabled", http.StatusNotFound)
}

func (s *Server) buildHandler() http.Handler {
	// Build the full middleware chain once during server initialization.
	return chainMiddleware(
		s.mux,
		panicRecoveryMiddleware,
		requestTracingMiddleware,
		func(next http.Handler) http.Handler {
			return requestMetricsMiddleware(s.httpMetrics, next)
		},
		func(next http.Handler) http.Handler {
			return requestLoggingMiddleware(s.clientIPResolver, next)
		},
		func(next http.Handler) http.Handler {
			return corsMiddleware(s.corsAllowedOrigins, next)
		},
		s.securityHeadersMiddleware,
		s.csrfOriginMiddleware,
		func(next http.Handler) http.Handler {
			return requestRateLimitMiddleware(s.clientIPResolver, s.rateLimiter, next)
		},
		requestBodyLimitMiddleware,
		func(next http.Handler) http.Handler {
			return tenantContextMiddleware(s.tenantContext, s.clientIPResolver, next)
		},
		s.agentTokenMiddleware,
		auth.Middleware(s.authSvc),
		s.sessionAuthMiddleware,
	)
}

func chainMiddleware(base http.Handler, stack ...middlewareFunc) http.Handler {
	wrapped := base
	for i := len(stack) - 1; i >= 0; i-- {
		middleware := stack[i]
		if middleware == nil {
			continue
		}
		wrapped = middleware(wrapped)
	}
	return wrapped
}

func (s *Server) routes() {
	// Health check
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	})
	s.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := s.db.Ping(ctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"status":"degraded","error":` + strconv.Quote(err.Error()) + `}`))
			return
		}
		w.Write([]byte(`{"status":"ok"}`))
	})
	s.mux.Handle("GET /metrics", metricsHandler(nil))
	if s.enableAdminHealth {
		s.mux.Handle("GET /admin/health", s.adminRouteAccess.wrap(http.HandlerFunc(s.handleAdminHealth)))
	} else {
		s.mux.HandleFunc("GET /admin/health", http.NotFound)
	}
	if s.enablePprof {
		s.registerPprofRoutes()
	} else {
		s.mux.HandleFunc("/debug/pprof/", http.NotFound)
	}

	// Auth
	s.mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST /api/v1/auth/magic/request", s.handleRequestMagicLink)
	s.mux.HandleFunc("POST /api/v1/auth/magic/verify", s.handleVerifyMagicLink)
	s.mux.HandleFunc("POST /api/v1/auth/ssh/challenge", s.handleSSHChallenge)
	s.mux.HandleFunc("POST /api/v1/auth/ssh/verify", s.handleSSHVerify)
	s.mux.HandleFunc("POST /api/v1/auth/ssh/bootstrap/token", s.requireHumanAuth(s.handleCreateSSHBootstrapToken))
	s.mux.HandleFunc("POST /api/v1/auth/ssh/bootstrap", s.handleBootstrapSSH)
	s.mux.HandleFunc("POST /api/v1/auth/webauthn/register/begin", s.requireHumanAuth(s.handleBeginWebAuthnRegistration))
	s.mux.HandleFunc("POST /api/v1/auth/webauthn/register/finish", s.requireHumanAuth(s.handleFinishWebAuthnRegistration))
	s.mux.HandleFunc("POST /api/v1/auth/webauthn/login/begin", s.handleBeginWebAuthnLogin)
	s.mux.HandleFunc("POST /api/v1/auth/webauthn/login/finish", s.handleFinishWebAuthnLogin)
	s.mux.HandleFunc("GET /api/v1/auth/oauth/{provider}/start", s.handleOAuthStart)
	s.mux.HandleFunc("GET /api/v1/auth/oauth/{provider}/callback", s.handleOAuthCallback)
	s.mux.HandleFunc("GET /api/v1/auth/capabilities", s.handleAuthCapabilities)
	s.mux.HandleFunc("POST /api/v1/auth/refresh", s.requireHumanAuth(s.handleRefreshToken))
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.requireHumanAuth(s.handleLogout))
	s.mux.HandleFunc("POST /api/v1/billing/polar/webhook", s.handlePolarWebhook)
	s.mux.HandleFunc("POST /api/v1/interest-signups", s.handleCreateInterestSignup)
	s.mux.HandleFunc("GET /api/v1/admin/interest-signups", s.requireAuth(s.handleListInterestSignups))

	// Explore
	s.mux.HandleFunc("GET /api/v1/explore/repos", s.handleExploreRepos)

	// User
	s.mux.HandleFunc("GET /api/v1/security/pqc", s.handleGetPQCPosture)
	s.mux.HandleFunc("GET /api/v1/user", s.requireAuth(s.handleGetCurrentUser))
	s.mux.HandleFunc("PATCH /api/v1/user", s.requireHumanAuth(s.handleUpdateUser))
	s.mux.HandleFunc("GET /api/v1/user/ssh-keys", s.requireHumanAuth(s.handleListSSHKeys))
	s.mux.HandleFunc("POST /api/v1/user/ssh-keys", s.requireHumanAuth(s.handleCreateSSHKey))
	s.mux.HandleFunc("POST /api/v1/user/pqc-keys/generate", s.requireHumanAuth(s.handleGenerateUserPQCKey))
	s.mux.HandleFunc("DELETE /api/v1/user/ssh-keys/{id}", s.requireHumanAuth(s.handleDeleteSSHKey))
	s.mux.HandleFunc("GET /api/v1/user/passkeys", s.requireHumanAuth(s.handleListPasskeys))
	s.mux.HandleFunc("DELETE /api/v1/user/passkeys/{id}", s.requireHumanAuth(s.handleDeletePasskey))
	s.mux.HandleFunc("GET /api/v1/user/oauth", s.requireHumanAuth(s.handleListOAuthIdentities))
	s.mux.HandleFunc("DELETE /api/v1/user/oauth/{provider}", s.requireHumanAuth(s.handleDeleteOAuthIdentity))
	s.mux.HandleFunc("GET /api/v1/user/repo-policy", s.requireAuth(s.handleGetRepoCreationPolicy))
	s.mux.HandleFunc("GET /api/v1/user/starred", s.requireAuth(s.handleListUserStarredRepos))
	s.mux.HandleFunc("GET /api/v1/user/subscription", s.requireAuth(s.handleGetSubscription))
	s.mux.HandleFunc("GET /api/v1/billing/plans", s.handleGetBillingPlans)
	s.mux.HandleFunc("POST /api/v1/user/agent-tokens", s.requireHumanAuth(s.handleCreateAgentToken))
	s.mux.HandleFunc("GET /api/v1/user/agent-tokens", s.requireHumanAuth(s.handleListAgentTokens))
	s.mux.HandleFunc("DELETE /api/v1/user/agent-tokens/{id}", s.requireHumanAuth(s.handleRevokeAgentToken))
	s.mux.HandleFunc("GET /api/v1/notifications", s.requireAuth(s.handleListNotifications))
	s.mux.HandleFunc("GET /api/v1/notifications/unread-count", s.requireAuth(s.handleUnreadNotificationsCount))
	s.mux.HandleFunc("POST /api/v1/notifications/read-all", s.requireAuth(s.handleMarkAllNotificationsRead))
	s.mux.HandleFunc("POST /api/v1/notifications/{id}/read", s.requireAuth(s.handleMarkNotificationRead))

	// Public user profiles
	s.mux.HandleFunc("GET /api/v1/users/{username}/repos", s.handleListUserPublicRepos)

	// Repositories
	s.mux.HandleFunc("POST /api/v1/repos", s.requireAuth(s.handleCreateRepo))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}", s.handleGetRepo)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/events", s.handleRepoEvents)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/forks", s.requireAuth(s.handleForkRepo))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/forks", s.handleListRepoForks)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/actions/workflows", s.handleListRepoWorkflows)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/actions/workflows", s.requireAuth(s.handleCreateRepoWorkflow))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/actions/runs", s.handleListWorkflowRuns)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/actions/runs/{run_id}", s.handleGetWorkflowRun)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/actions/runs/{run_id}/log", s.handleGetWorkflowRunLog)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/actions/runs/{run_id}/artifacts/{artifact_id}", s.handleGetWorkflowRunArtifact)
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/actions/runs/{run_id}/log", s.handleUpdateWorkflowRunLogByRunnerToken)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/actions/runs/{run_id}/artifacts", s.handleUploadWorkflowRunArtifactByRunnerToken)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/actions/workflows/{workflow_id}/dispatch", s.requireAuth(s.handleDispatchRepoWorkflow))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/actions/runs/{run_id}/rerun", s.requireAuth(s.handleRerunWorkflowRun))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/runners/tokens", s.requireAuth(s.handleCreateRepoRunnerToken))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/runners/tokens", s.requireAuth(s.handleListRepoRunnerTokens))
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/runners/tokens/{id}", s.requireAuth(s.handleDeleteRepoRunnerToken))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/agent-tokens", s.requireAuth(s.handleListRepoAgentTokens))
	s.mux.HandleFunc("GET /api/v1/user/repos", s.requireAuth(s.handleListUserRepos))
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}", s.requireAuth(s.handleUpdateRepo))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/transfer", s.requireAuth(s.handleTransferRepo))
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/archive", s.requireAuth(s.handleArchiveRepo))
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/archive", s.requireAuth(s.handleUnarchiveRepo))
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}", s.requireAuth(s.handleDeleteRepo))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/collaborators", s.requireAuth(s.handleAddCollaborator))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/collaborators", s.handleListCollaborators)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/collaborators/{username}", s.requireAuth(s.handleRemoveCollaborator))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/team-access", s.handleListRepoTeamAccess)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/team-access", s.requireAuth(s.handleAddRepoTeamAccess))
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/team-access/{team}", s.requireAuth(s.handleRemoveRepoTeamAccess))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/stars", s.handleGetRepoStars)
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/star", s.requireAuth(s.handleStarRepo))
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/star", s.requireAuth(s.handleUnstarRepo))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/stargazers", s.handleListRepoStargazers)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/webhooks", s.requireAuth(s.handleCreateWebhook))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/webhooks", s.requireAuth(s.handleListWebhooks))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/webhooks/{id}", s.requireAuth(s.handleGetWebhook))
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/webhooks/{id}", s.requireAuth(s.handleDeleteWebhook))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/webhooks/{id}/deliveries", s.requireAuth(s.handleListWebhookDeliveries))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/webhooks/{id}/deliveries/{delivery_id}/redeliver", s.requireAuth(s.handleRedeliverWebhookDelivery))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/webhooks/{id}/ping", s.requireAuth(s.handlePingWebhook))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/mirrors", s.requireAuth(s.handleListPushMirrors))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/mirrors", s.requireAuth(s.handleCreatePushMirror))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/mirrors/{id}/sync", s.requireAuth(s.handleSyncPushMirror))
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/mirrors/{id}", s.requireAuth(s.handleDeletePushMirror))

	// Code browsing
	s.mux.HandleFunc("POST /api/v1/highlight", s.handleHighlightSnippet)
	s.mux.HandleFunc("POST /api/v1/highlight/batch", s.handleHighlightBatch)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/branches", s.handleListBranches)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/tags", s.handleListTags)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/releases", s.handleListReleases)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/release-assets", s.requireAuth(s.handleUploadReleaseAsset))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/release-assets/{id}", s.handleGetReleaseAsset)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/release-assets/{id}", s.requireAuth(s.handleDeleteReleaseAsset))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/tree/{ref}/{path...}", s.handleListTree)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/tree/{ref}", s.handleListTree)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/blob/{ref}/{path...}", s.handleGetBlob)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/commits/{ref}", s.handleListCommits)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/commit/{hash}", s.handleGetCommit)

	// Grammar discovery & bespoke highlighting
	s.mux.HandleFunc("GET /api/v1/grammars", s.handleListGrammars)
	s.mux.HandleFunc("POST /api/v1/grammars/preview", s.handlePreviewGrammar)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/grammar-status", s.handleGrammarStatus)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/grammar-rescan", s.requireAuth(s.handleGrammarRescan))

	// Entities & diff
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/entities/{ref}/{path...}", s.handleListEntities)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/entity-history/{ref}", s.handleEntityHistory)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/entity-log/{ref}", s.handleEntityLog)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/entity-blame/{ref}", s.handleEntityBlame)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/diff/{spec}", s.handleDiff)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/semver/{spec}", s.handleSemver)

	// Pull requests
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls", s.requireAuth(s.handleCreatePR))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls", s.handleListPRs)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}", s.handleGetPR)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/pulls/{number}", s.requireAuth(s.handleUpdatePR))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}/diff", s.handlePRDiff)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}/merge-preview", s.handleMergePreview)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}/merge-gate", s.handlePRMergeGate)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/merge", s.requireAuth(s.handleMergePR))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/comments", s.requireAuth(s.handleCreatePRComment))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}/comments", s.handleListPRComments)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/pulls/{number}/comments/{comment_id}", s.requireAuth(s.handleDeletePRComment))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/reviews", s.requireAuth(s.handleCreatePRReview))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/reviews/{review_id}/dismiss", s.requireAuth(s.handleDismissPRReview))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}/reviews", s.handleListPRReviews)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/checks", s.requireAuth(s.handleUpsertPRCheckRun))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/checks/runner", s.handleUpsertPRCheckRunByRunnerToken)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}/checks", s.handleListPRCheckRuns)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}/impact", s.handlePRImpact)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}/intelligence", s.handlePRIntelligence)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/coord/status", s.handleCoordStatus)

	// Issues
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/issues", s.requireAuth(s.handleCreateIssue))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/issues", s.handleListIssues)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/issues/{number}", s.handleGetIssue)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/issues/{number}", s.requireAuth(s.handleUpdateIssue))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/issues/{number}/comments", s.requireAuth(s.handleCreateIssueComment))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/issues/{number}/comments", s.handleListIssueComments)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/issues/{number}/comments/{comment_id}", s.requireAuth(s.handleDeleteIssueComment))

	// Branch protection
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/branch-protection/{branch...}", s.requireAuth(s.handleUpsertBranchProtection))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/branch-protection/{branch...}", s.handleGetBranchProtection)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/branch-protection/{branch...}", s.requireAuth(s.handleDeleteBranchProtection))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/protected-tags", s.handleListProtectedTagRules)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/protected-tags/{pattern...}", s.handleGetProtectedTagRule)
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/protected-tags/{pattern...}", s.requireAuth(s.handleUpsertProtectedTagRule))
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/protected-tags/{pattern...}", s.requireAuth(s.handleDeleteProtectedTagRule))

	// Code intelligence
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/index/status", s.handleGetIndexStatus)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/symbols/{ref}", s.handleSearchSymbols)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/semantic/{ref}", s.handleSemanticSearch)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/context/{ref}", s.handleContextPack)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/references/{ref}", s.handleFindReferences)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/callgraph/{ref}", s.handleCallGraph)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/impact/{ref}", s.handleImpactAnalysis)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/grep/diff/{spec}", s.handleGrepDiff)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/grep/replace/{ref}", s.handleGrepStructuralReplace)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/grep/{ref}", s.handleGrepStructural)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/entity/edit", s.requireAuth(s.handleEntityEdit))

	// Editor
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/commits", s.requireAuth(s.handleCreateCommit))
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/branches", s.requireAuth(s.handleCreateBranch))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/jobs/{job_id}", s.requireAuth(s.handleGetJob))
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/edit-context/{ref}/{path...}", s.handleGetEditContext)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/highlight", s.handleRepoHighlight)

	// Organizations (optional)
	if s.enableOrganizations {
		s.mux.HandleFunc("POST /api/v1/orgs", s.requireAuth(s.handleCreateOrg))
		s.mux.HandleFunc("GET /api/v1/orgs/{org}", s.handleGetOrg)
		s.mux.HandleFunc("DELETE /api/v1/orgs/{org}", s.requireAuth(s.handleDeleteOrg))
		s.mux.HandleFunc("GET /api/v1/orgs/{org}/members", s.handleListOrgMembers)
		s.mux.HandleFunc("POST /api/v1/orgs/{org}/members", s.requireAuth(s.handleAddOrgMember))
		s.mux.HandleFunc("DELETE /api/v1/orgs/{org}/members/{username}", s.requireAuth(s.handleRemoveOrgMember))
		s.mux.HandleFunc("GET /api/v1/orgs/{org}/teams", s.requireAuth(s.handleListOrgTeams))
		s.mux.HandleFunc("POST /api/v1/orgs/{org}/teams", s.requireAuth(s.handleCreateOrgTeam))
		s.mux.HandleFunc("DELETE /api/v1/orgs/{org}/teams/{team}", s.requireAuth(s.handleDeleteOrgTeam))
		s.mux.HandleFunc("POST /api/v1/orgs/{org}/teams/{team}/members", s.requireAuth(s.handleAddOrgTeamMember))
		s.mux.HandleFunc("DELETE /api/v1/orgs/{org}/teams/{team}/members/{username}", s.requireAuth(s.handleRemoveOrgTeamMember))
		s.mux.HandleFunc("GET /api/v1/orgs/{org}/repos", s.handleListOrgRepos)
		s.mux.HandleFunc("GET /api/v1/user/orgs", s.requireAuth(s.handleListUserOrgs))
	} else {
		s.mux.HandleFunc("POST /api/v1/orgs", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("GET /api/v1/orgs/{org}", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("DELETE /api/v1/orgs/{org}", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("GET /api/v1/orgs/{org}/members", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("POST /api/v1/orgs/{org}/members", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("DELETE /api/v1/orgs/{org}/members/{username}", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("GET /api/v1/orgs/{org}/teams", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("POST /api/v1/orgs/{org}/teams", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("DELETE /api/v1/orgs/{org}/teams/{team}", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("POST /api/v1/orgs/{org}/teams/{team}/members", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("DELETE /api/v1/orgs/{org}/teams/{team}/members/{username}", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("GET /api/v1/orgs/{org}/repos", s.handleOrganizationsDisabled)
		s.mux.HandleFunc("GET /api/v1/user/orgs", s.handleOrganizationsDisabled)
	}

	indexByRepoName := func(ctx context.Context, owner, repo string, commitHash object.Hash) error {
		repoModel, err := s.repoSvc.Get(ctx, owner, repo)
		if err != nil {
			return err
		}
		if s.asyncIndex {
			_, err := s.indexQueue.EnqueueCommitIndex(ctx, repoModel.ID, string(commitHash))
			return err
		}
		store, err := s.repoSvc.OpenStore(ctx, owner, repo)
		if err != nil {
			return err
		}
		if err := s.lineageSvc.IndexCommit(ctx, repoModel.ID, store, commitHash); err != nil {
			return err
		}
		return s.codeIntelSvc.EnsureCommitIndexed(ctx, repoModel.ID, store, owner+"/"+repo, commitHash)
	}

	indexByRepoID := func(ctx context.Context, repoID int64, store *gotstore.RepoStore, commitHash object.Hash) error {
		if s.asyncIndex {
			_, err := s.indexQueue.EnqueueCommitIndex(ctx, repoID, string(commitHash))
			return err
		}
		if err := s.lineageSvc.IndexCommit(ctx, repoID, store, commitHash); err != nil {
			return err
		}
		return s.codeIntelSvc.EnsureCommitIndexed(ctx, repoID, store, "", commitHash)
	}

	// Graft protocol
	gotProto := gotprotocol.NewHandler(func(owner, repo string) (*gotstore.RepoStore, error) {
		return s.repoSvc.OpenStore(context.Background(), owner, repo)
	}, s.authorizeProtocolRepoAccess, indexByRepoName)
	gotProto.SetStoreOpenerWithContext(s.repoSvc.OpenStore)
	gotProto.SetRefUpdateValidator(func(ctx context.Context, owner, repo, refName string, oldHash, newHash object.Hash) error {
		repoModel, err := s.repoSvc.Get(ctx, owner, repo)
		if err != nil {
			return err
		}
		return s.validateProtectedRefUpdate(ctx, repoModel.ID, refName, oldHash, newHash)
	})
	postGraftRefUpdate := func(ctx context.Context, owner, repo, refName string, newHash object.Hash) {
		if eventType, key, value := coordRefEvent(refName); eventType != "" {
			repoModel, err := s.repoSvc.Get(ctx, owner, repo)
			if err != nil {
				slog.Error("publish coordination update: resolve repo", "error", err, "owner", owner, "repo", repo)
				return
			}
			s.publishRepoEvent(repoModel.ID, eventType, map[string]any{
				key: value, "ref": "refs/" + strings.TrimPrefix(refName, "refs/"), "commit": string(newHash),
			})
			return
		}
		if strings.HasPrefix(refName, "tags/") {
			if repoModel, err := s.repoSvc.Get(ctx, owner, repo); err == nil {
				s.pushMirrorSvc.SyncRepoAsyncWithContext(ctx, repoModel.ID, owner, repo)
			}
			return
		}
		branch, ok := strings.CutPrefix(refName, "heads/")
		if !ok || branch == "" {
			return
		}
		repoModel, err := s.repoSvc.Get(ctx, owner, repo)
		if err != nil {
			slog.Error("dismiss stale reviews: resolve repo", "error", err, "owner", owner, "repo", repo)
			return
		}
		if err := s.prSvc.DismissStaleReviews(ctx, repoModel.ID, branch); err != nil {
			slog.Error("dismiss stale reviews", "error", err, "repo_id", repoModel.ID, "branch", branch)
		}
		var pusherUsername string
		var pusherUserID int64
		if claims := auth.GetClaims(ctx); claims != nil {
			pusherUsername = claims.Username
			pusherUserID = claims.UserID
		}
		refs := []service.PushRefUpdate{{Name: refName, New: string(newHash)}}
		s.runWebhookAsync(ctx, "emit push webhook event", []any{"repo_id", repoModel.ID, "ref", refName}, func(taskCtx context.Context) error {
			return s.webhookSvc.EmitPushEvent(taskCtx, repoModel.ID, owner, repo, pusherUsername, pusherUserID, refs)
		})
		// Scan for grammar extensions asynchronously.
		scanBaseCtx := context.Background()
		if tenantID, ok := database.TenantIDFromContext(ctx); ok {
			scanBaseCtx = database.WithTenantID(scanBaseCtx, tenantID)
		}
		go func() {
			if s.grammarRegistry != nil {
				scanCtx, scanCancel := context.WithTimeout(scanBaseCtx, 30*time.Second)
				defer scanCancel()
				s.grammarRegistry.ScanRepo(scanCtx, owner, repo, branch)
			}
		}()
		s.pushMirrorSvc.SyncRepoAsyncWithContext(ctx, repoModel.ID, owner, repo)
	}
	gotProto.SetPostRefUpdateHook(postGraftRefUpdate)
	graftProtoMux := http.NewServeMux()
	gotProto.RegisterRoutes(graftProtoMux)
	s.mux.HandleFunc("POST /graft/{owner}/{repo}/refs", s.graftCoordRefs(graftProtoMux, postGraftRefUpdate))
	s.mux.Handle("/graft/", s.wrapGraftBatchGraphErrors(graftProtoMux))

	// Git smart HTTP protocol
	gitHandler := gitinterop.NewSmartHTTPHandler(
		func(owner, repo string) (*gotstore.RepoStore, error) {
			return s.repoSvc.OpenStore(context.Background(), owner, repo)
		},
		s.db,
		func(ctx context.Context, owner, repo string) (int64, error) {
			r, err := s.repoSvc.Get(ctx, owner, repo)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return 0, err
				}
				return 0, err
			}
			return r.ID, nil
		},
		s.authorizeProtocolRepoAccess,
		indexByRepoID,
	)
	gitHandler.SetStoreOpenerWithContext(s.repoSvc.OpenStore)
	gitHandler.SetRefUpdateValidator(func(ctx context.Context, owner, repo string, repoID int64, refName string, oldHash, newHash object.Hash) error {
		return s.validateProtectedRefUpdate(ctx, repoID, refName, oldHash, newHash)
	})
	gitHandler.SetPostRefUpdateHook(func(ctx context.Context, owner, repo string, repoID int64, refName string, newHash object.Hash) {
		if strings.HasPrefix(refName, "tags/") {
			s.pushMirrorSvc.SyncRepoAsyncWithContext(ctx, repoID, owner, repo)
			return
		}
		branch, ok := strings.CutPrefix(refName, "heads/")
		if !ok || branch == "" {
			return
		}
		if err := s.prSvc.DismissStaleReviews(ctx, repoID, branch); err != nil {
			slog.Error("dismiss stale reviews", "error", err, "repo_id", repoID, "branch", branch)
		}
		var pusherUsername string
		var pusherUserID int64
		if claims := auth.GetClaims(ctx); claims != nil {
			pusherUsername = claims.Username
			pusherUserID = claims.UserID
		}
		refs := []service.PushRefUpdate{{Name: refName, New: string(newHash)}}
		s.runWebhookAsync(ctx, "emit push webhook event", []any{"repo_id", repoID, "ref", refName}, func(taskCtx context.Context) error {
			return s.webhookSvc.EmitPushEvent(taskCtx, repoID, owner, repo, pusherUsername, pusherUserID, refs)
		})
		// Scan for grammar extensions asynchronously.
		scanBaseCtx := context.Background()
		if tenantID, ok := database.TenantIDFromContext(ctx); ok {
			scanBaseCtx = database.WithTenantID(scanBaseCtx, tenantID)
		}
		go func() {
			if s.grammarRegistry != nil {
				scanCtx, scanCancel := context.WithTimeout(scanBaseCtx, 30*time.Second)
				defer scanCancel()
				s.grammarRegistry.ScanRepo(scanCtx, owner, repo, branch)
			}
		}()
		s.pushMirrorSvc.SyncRepoAsyncWithContext(ctx, repoID, owner, repo)
	})
	gitHandler.RegisterRoutes(s.mux)

	// Pure-Go GoSX web application (serves SSR pages, .gsx components,
	// GoSX Scene3D runtime, and embedded Graph Calm assets on the same binary;
	// unknown /api/* paths still return JSON 404).
	s.mux.Handle("/", s.buildGoSXUIHandler())
}

func coordRefEvent(ref string) (eventType, key, value string) {
	ref = strings.TrimPrefix(ref, "refs/")
	if agent, ok := strings.CutPrefix(ref, "coord/feeds/"); ok && agent != "" && !strings.Contains(agent, "/") {
		return "coord.feed_updated", "agent_id", agent
	}
	if target, ok := strings.CutPrefix(ref, "coord/integration/"); ok && target != "" {
		return "coord.integration_updated", "target", target
	}
	return "", "", ""
}

func (s *Server) requireAuth(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			http.Error(w, `{"error":"authentication required"}`, http.StatusUnauthorized)
			return
		}
		// Enforce agent token scopes on non-repo endpoints.
		// Repo-level endpoints are handled separately by authorizeRepoActionRequest.
		if claims.IsAgent() {
			// Repo-scoped tokens must not access account-level endpoints,
			// but are allowed on repo-level endpoints (verified by authorizeRepoActionRequest).
			if claims.IsRepoScoped() && (r.PathValue("owner") == "" || r.PathValue("repo") == "") {
				jsonError(w, "repo-scoped agent token cannot access account-level endpoints", http.StatusForbidden)
				return
			}
			// Determine required scope from HTTP method.
			// "write" implies "read"; "read" is read-only; "*" is unrestricted.
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				if !claims.HasScope("read") && !claims.HasScope("write") && !claims.HasScope("*") {
					jsonError(w, "agent token scope insufficient", http.StatusForbidden)
					return
				}
			default:
				if !claims.HasScope("write") && !claims.HasScope("*") {
					jsonError(w, "agent token scope insufficient", http.StatusForbidden)
					return
				}
			}
		}
		fn(w, r)
	}
}

// requireHumanAuth rejects agent tokens entirely — only interactive user
// sessions may access security-sensitive account-management endpoints
// (SSH keys, passkeys, agent token management, session operations).
func (s *Server) requireHumanAuth(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			http.Error(w, `{"error":"authentication required"}`, http.StatusUnauthorized)
			return
		}
		if claims.IsAgent() {
			jsonError(w, "agent tokens cannot access this endpoint", http.StatusForbidden)
			return
		}
		fn(w, r)
	}
}

type graftCoordRefUpdate struct {
	Name string       `json:"name"`
	Old  *object.Hash `json:"old,omitempty"`
	New  *object.Hash `json:"new"`
}

type graftCoordRefBatch struct {
	Updates []graftCoordRefUpdate `json:"updates"`
}

// graftCoordRefs handles blob-backed coordination refs. It delegates commit,
// tag, and deletion validation to the existing Graft transport.
func (s *Server) graftCoordRefs(next http.Handler, postUpdate func(context.Context, string, string, string, object.Hash)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const maxRefUpdateBytes = 4 << 20
		body := http.MaxBytesReader(w, r.Body, maxRefUpdateBytes)
		raw, err := io.ReadAll(body)
		_ = body.Close()
		if err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		updates := decodeGraftCoordRefs(raw)
		var hasCoordUpdate bool
		for _, update := range updates {
			if isCoordBlobRef(update.Name) && update.New != nil && *update.New != "" {
				hasCoordUpdate = true
				break
			}
		}
		if !hasCoordUpdate {
			next.ServeHTTP(w, r)
			return
		}

		owner, repo := r.PathValue("owner"), r.PathValue("repo")
		status, err := s.authorizeProtocolRepoAccess(r, owner, repo, true)
		if err != nil {
			if status == http.StatusUnauthorized {
				w.Header().Set("WWW-Authenticate", `Basic realm="graft"`)
			}
			http.Error(w, err.Error(), status)
			return
		}
		store, err := s.repoSvc.OpenStore(r.Context(), owner, repo)
		if err != nil {
			http.Error(w, "could not open repository", http.StatusInternalServerError)
			return
		}

		var blobs, other graftCoordRefBatch
		seen := make(map[string]bool, len(updates))
		for _, update := range updates {
			key := update.Name
			if strings.HasPrefix(strings.TrimPrefix(key, "refs/"), "coord/") {
				key = strings.TrimPrefix(key, "refs/")
			}
			if seen[key] || key == "" || update.New == nil {
				http.Error(w, "invalid or duplicate ref update", http.StatusBadRequest)
				return
			}
			seen[key] = true
			if !isCoordBlobRef(update.Name) || *update.New == "" {
				other.Updates = append(other.Updates, update)
				continue
			}
			if !validCoordRefPath(key) || object.ValidateHash(string(*update.New)) != nil ||
				(update.Old != nil && *update.Old != "" && object.ValidateHash(string(*update.Old)) != nil) {
				http.Error(w, "invalid coordination ref update", http.StatusBadRequest)
				return
			}
			kind, _, err := store.Objects.Read(*update.New)
			if err != nil {
				http.Error(w, "coordination ref target is missing or unreadable", http.StatusBadRequest)
				return
			}
			if kind == object.TypeBlob {
				blobs.Updates = append(blobs.Updates, update)
			} else {
				other.Updates = append(other.Updates, update)
			}
		}
		if len(blobs.Updates) == 0 {
			next.ServeHTTP(w, r)
			return
		}

		// Pre-validate every coordination blob ref CAS expectation before mutating
		// either commit/tag refs or blob refs so mixed batches do not partially apply.
		type preparedCoordBlob struct {
			update  graftCoordRefUpdate
			refName string
			current object.Hash
		}
		preparedBlobs := make([]preparedCoordBlob, 0, len(blobs.Updates))
		for _, update := range blobs.Updates {
			name := strings.TrimPrefix(update.Name, "refs/")
			cur, getErr := store.Refs.Get(name)
			if getErr != nil {
				if !os.IsNotExist(getErr) && !strings.Contains(strings.ToLower(getErr.Error()), "no such file") {
					slog.Error("read coordination ref", "ref", update.Name, "error", getErr)
					http.Error(w, "could not read coordination ref", http.StatusInternalServerError)
					return
				}
				cur = ""
			}
			if update.Old != nil && cur != *update.Old {
				jsonResponse(w, http.StatusConflict, map[string]string{
					"code": "ref_conflict", "error": "stale old hash",
				})
				return
			}
			preparedBlobs = append(preparedBlobs, preparedCoordBlob{
				update:  update,
				refName: name,
				current: cur,
			})
		}

		// Record pre-existing values for other.Updates so we can roll them back if
		// any coordination blob CAS fails after other.Updates is applied.
		type appliedRefSnapshot struct {
			refName string
			oldHash object.Hash
			newHash object.Hash
		}
		var otherSnapshots []appliedRefSnapshot
		for _, u := range other.Updates {
			name := strings.TrimPrefix(u.Name, "refs/")
			cur, _ := store.Refs.Get(name)
			otherSnapshots = append(otherSnapshots, appliedRefSnapshot{
				refName: name,
				oldHash: cur,
				newHash: *u.New,
			})
		}

		updated := make(map[string]object.Hash, len(updates))
		if len(other.Updates) > 0 {
			// Prevalidate commit graphs through the protocol before applying any
			// blob refs. Keep its response private until the remaining CAS writes finish.
			body, _ := json.Marshal(other)
			commitRequest := r.Clone(grafthttp.WithDeferPostRefUpdate(r.Context()))
			commitRequest.Body = io.NopCloser(bytes.NewReader(body))
			commitRequest.ContentLength = int64(len(body))
			response := &graftCoordRefResponse{header: make(http.Header), status: http.StatusOK}
			next.ServeHTTP(response, commitRequest)
			copyHeaderValues(w.Header(), response.header)
			if response.status != http.StatusOK {
				w.WriteHeader(response.status)
				_, _ = w.Write(response.body.Bytes())
				return
			}
			for _, update := range other.Updates {
				updated[update.Name] = *update.New
			}
		}

		var appliedBlobs []appliedRefSnapshot
		rollbackAll := func() {
			for i := len(appliedBlobs) - 1; i >= 0; i-- {
				snap := appliedBlobs[i]
				expected := snap.newHash
				var rbErr error
				if snap.oldHash == "" {
					rbErr = store.Refs.Update(snap.refName, &expected, nil)
				} else {
					restore := snap.oldHash
					rbErr = store.Refs.Update(snap.refName, &expected, &restore)
				}
				if rbErr != nil {
					slog.Error("coord ref batch rollback failed", "ref", snap.refName, "error", rbErr)
				}
			}
			for i := len(otherSnapshots) - 1; i >= 0; i-- {
				snap := otherSnapshots[i]
				expected := snap.newHash
				var rbErr error
				if snap.oldHash == "" {
					rbErr = store.Refs.Update(snap.refName, &expected, nil)
				} else {
					restore := snap.oldHash
					rbErr = store.Refs.Update(snap.refName, &expected, &restore)
				}
				if rbErr != nil {
					slog.Error("coord batch commit-ref rollback failed", "ref", snap.refName, "error", rbErr)
				}
			}
		}

		for _, pb := range preparedBlobs {
			update := pb.update
			err := store.Refs.Update(pb.refName, update.Old, update.New)
			var conflict *gotstore.RefCASMismatchError
			switch {
			case errors.As(err, &conflict):
				rollbackAll()
				jsonResponse(w, http.StatusConflict, map[string]string{
					"code": "ref_conflict", "error": "stale old hash",
				})
				return
			case err != nil:
				rollbackAll()
				slog.Error("update coordination ref", "ref", update.Name, "error", err)
				http.Error(w, "could not update coordination ref", http.StatusInternalServerError)
				return
			}
			appliedBlobs = append(appliedBlobs, appliedRefSnapshot{
				refName: pb.refName,
				oldHash: pb.current,
				newHash: *update.New,
			})
			updated[update.Name] = *update.New
		}
		for _, update := range other.Updates {
			if update.New != nil {
				postUpdate(r.Context(), owner, repo, update.Name, *update.New)
			}
		}
		for _, pb := range preparedBlobs {
			postUpdate(r.Context(), owner, repo, pb.update.Name, *pb.update.New)
		}

		jsonResponse(w, http.StatusOK, map[string]any{"status": "ok", "updated": updated})
	}
}

func decodeGraftCoordRefs(body []byte) []graftCoordRefUpdate {
	var batch graftCoordRefBatch
	if err := json.Unmarshal(body, &batch); err == nil && len(batch.Updates) > 0 {
		for i := range batch.Updates {
			update := &batch.Updates[i]
			update.Name = strings.TrimSpace(update.Name)
			if update.New != nil {
				*update.New = object.Hash(strings.TrimSpace(string(*update.New)))
			}
			if update.Old != nil {
				*update.Old = object.Hash(strings.TrimSpace(string(*update.Old)))
			}
		}
		return batch.Updates
	}
	var flat map[string]string
	if err := json.Unmarshal(body, &flat); err != nil {
		return nil
	}
	for name, value := range flat {
		hash := object.Hash(strings.TrimSpace(value))
		batch.Updates = append(batch.Updates, graftCoordRefUpdate{Name: strings.TrimSpace(name), New: &hash})
	}
	return batch.Updates
}

func isCoordBlobRef(name string) bool {
	name = strings.TrimPrefix(name, "refs/")
	return strings.HasPrefix(name, "coord/") && !strings.HasPrefix(name, "coord/integration/")
}

func validCoordRefPath(name string) bool {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

type graftCoordRefResponse struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (w *graftCoordRefResponse) Header() http.Header         { return w.header }
func (w *graftCoordRefResponse) WriteHeader(status int)      { w.status = status }
func (w *graftCoordRefResponse) Write(p []byte) (int, error) { return w.body.Write(p) }
