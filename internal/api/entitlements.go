package api

import (
	"container/list"
	"net/http"
	"sync"
	"time"
	"weak"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/config"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

const (
	billingPlanFree = "free"
	billingPlanPro  = "pro"
	billingPlanTeam = "team"
)

var meteredProFeatures = [...]string{
	models.EntitlementFeatureSemanticSearch,
	models.EntitlementFeatureContextPacking,
}

var proFeatures = [...]string{
	models.EntitlementFeatureSemanticSearch,
	models.EntitlementFeatureContextPacking,
	models.EntitlementFeatureCoordRelay,
	models.EntitlementFeatureMergeIntel,
}

// The process-local meter has a fixed memory budget. Server identity isolates
// counters for independent instances in the same process without retaining them.
var proUsage = dailyUsageMeter{capacity: 65536}

type dailyUsageKey struct {
	server  weak.Pointer[Server]
	userID  int64
	feature string
}

type dailyUsageEntry struct {
	key  dailyUsageKey
	used int
}

type dailyUsageMeter struct {
	mu       sync.Mutex
	day      time.Time
	capacity int
	entries  map[dailyUsageKey]*list.Element
	recent   list.List
}

// resetDay runs with the meter locked. A request that crossed midnight while
// waiting on the lock cannot move the meter's day backwards.
func (m *dailyUsageMeter) resetDay(now time.Time) {
	day := now.UTC().Truncate(24 * time.Hour)
	if day.After(m.day) {
		m.day = day
		m.entries = make(map[dailyUsageKey]*list.Element)
		m.recent.Init()
	}
}

func (m *dailyUsageMeter) used(now time.Time, key dailyUsageKey) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resetDay(now)
	if entry := m.entries[key]; entry != nil {
		return entry.Value.(*dailyUsageEntry).used
	}
	return 0
}

func (m *dailyUsageMeter) take(now time.Time, key dailyUsageKey, limit int) (used int, allowed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resetDay(now)

	if element := m.entries[key]; element != nil {
		entry := element.Value.(*dailyUsageEntry)
		if entry.used >= limit {
			return entry.used, false
		}
		entry.used++
		m.recent.MoveToFront(element)
		return entry.used, true
	}
	if limit <= 0 {
		return 0, false
	}
	if len(m.entries) == m.capacity {
		oldest := m.recent.Back()
		delete(m.entries, oldest.Value.(*dailyUsageEntry).key)
		m.recent.Remove(oldest)
	}
	m.entries[key] = m.recent.PushFront(&dailyUsageEntry{key: key, used: 1})
	return 1, true
}

func (s *Server) usageKey(userID int64, feature string) dailyUsageKey {
	return dailyUsageKey{server: weak.Make(s), userID: userID, feature: feature}
}

func freeProDailyLimit(cfg config.BillingConfig, feature string) int {
	switch feature {
	case models.EntitlementFeatureSemanticSearch:
		return cfg.FreeSemanticDailyLimit
	case models.EntitlementFeatureContextPacking:
		return cfg.FreeContextDailyLimit
	default:
		return 0
	}
}

type proAccess struct {
	active map[string]bool
	admin  bool
}

func activeProAccess(entitlements []*models.UserEntitlement, now time.Time) proAccess {
	access := proAccess{active: make(map[string]bool)}
	for _, entitlement := range entitlements {
		if entitlement.Active && (entitlement.ExpiresAt == nil || entitlement.ExpiresAt.After(now)) {
			access.active[entitlement.Feature] = true
		}
	}
	return access
}

func (a proAccess) plan() string {
	switch {
	case a.active[models.EntitlementFeatureTeamBundle]:
		return billingPlanTeam
	case a.active[models.EntitlementFeatureProBundle]:
		return billingPlanPro
	default:
		return billingPlanFree
	}
}

func (a proAccess) unlimited(cfg config.BillingConfig, feature string) bool {
	return !cfg.EnforceProEntitlements || a.admin || a.plan() != billingPlanFree || a.active[feature]
}

func (a proAccess) features(cfg config.BillingConfig) map[string]bool {
	features := map[string]bool{
		models.EntitlementFeaturePrivateRepos: a.active[models.EntitlementFeaturePrivateRepos],
		models.EntitlementFeatureProBundle:    a.plan() != billingPlanFree,
		models.EntitlementFeatureTeamBundle:   a.plan() == billingPlanTeam,
	}
	for _, feature := range proFeatures {
		features[feature] = a.unlimited(cfg, feature) || freeProDailyLimit(cfg, feature) > 0
	}
	return features
}

type proQuota struct {
	DailyLimit *int `json:"daily_limit"`
	DailyUsed  int  `json:"daily_used"`
}

func (s *Server) proQuotas(cfg config.BillingConfig, access proAccess, userID int64, now time.Time) map[string]proQuota {
	quotas := make(map[string]proQuota, len(meteredProFeatures))
	for _, feature := range meteredProFeatures {
		quota := proQuota{DailyUsed: proUsage.used(now, s.usageKey(userID, feature))}
		if !access.unlimited(cfg, feature) {
			limit := freeProDailyLimit(cfg, feature)
			quota.DailyLimit = &limit
		}
		quotas[feature] = quota
	}
	return quotas
}

