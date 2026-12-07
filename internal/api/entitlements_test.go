package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

func TestEntitlementGateAndQuotas(t *testing.T) {
	t.Setenv("ORCHARD_ENFORCE_PRO_ENTITLEMENTS", "true")
	t.Setenv("ORCHARD_FREE_SEMANTIC_DAILY_LIMIT", "2")
	t.Setenv("ORCHARD_FREE_CONTEXT_DAILY_LIMIT", "1")
	t.Setenv("ORCHARD_PRO_UPGRADE_URL", "https://example.test/upgrade")
	ctx := t.Context()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "entitlements.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s := &Server{db: db}
	user := &models.User{Username: "free", Email: "free@example.test"}
	admin := &models.User{Username: "admin", Email: "admin@example.test", IsAdmin: true}
	for _, account := range []*models.User{user, admin} {
		if err := db.CreateUser(ctx, account); err != nil {
			t.Fatal(err)
		}
	}
	request := func(userID int64) *http.Request {
		return httptest.NewRequestWithContext(auth.SetClaims(ctx, &auth.Claims{UserID: userID}), http.MethodGet, "/", nil)
	}
	check := func(userID int64, feature string, private bool, wantBudget, limit, used int) {
		t.Helper()
		rec := httptest.NewRecorder()
		budget, allowed := s.checkProFeatureAccessWithBudget(rec, request(userID), feature, private)
		if allowed != (wantBudget > 0) || budget != wantBudget {
			t.Fatalf("%s (private=%v) budget, allowed = %d, %v, want budget %d. Body: %s", feature, private, budget, allowed, wantBudget, rec.Body)
		}
		if !allowed {
			var response proFeatureRequiredResponse
			if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusPaymentRequired || response.Code != "pro_feature_required" ||
				response.Error == "" || response.Feature != feature || response.UpgradeURL != "https://example.test/upgrade" ||
				response.DailyLimit != limit || response.DailyUsed != used {
				t.Fatalf("response = %d, %+v", rec.Code, response)
			}
		}
	}
	grant := func(feature string, expiresAt *time.Time) {
		t.Helper()
		if err := db.UpsertUserEntitlement(ctx, &models.UserEntitlement{
			UserID: user.ID, Feature: feature, Source: "fixture", Active: true, ExpiresAt: expiresAt,
		}); err != nil {
			t.Fatal(err)
		}
	}
	semantic, packing, coord := models.EntitlementFeatureSemanticSearch, models.EntitlementFeatureContextPacking, models.EntitlementFeatureCoordRelay
	check(user.ID, semantic, true, 0, 2, 0)
	check(user.ID, semantic, false, service.DefaultContextBudget, 0, 0)
	check(user.ID, semantic, false, service.DefaultContextBudget, 0, 0)
	check(user.ID, semantic, false, 0, 2, 2)
	check(user.ID, packing, false, service.DefaultContextBudget, 0, 0)
	check(user.ID, coord, false, 0, 0, 0)
	check(admin.ID, coord, true, service.MaxContextBudget, 0, 0)

	expired := time.Now().Add(-time.Hour)
	grant(models.EntitlementFeatureProBundle, &expired)
	grant(packing, nil)
	check(user.ID, semantic, false, 0, 2, 2)
	check(user.ID, packing, true, service.MaxContextBudget, 0, 0)

	rec := httptest.NewRecorder()
	s.handleGetSubscription(rec, request(user.ID))
	var subscription subscriptionStatusResponse
	if err := json.NewDecoder(rec.Body).Decode(&subscription); err != nil {
		t.Fatal(err)
	}
	semanticQuota, packingQuota := subscription.Quotas[semantic], subscription.Quotas[packing]
	if rec.Code != http.StatusOK || !subscription.EnforcePro || subscription.Plan != billingPlanFree ||
		!subscription.Features[semantic] || subscription.Features[coord] ||
		semanticQuota.DailyLimit == nil || *semanticQuota.DailyLimit != 2 || semanticQuota.DailyUsed != 2 ||
		packingQuota.DailyLimit != nil || packingQuota.DailyUsed != 1 {
		t.Fatalf("subscription status = %d, %+v", rec.Code, subscription)
	}

	grant(models.EntitlementFeatureProBundle, nil)
	check(user.ID, semantic, true, service.MaxContextBudget, 0, 0)
	grant(models.EntitlementFeatureProBundle, &expired)
	grant(models.EntitlementFeatureTeamBundle, nil)
	check(user.ID, coord, true, service.MaxContextBudget, 0, 0)
}

