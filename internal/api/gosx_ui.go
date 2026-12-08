package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/config"
	"github.com/odvcencio/orchard/internal/gosxui"
	"github.com/odvcencio/orchard/internal/models"
)

func (s *Server) buildGoSXUIHandler() http.Handler {
	deps := gosxui.Deps{
		DB:                  s.db,
		RepoSvc:             s.repoSvc,
		BrowseSvc:           s.browseSvc,
		HighlightSvc:        s.highlightSvc,
		GrammarRegistry:     s.grammarRegistry,
		DiffSvc:             s.diffSvc,
		PRSvc:               s.prSvc,
		IssueSvc:            s.issueSvc,
		CodeIntelSvc:        s.codeIntelSvc,
		LineageSvc:          s.lineageSvc,
		ReleaseSvc:          s.releaseSvc,
		NotifySvc:           s.notifySvc,
		WebhookSvc:          s.webhookSvc,
		PushMirrorSvc:       s.pushMirrorSvc,
		BaseURL:             s.baseURL,
		HostedMode:          s.hostedMode,
		EnableOrganizations: s.enableOrganizations,
		PQCFingerprint: func() string {
			if s.webhookSvc == nil {
				return ""
			}
			return s.webhookSvc.PQCFingerprint()
		},
		PQCPublicKey: func() string {
			if s.webhookSvc == nil {
				return ""
			}
			return s.webhookSvc.PQCPublicKeyLine()
		},
		CurrentUser: func(r *http.Request) *models.User {
			claims := auth.GetClaims(r.Context())
			if claims == nil || claims.UserID <= 0 || claims.IsAgent() || s.db == nil {
				return nil
			}
			u, err := s.db.GetUserByID(r.Context(), claims.UserID)
			if err != nil {
				return nil
			}
			return u
		},
		AuthCapabilities: func() gosxui.AuthCapabilitiesSnapshot {
			return gosxui.AuthCapabilitiesSnapshot{
				MagicLinkEnabled:         true,
				PasskeyEnabled:           s.passkey != nil,
				RequirePasskeyEnrollment: s.requirePasskeyEnrollment,
				OAuthProviders:           s.listOAuthProviderInfos(),
			}
		},
		CanReadRepo: func(r *http.Request, owner, repoName string) (*models.Repository, bool) {
			if s.repoSvc == nil {
				return nil, false
			}
			repo, err := s.repoSvc.Get(r.Context(), owner, repoName)
			if err != nil || repo == nil {
				return nil, false
			}
			if !repo.IsPrivate {
				return repo, true
			}
			claims := auth.GetClaims(r.Context())
			if claims == nil || claims.UserID <= 0 {
				return nil, false
			}
			if !claims.CanAccessRepo(repo.ID) {
				return nil, false
			}
			ok, err := s.userHasRepoPermission(r.Context(), repo, claims.UserID, repoActionRead)
			if err != nil || !ok {
				return nil, false
			}
			return repo, true
		},
		RepoReleasesEnabled: func(_ *http.Request, repo *models.Repository) bool {
			return s.repoReleasesEnabled(repo)
		},
		AllowSemanticSearch: func(r *http.Request) bool {
			return s.allowHostedSemanticSearch(r)
		},
		CanWriteRepo: func(r *http.Request, owner, repoName string) bool {
			claims := auth.GetClaims(r.Context())
			if claims == nil || claims.UserID <= 0 || s.repoSvc == nil {
				return false
			}
			repo, err := s.repoSvc.Get(r.Context(), owner, repoName)
			if err != nil || repo == nil {
				return false
			}
			if !claims.CanAccessRepo(repo.ID) {
				return false
			}
			if claims.IsAgent() && !claims.HasScope("write") && !claims.HasScope("*") {
				return false
			}
			ok, err := s.userHasRepoPermission(r.Context(), repo, claims.UserID, repoActionPush)
			return err == nil && ok
		},
		CanManageRepo: func(r *http.Request, owner, repoName string) bool {
			claims := auth.GetClaims(r.Context())
			if claims == nil || claims.UserID <= 0 || s.repoSvc == nil {
				return false
			}
			repo, err := s.repoSvc.Get(r.Context(), owner, repoName)
			if err != nil || repo == nil {
				return false
			}
			if !claims.CanAccessRepo(repo.ID) {
				return false
			}
			if claims.IsAgent() && !claims.HasScope("write") && !claims.HasScope("*") {
				return false
			}
			ok, err := s.userHasRepoPermission(r.Context(), repo, claims.UserID, repoActionManageSettings)
			return err == nil && ok
		},
		BillingPlans: func() gosxui.BillingPlansSnapshot {
			cfg := config.BillingFromEnv()
			proCTA := strings.TrimSpace(cfg.ProUpgradeURL)
			return gosxui.BillingPlansSnapshot{
				EnforceProEntitlements: cfg.EnforceProEntitlements,
				FreeSemanticDailyLimit: cfg.FreeSemanticDailyLimit,
				FreeContextDailyLimit:  cfg.FreeContextDailyLimit,
				ProCheckoutURL:         proCTA,
				Tiers: []gosxui.BillingPlanTier{
					{
						ID: "free", Name: "Free & Self-Hosted", Tagline: "Full Git and Graft hosting, entity diffs, custom languages, and self-hosting with every feature unlocked.",
						PriceLabel: "$0", PricePeriod: "forever", Badge: "Open Source",
						CTALabel: "Start Hosting Free", CTAHref: "/signup",
						Highlights: []string{
							"Unlimited public repositories with standard Git, Graft, and automatic GitHub push mirrors",
							"Entity-level diffs, 3-way structural merges, entity blame, and cross-file move lineage",
							"206+ built-in languages plus automatic highlighting for custom in-repo grammars",
							fmt.Sprintf("Interactive 3D call graph + %d semantic searches/day & %d context packs/day hosted (unlimited self-hosted)", cfg.FreeSemanticDailyLimit, cfg.FreeContextDailyLimit),
						},
					},
					{
						ID: "pro", Name: "Orchard Pro", Tagline: "Unlimited private repositories, semantic search, AST grep, and PR risk analysis.",
						PriceLabel: "$19", PricePeriod: "/ month", Featured: true, Badge: "Most Popular",
						CTALabel: "Upgrade to Pro", CTAHref: proCTA,
						Highlights: []string{
							"Unlimited private repositories with automatic GitHub mirroring and synced search indexes",
							"Unlimited hybrid semantic + keyword code search and structural AST pattern grep",
							"Unlimited token-budgeted context packing (up to 64k tokens) for local & remote MCP agents",
							"Full PR impact analysis: breaking signatures, affected callers, duplicate code, and Semver bumps",
						},
					},
					{
						ID: "team", Name: "Orchard Team", Tagline: "Flat per-human seat pricing with unlimited coding agents, entity ownership, and merge governance.",
						PriceLabel: "$49", PricePeriod: "/ human seat / mo", Badge: "Unlimited Agents",
						CTALabel: "Start Team Plan", CTAHref: proCTA,
						Highlights: []string{
							"Everything in Pro across unlimited organization repositories and unlimited connected coding agents",
							"Shared live multi-agent coordination relay, activity feeds, and speculative merge queue",
							"Entity-level code ownership (GRAFTOWNERS), dead-code & AST lint gates, and protected tags",
							"Enforced Passkeys, post-quantum signed commits & webhooks, plus custom grammar onboarding",
						},
					},
				},
			}
		},
		UserSubscription: func(ctx context.Context, userID int64) gosxui.UserSubscriptionSnapshot {
			cfg := config.BillingFromEnv()
			now := time.Now().UTC()
			snap := gosxui.UserSubscriptionSnapshot{
				Plan:               billingPlanFree,
				Enforced:           cfg.EnforceProEntitlements,
				SemanticUsedToday:  proUsage.used(now, s.usageKey(userID, models.EntitlementFeatureSemanticSearch)),
				SemanticDailyLimit: cfg.FreeSemanticDailyLimit,
				ContextUsedToday:   proUsage.used(now, s.usageKey(userID, models.EntitlementFeatureContextPacking)),
				ContextDailyLimit:  cfg.FreeContextDailyLimit,
				ProCheckoutURL:     cfg.ProUpgradeURL,
			}
			if s.db != nil {
				if ents, err := s.db.GetUserEntitlements(ctx, userID); err == nil {
					access := activeProAccess(ents, now)
					if access.active[models.EntitlementFeatureTeamBundle] {
						snap.Plan = billingPlanTeam
					} else if access.active[models.EntitlementFeatureProBundle] || access.active[models.EntitlementFeaturePrivateRepos] {
						snap.Plan = billingPlanPro
					}
					for feat, enabled := range access.features(cfg) {
						if enabled {
							snap.ActiveFeatures = append(snap.ActiveFeatures, feat)
						}
					}
				}
			}
			return snap
		},
		EvaluateMergeGate: func(ctx context.Context, repo *models.Repository, pr *models.PullRequest) (bool, []string, error) {
			if s.prSvc == nil {
				return true, nil, nil
			}
			gate, err := s.prSvc.EvaluateMergeGate(ctx, repo.ID, pr)
			if err != nil || gate == nil {
				return true, nil, err
			}
			return gate.Allowed, gate.Reasons, nil
		},
	}

	uiHandler := gosxui.New(deps)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
			return
		}
		uiHandler.ServeHTTP(w, r)
	})
}
