package gosxui

import (
	"context"
	"net/http"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

// OAuthProviderInfo describes a configured OAuth 2.0 / OIDC sign-in provider.
type OAuthProviderInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	AuthURL string `json:"auth_url"`
}

// AuthCapabilitiesSnapshot summarizes enabled authentication methods for SSR auth UI.
type AuthCapabilitiesSnapshot struct {
	MagicLinkEnabled         bool
	PasskeyEnabled           bool
	RequirePasskeyEnrollment bool
	OAuthProviders           []OAuthProviderInfo
}

// BillingPlanTier describes one plan tier rendered on /pricing and /settings.
type BillingPlanTier struct {
	ID          string
	Name        string
	Tagline     string
	PriceLabel  string
	PricePeriod string
	Featured    bool
	Badge       string
	CTALabel    string
	CTAHref     string
	Highlights  []string
}

// BillingPlansSnapshot carries live billing configuration for SSR pages.
type BillingPlansSnapshot struct {
	EnforceProEntitlements bool
	FreeSemanticDailyLimit int
	FreeContextDailyLimit  int
	ProCheckoutURL         string
	TeamCheckoutURL        string
	Tiers                  []BillingPlanTier
}

// UserSubscriptionSnapshot summarizes a signed-in user's plan and daily metering.
type UserSubscriptionSnapshot struct {
	Plan               string
	Enforced           bool
	ActiveFeatures     []string
	SemanticUsedToday  int
	SemanticDailyLimit int
	ContextUsedToday   int
	ContextDailyLimit  int
	ProCheckoutURL     string
	TeamCheckoutURL    string
}

// Deps holds all in-process Orchard services injected into the GoSX web app.
type Deps struct {
	DB                  database.DB
	RepoSvc             *service.RepoService
	BrowseSvc           *service.BrowseService
	HighlightSvc        *service.HighlightService
	GrammarRegistry     *service.GrammarRegistry
	DiffSvc             *service.DiffService
	PRSvc               *service.PRService
	IssueSvc            *service.IssueService
	CodeIntelSvc        *service.CodeIntelService
	LineageSvc          *service.EntityLineageService
	ReleaseSvc          *service.ReleaseService
	NotifySvc           *service.NotificationService
	WebhookSvc          *service.WebhookService
	PushMirrorSvc       *service.PushMirrorService
	BaseURL             string
	HostedMode          bool
	EnableOrganizations bool
	PQCFingerprint      func() string
	PQCPublicKey        func() string
	CanReadRepo         func(r *http.Request, owner, repo string) (*models.Repository, bool)
	CanWriteRepo        func(r *http.Request, owner, repo string) bool
	CanManageRepo       func(r *http.Request, owner, repo string) bool
	RepoReleasesEnabled func(r *http.Request, repo *models.Repository) bool
	AllowSemanticSearch func(r *http.Request) bool
	CurrentUser         func(r *http.Request) *models.User
	AuthCapabilities    func() AuthCapabilitiesSnapshot
	BillingPlans        func() BillingPlansSnapshot
	UserSubscription    func(ctx context.Context, userID int64) UserSubscriptionSnapshot
	EvaluateMergeGate   func(ctx context.Context, repo *models.Repository, pr *models.PullRequest) (allowed bool, reasons []string, err error)
}