func TestEntitlementGateOSS(t *testing.T) {
	t.Setenv("ORCHARD_ENFORCE_PRO_ENTITLEMENTS", "false")
	s := &Server{}
	if !s.checkProFeatureAccess(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), models.EntitlementFeatureMergeIntel, true) {
		t.Fatal("OSS gate denied a request")
	}
}

func TestEntitlementUsageMeterConcurrencyAndEviction(t *testing.T) {
	m := dailyUsageMeter{capacity: 2}
	now := time.Date(2030, 1, 1, 23, 59, 0, 0, time.UTC)
	key := dailyUsageKey{userID: 1}
	const limit = 13
	var wg sync.WaitGroup
	var allowed atomic.Int32
	for range 40 {
		wg.Go(func() {
			if _, ok := m.take(now, key, limit); ok {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if count := allowed.Load(); count != limit || m.used(now, key) != limit {
		t.Fatalf("concurrent quota allowed %d, metered %d, want %d", count, m.used(now, key), limit)
	}
	second, third := dailyUsageKey{userID: 2}, dailyUsageKey{userID: 3}
	m.take(now, second, limit)
	m.take(now, third, limit)
	if len(m.entries) != 2 || m.used(now, key) != 0 || m.used(now, second) != 1 {
		t.Fatal("meter did not evict the oldest entry at capacity")
	}
	tomorrow := now.Add(time.Minute)
	if m.used(tomorrow, second) != 0 || m.used(tomorrow, third) != 0 {
		t.Fatal("UTC day rollover retained usage")
	}
	m.take(tomorrow, key, limit)
	if m.used(now, key) != 1 {
		t.Fatal("an older request reset the current day's counters")
	}
}

func TestBillingPlansCatalog(t *testing.T) {
	t.Setenv("ORCHARD_ENFORCE_PRO_ENTITLEMENTS", "false")
	t.Setenv("ORCHARD_FREE_SEMANTIC_DAILY_LIMIT", "5")
	t.Setenv("ORCHARD_FREE_CONTEXT_DAILY_LIMIT", "9")
	t.Setenv("ORCHARD_PRO_UPGRADE_URL", "https://example.test/plans")
	rec := httptest.NewRecorder()
	(&Server{}).handleGetBillingPlans(rec, httptest.NewRequest(http.MethodGet, "/api/v1/billing/plans", nil))
	var catalog struct {
		Plans      []billingPlan `json:"plans"`
		EnforcePro bool          `json:"enforce_pro"`
		UpgradeURL string        `json:"upgrade_url"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&catalog); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(catalog.Plans) != 3 || catalog.EnforcePro || catalog.UpgradeURL != "https://example.test/plans" {
		t.Fatalf("plans response = %d, %+v", rec.Code, catalog)
	}
	free, pro, team := catalog.Plans[0], catalog.Plans[1], catalog.Plans[2]
	semantic, packing := models.EntitlementFeatureSemanticSearch, models.EntitlementFeatureContextPacking
	freeSemantic, freePacking := free.DailyLimits[semantic], free.DailyLimits[packing]
	if free.ID != billingPlanFree || !free.Features[semantic] || free.Features[models.EntitlementFeaturePrivateRepos] ||
		free.Features[models.EntitlementFeatureCoordRelay] || free.TokenBudgetCap != service.DefaultContextBudget ||
		freeSemantic == nil || *freeSemantic != 5 || freePacking == nil || *freePacking != 9 {
		t.Fatalf("free plan = %+v", free)
	}
	if pro.ID != billingPlanPro || !pro.Features[models.EntitlementFeaturePrivateRepos] || pro.Features[models.EntitlementFeatureTeamBundle] ||
		!pro.Features[models.EntitlementFeatureMergeIntel] || pro.TokenBudgetCap != service.MaxContextBudget || pro.DailyLimits[semantic] != nil {
		t.Fatalf("Pro plan = %+v", pro)
	}
	if team.ID != billingPlanTeam || !team.Features[models.EntitlementFeatureProBundle] || !team.Features[models.EntitlementFeatureTeamBundle] ||
		team.TokenBudgetCap != service.MaxContextBudget || team.DailyLimits[packing] != nil {
		t.Fatalf("Team plan = %+v", team)
	}
}