type proFeatureRequiredResponse struct {
	Error      string `json:"error"`
	Code       string `json:"code"`
	Feature    string `json:"feature"`
	UpgradeURL string `json:"upgrade_url"`
	DailyLimit int    `json:"daily_limit"`
	DailyUsed  int    `json:"daily_used"`
}

func (s *Server) checkProFeatureAccess(w http.ResponseWriter, r *http.Request, feature string, privateRepo bool) bool {
	_, allowed := s.checkProFeatureAccessWithBudget(w, r, feature, privateRepo)
	return allowed
}

// checkProFeatureAccessWithBudget checks and meters a request once and returns
// the token budget cap for callers that pack context.
func (s *Server) checkProFeatureAccessWithBudget(w http.ResponseWriter, r *http.Request, feature string, privateRepo bool) (int, bool) {
	cfg := config.BillingFromEnv()
	if !cfg.EnforceProEntitlements {
		return service.MaxContextBudget, true
	}
	ctx := r.Context()
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID <= 0 {
		jsonError(w, "authentication required", http.StatusUnauthorized)
		return 0, false
	}
	user, err := s.db.GetUserByID(ctx, claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return 0, false
	}
	if user.IsAdmin {
		return service.MaxContextBudget, true
	}
	entitlements, err := s.db.GetUserEntitlements(ctx, claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return 0, false
	}

	now := time.Now().UTC()
	if activeProAccess(entitlements, now).unlimited(cfg, feature) {
		return service.MaxContextBudget, true
	}
	key := s.usageKey(claims.UserID, feature)
	limit := freeProDailyLimit(cfg, feature)
	message := "Orchard Pro is required for this feature"
	var used int
	if !privateRepo && limit > 0 {
		var allowed bool
		used, allowed = proUsage.take(now, key, limit)
		if allowed {
			return service.DefaultContextBudget, true
		}
		message = "Daily free quota exhausted"
	} else {
		used = proUsage.used(now, key)
	}
	jsonResponse(w, http.StatusPaymentRequired, proFeatureRequiredResponse{
		Error: message, Code: "pro_feature_required", Feature: feature,
		UpgradeURL: cfg.ProUpgradeURL, DailyLimit: limit, DailyUsed: used,
	})
	return 0, false
}

// allowHostedSemanticSearch enforces the same hosted daily semantic-search quota
// for GoSX UI searches as the REST API endpoint.
func (s *Server) allowHostedSemanticSearch(r *http.Request) bool {
	cfg := config.BillingFromEnv()
	if !cfg.EnforceProEntitlements {
		return true
	}
	claims := auth.GetClaims(r.Context())
	now := time.Now().UTC()
	limit := freeProDailyLimit(cfg, models.EntitlementFeatureSemanticSearch)
	if claims == nil || claims.UserID <= 0 {
		if limit <= 0 {
			return false
		}
		_, allowed := proUsage.take(now, s.usageKey(0, models.EntitlementFeatureSemanticSearch), limit)
		return allowed
	}
	user, err := s.db.GetUserByID(r.Context(), claims.UserID)
	if err != nil {
		return false
	}
	if user.IsAdmin {
		return true
	}
	entitlements, err := s.db.GetUserEntitlements(r.Context(), claims.UserID)
	if err != nil {
		return false
	}
	if activeProAccess(entitlements, now).unlimited(cfg, models.EntitlementFeatureSemanticSearch) {
		return true
	}
	if limit <= 0 {
		return false
	}
	_, allowed := proUsage.take(now, s.usageKey(claims.UserID, models.EntitlementFeatureSemanticSearch), limit)
	return allowed
}

type billingPlan struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Features       map[string]bool `json:"features"`
	DailyLimits    map[string]*int `json:"daily_limits"`
	TokenBudgetCap int             `json:"token_budget_cap"`
}

func (s *Server) handleGetBillingPlans(w http.ResponseWriter, r *http.Request) {
	cfg := config.BillingFromEnv()
	enforce := cfg.EnforceProEntitlements
	// The catalog describes the tiers even when the instance runs in OSS mode.
	cfg.EnforceProEntitlements = true
	catalog := []billingPlan{
		{ID: billingPlanFree, Name: "Free", TokenBudgetCap: service.DefaultContextBudget},
		{ID: billingPlanPro, Name: "Pro", TokenBudgetCap: service.MaxContextBudget},
		{ID: billingPlanTeam, Name: "Team", TokenBudgetCap: service.MaxContextBudget},
	}
	for i := range catalog {
		plan := &catalog[i]
		paid := plan.ID != billingPlanFree
		access := proAccess{active: map[string]bool{
			models.EntitlementFeaturePrivateRepos: paid,
			models.EntitlementFeatureProBundle:    paid,
			models.EntitlementFeatureTeamBundle:   plan.ID == billingPlanTeam,
		}}
		plan.Features = access.features(cfg)
		plan.DailyLimits = make(map[string]*int, len(meteredProFeatures))
		for _, feature := range meteredProFeatures {
			if paid {
				plan.DailyLimits[feature] = nil
			} else {
				limit := freeProDailyLimit(cfg, feature)
				plan.DailyLimits[feature] = &limit
			}
		}
	}
	jsonResponse(w, http.StatusOK, struct {
		Plans      []billingPlan `json:"plans"`
		EnforcePro bool          `json:"enforce_pro"`
		UpgradeURL string        `json:"upgrade_url"`
	}{Plans: catalog, EnforcePro: enforce, UpgradeURL: cfg.ProUpgradeURL})
}
