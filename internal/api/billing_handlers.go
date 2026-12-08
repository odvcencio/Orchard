package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/odvcencio/orchard/internal/config"
	"github.com/odvcencio/orchard/internal/models"
)

const maxPolarWebhookBodyBytes int64 = 1 << 20

const (
	polarHeaderWebhookID        = "webhook-id"
	polarHeaderWebhookSignature = "webhook-signature"
	polarHeaderWebhookTimestamp = "webhook-timestamp"
	polarWebhookSecretPrefix    = "whsec_"
)

var polarWebhookTimestampTolerance = 5 * time.Minute

type polarWebhookEnvelope struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

type polarEntitlementUpdate struct {
	EventType    string
	ExternalID   string
	Email        string
	CustomerID   string
	Active       bool
	ExpiresAt    *time.Time
	ProductIDs   []string
	MetadataJSON string
}

func (s *Server) handlePolarWebhook(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(s.polarWebhookSecret) == "" {
		http.NotFound(w, r)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPolarWebhookBodyBytes))
	if err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if err := verifyPolarWebhookSignature(s.polarWebhookSecret, body, r.Header, time.Now().UTC()); err != nil {
		jsonError(w, "invalid webhook signature", http.StatusUnauthorized)
		return
	}

	var envelope polarWebhookEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		jsonError(w, "invalid webhook payload", http.StatusBadRequest)
		return
	}
	if envelope.Data == nil {
		envelope.Data = map[string]any{}
	}

	productSets := newPolarProductSets(s.polarProductIDs, config.BillingFromEnv())
	update, ok, reason := extractPolarEntitlementUpdate(envelope.Type, envelope.Data, productSets.privateRepos)
	if !ok {
		jsonResponse(w, http.StatusAccepted, map[string]any{
			"status": "ignored",
			"reason": reason,
		})
		return
	}

	user, err := s.resolveBillingWebhookUser(r.Context(), update.ExternalID, update.Email)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if user == nil {
		jsonResponse(w, http.StatusAccepted, map[string]any{
			"status": "ignored",
			"reason": "no matching user for webhook customer",
		})
		return
	}

	entitlement := &models.UserEntitlement{
		UserID:             user.ID,
		Feature:            models.EntitlementFeaturePrivateRepos,
		Source:             "polar",
		ExternalCustomerID: firstNonEmpty(update.CustomerID, update.ExternalID),
		Active:             update.Active,
		ExpiresAt:          update.ExpiresAt,
		MetadataJSON:       update.MetadataJSON,
	}
	if len(productSets.pro) == 0 {
		err = s.db.UpsertUserEntitlement(r.Context(), entitlement)
	} else {
		err = s.upsertPolarPlanEntitlements(r.Context(), entitlement, envelope.Data, update, productSets)
	}
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	jsonResponse(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"user_id":  user.ID,
		"feature":  entitlement.Feature,
		"active":   entitlement.Active,
		"expires":  entitlement.ExpiresAt,
		"event":    update.EventType,
		"products": update.ProductIDs,
	})
}

type polarProductSets struct {
	privateRepos map[string]struct{}
	pro          map[string]struct{}
	team         map[string]struct{}
}

func newPolarProductSets(legacy map[string]struct{}, cfg config.BillingConfig) polarProductSets {
	sets := polarProductSets{
		privateRepos: make(map[string]struct{}, len(legacy)),
		pro:          make(map[string]struct{}),
		team:         make(map[string]struct{}),
	}
	maps.Copy(sets.privateRepos, legacy)
	addIDs := func(set map[string]struct{}, ids []string) {
		for _, id := range ids {
			if id = normalizeID(id); id != "" {
				set[id] = struct{}{}
			}
		}
	}
	addIDs(sets.privateRepos, cfg.PolarProductIDs)
	addIDs(sets.pro, cfg.PolarProProductIDs)
	addIDs(sets.team, cfg.PolarTeamProductIDs)
	maps.Copy(sets.pro, sets.team)
	maps.Copy(sets.privateRepos, sets.pro)
	return sets
}

// Each entitlement stores the Polar subscriptions supporting it. Canceling one
// subscription can then leave grants inherited from another subscription intact.
type polarSubscriptionGrants map[string]*time.Time

// Serialize updates to a user's entitlements within this process. The individual
// upserts are idempotent, so retrying after a failed write repairs the set.
var polarEntitlementLocks [64]sync.Mutex

type userEntitlementLocker interface {
	WithUserEntitlementLock(ctx context.Context, userID int64, fn func(context.Context) error) error
}

func (s *Server) upsertPolarPlanEntitlements(ctx context.Context, privateRepos *models.UserEntitlement, data map[string]any, update polarEntitlementUpdate, sets polarProductSets) error {
	lock := &polarEntitlementLocks[privateRepos.UserID%int64(len(polarEntitlementLocks))]
	lock.Lock()
	defer lock.Unlock()

	run := func(lockCtx context.Context) error {
		return s.upsertPolarPlanEntitlementsLocked(lockCtx, privateRepos, data, update, sets)
	}
	if locker, ok := s.db.(userEntitlementLocker); ok {
		return locker.WithUserEntitlementLock(ctx, privateRepos.UserID, run)
	}
	return run(ctx)
}

func (s *Server) upsertPolarPlanEntitlementsLocked(ctx context.Context, privateRepos *models.UserEntitlement, data map[string]any, update polarEntitlementUpdate, sets polarProductSets) error {

	current, err := s.db.GetUserEntitlements(ctx, privateRepos.UserID)
	if err != nil {
		return err
	}
	byFeature := make(map[string]*models.UserEntitlement, len(current))
	for _, entitlement := range current {
		byFeature[entitlement.Feature] = entitlement
	}

	for _, feature := range []struct {
		name     string
		products map[string]struct{}
	}{
		{models.EntitlementFeaturePrivateRepos, sets.privateRepos},
		{models.EntitlementFeatureProBundle, sets.pro},
		{models.EntitlementFeatureTeamBundle, sets.team},
	} {
		existing := byFeature[feature.name]
		if len(feature.products) == 0 && (existing == nil || existing.Source != "polar") {
			continue
		}
		grants := polarGrantsForUpdate(data, update, feature.products, existing)
		if len(grants) == 0 && feature.name != models.EntitlementFeaturePrivateRepos &&
			(existing == nil || existing.Source != "polar") {
			continue
		}

		entitlement := *privateRepos
		entitlement.Feature = feature.name
		entitlement.Active = len(grants) > 0
		entitlement.ExpiresAt = grants.expiration()
		var metadata map[string]any
		if err := json.Unmarshal([]byte(update.MetadataJSON), &metadata); err != nil {
			return err
		}
		metadata["polar_subscriptions"] = grants
		entitlement.MetadataJSON = marshalJSON(metadata)
		if err := s.db.UpsertUserEntitlement(ctx, &entitlement); err != nil {
			return err
		}
		if feature.name == models.EntitlementFeaturePrivateRepos {
			*privateRepos = entitlement
		}
	}
	return nil
}

func polarGrantsForUpdate(data map[string]any, update polarEntitlementUpdate, allow map[string]struct{}, existing *models.UserEntitlement) polarSubscriptionGrants {
	grants := make(polarSubscriptionGrants)
	if len(allow) == 0 {
		return grants
	}
	if update.EventType == "customer.state_changed" {
		for _, raw := range arrayValue(data, "active_subscriptions") {
			sub, _ := raw.(map[string]any)
			products := subscriptionProductIDs(sub)
			if subscriptionMatchesAllowlist(products, allow) {
				grants[polarSubscriptionKey(sub, products)] = firstParsedTime(sub["current_period_end"], sub["expires_at"], sub["ends_at"])
			}
		}
		return grants
	}

	if existing != nil && existing.Source == "polar" && existing.Active {
		var metadata struct {
			Subscriptions polarSubscriptionGrants `json:"polar_subscriptions"`
			ProductIDs    []string                `json:"product_ids"`
		}
		if err := json.Unmarshal([]byte(existing.MetadataJSON), &metadata); err == nil {
			maps.Copy(grants, metadata.Subscriptions)
			// Records written before tier mapping only stored product IDs.
			if metadata.Subscriptions == nil {
				for _, id := range metadata.ProductIDs {
					if _, ok := allow[normalizeID(id)]; ok {
						grants[polarSubscriptionKey(nil, []string{id})] = existing.ExpiresAt
					}
				}
			}
		}
	}

	sub := mapValue(data, "subscription")
	if len(sub) == 0 {
		sub = data
	}
	key := polarSubscriptionKey(sub, update.ProductIDs)
	for _, id := range update.ProductIDs {
		delete(grants, polarSubscriptionKey(nil, []string{id}))
	}
	delete(grants, key)
	if update.Active && subscriptionMatchesAllowlist(update.ProductIDs, allow) {
		grants[key] = update.ExpiresAt
	}
	return grants
}

func polarSubscriptionKey(sub map[string]any, products []string) string {
	if id := stringValue(sub, "id"); id != "" {
		return "subscription:" + id
	}
	return "product:" + normalizeID(products[0])
}

func (g polarSubscriptionGrants) expiration() *time.Time {
	var latest *time.Time
	for _, expires := range g {
		if expires == nil {
			return nil
		}
		if latest == nil || expires.After(*latest) {
			latest = expires
		}
	}
	return latest
}

func (s *Server) resolveBillingWebhookUser(ctx context.Context, externalID, email string) (*models.User, error) {
	if v := strings.TrimSpace(externalID); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 {
			u, err := s.db.GetUserByID(ctx, id)
			if err == nil {
				return u, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		if strings.Contains(v, "@") {
			u, err := s.db.GetUserByEmail(ctx, v)
			if err == nil {
				return u, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		} else {
			u, err := s.db.GetUserByUsername(ctx, v)
			if err == nil {
				return u, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
	}

	if v := strings.TrimSpace(email); v != "" {
		u, err := s.db.GetUserByEmail(ctx, v)
		if err == nil {
			return u, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return nil, nil
}

func extractPolarEntitlementUpdate(eventType string, data map[string]any, productAllow map[string]struct{}) (polarEntitlementUpdate, bool, string) {
	eventType = strings.TrimSpace(eventType)
	customer := mapValue(data, "customer")
	email := firstNonEmpty(
		stringValue(customer, "email"),
		stringValue(data, "customer_email"),
		stringValue(data, "email"),
	)
	externalID := firstNonEmpty(
		stringValue(customer, "external_id"),
		stringValue(data, "external_id"),
		stringValue(data, "customer_external_id"),
	)
	customerID := firstNonEmpty(
		stringValue(customer, "id"),
		stringValue(data, "customer_id"),
	)
	if eventType == "" {
		return polarEntitlementUpdate{}, false, "missing event type"
	}
	if email == "" && externalID == "" {
		return polarEntitlementUpdate{}, false, "event missing customer identity"
	}

	update := polarEntitlementUpdate{
		EventType:  eventType,
		ExternalID: externalID,
		Email:      email,
		CustomerID: customerID,
	}

	switch {
	case eventType == "customer.state_changed":
		active, expiresAt, productIDs := activeFromPolarCustomerState(data, productAllow)
		update.Active = active
		update.ExpiresAt = expiresAt
		update.ProductIDs = productIDs
		update.MetadataJSON = marshalJSON(map[string]any{
			"event_type":  eventType,
			"email":       email,
			"external_id": externalID,
			"customer_id": customerID,
			"product_ids": productIDs,
		})
		return update, true, ""

	case strings.HasPrefix(eventType, "subscription."):
		subscription := mapValue(data, "subscription")
		if len(subscription) == 0 {
			subscription = data
		}
		productIDs := subscriptionProductIDs(subscription)
		if len(productAllow) > 0 && !subscriptionMatchesAllowlist(productIDs, productAllow) {
			return polarEntitlementUpdate{}, false, "subscription product does not match private-repo product allowlist"
		}
		active, known := subscriptionActive(subscription, eventType)
		if !known {
			return polarEntitlementUpdate{}, false, "subscription event has unknown active state"
		}
		update.Active = active
		update.ExpiresAt = firstParsedTime(
			subscription["current_period_end"],
			subscription["expires_at"],
			subscription["ends_at"],
		)
		update.ProductIDs = productIDs
		update.MetadataJSON = marshalJSON(map[string]any{
			"event_type":  eventType,
			"email":       email,
			"external_id": externalID,
			"customer_id": customerID,
			"product_ids": productIDs,
			"status":      firstNonEmpty(stringValue(subscription, "status"), stringValue(subscription, "state")),
		})
		return update, true, ""
	default:
		return polarEntitlementUpdate{}, false, "unsupported event type"
	}
}

func activeFromPolarCustomerState(data map[string]any, productAllow map[string]struct{}) (bool, *time.Time, []string) {
	activeSubs := arrayValue(data, "active_subscriptions")
	if len(activeSubs) == 0 {
		return false, nil, nil
	}
	productIDs := make([]string, 0)
	var expiresAt *time.Time
	seen := map[string]struct{}{}
	for _, raw := range activeSubs {
		sub, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		subProducts := subscriptionProductIDs(sub)
		if len(productAllow) > 0 && !subscriptionMatchesAllowlist(subProducts, productAllow) {
			continue
		}
		for _, id := range subProducts {
			n := normalizeID(id)
			if n == "" {
				continue
			}
			if _, exists := seen[n]; exists {
				continue
			}
			seen[n] = struct{}{}
			productIDs = append(productIDs, id)
		}
		if candidate := firstParsedTime(sub["current_period_end"], sub["expires_at"], sub["ends_at"]); candidate != nil {
			if expiresAt == nil || candidate.After(*expiresAt) {
				expiresAt = candidate
			}
		}
	}
	if len(productAllow) > 0 && len(productIDs) == 0 {
		return false, nil, nil
	}
	slices.Sort(productIDs)
	return true, expiresAt, productIDs
}

func subscriptionProductIDs(sub map[string]any) []string {
	ids := []string{
		stringValue(sub, "product_id"),
		stringValue(sub, "product_external_id"),
		stringValue(sub, "price_id"),
		stringValue(mapValue(sub, "product"), "id"),
		stringValue(mapValue(sub, "product"), "external_id"),
		stringValue(mapValue(sub, "price"), "id"),
		stringValue(mapValue(sub, "price"), "product_id"),
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		n := normalizeID(id)
		if n == "" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, id)
	}
	return out
}

func subscriptionMatchesAllowlist(productIDs []string, productAllow map[string]struct{}) bool {
	if len(productAllow) == 0 {
		return true
	}
	for _, id := range productIDs {
		if _, ok := productAllow[normalizeID(id)]; ok {
			return true
		}
	}
	return false
}

func subscriptionActive(sub map[string]any, eventType string) (bool, bool) {
	if value, ok := boolValue(sub, "active"); ok {
		return value, true
	}
	status := strings.ToLower(strings.TrimSpace(firstNonEmpty(
		stringValue(sub, "status"),
		stringValue(sub, "state"),
		strings.TrimPrefix(eventType, "subscription."),
	)))
	if status == "" {
		return false, false
	}
	switch status {
	case "active", "trialing", "trial", "created", "updated", "renewed", "resumed":
		return true, true
	case "canceled", "cancelled", "revoked", "expired", "ended", "terminated", "inactive", "paused", "past_due", "unpaid":
		return false, true
	default:
		return false, false
	}
}

func normalizeID(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func mapValue(src map[string]any, key string) map[string]any {
	if src == nil {
		return nil
	}
	v, ok := src[key]
	if !ok {
		return nil
	}
	out, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return out
}

func arrayValue(src map[string]any, key string) []any {
	if src == nil {
		return nil
	}
	v, ok := src[key]
	if !ok {
		return nil
	}
	out, ok := v.([]any)
	if !ok {
		return nil
	}
	return out
}

func stringValue(src map[string]any, key string) string {
	if src == nil {
		return ""
	}
	v, ok := src[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return strings.TrimSpace(t.String())
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strings.TrimSpace(strconv.FormatFloat(t, 'f', -1, 64))
	default:
		return ""
	}
}

func boolValue(src map[string]any, key string) (bool, bool) {
	if src == nil {
		return false, false
	}
	v, ok := src[key]
	if !ok || v == nil {
		return false, false
	}
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(t))
		if err != nil {
			return false, false
		}
		return parsed, true
	default:
		return false, false
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstParsedTime(values ...any) *time.Time {
	for _, value := range values {
		if parsed := parseAnyTime(value); parsed != nil {
			return parsed
		}
	}
	return nil
}

func parseAnyTime(value any) *time.Time {
	switch t := value.(type) {
	case time.Time:
		v := t.UTC()
		return &v
	case *time.Time:
		if t == nil {
			return nil
		}
		v := t.UTC()
		return &v
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return nil
		}
		if ts, err := time.Parse(time.RFC3339, s); err == nil {
			v := ts.UTC()
			return &v
		}
		if unix, err := strconv.ParseInt(s, 10, 64); err == nil {
			if unix > 1e12 {
				v := time.UnixMilli(unix).UTC()
				return &v
			}
			v := time.Unix(unix, 0).UTC()
			return &v
		}
	case float64:
		if t > 1e12 {
			v := time.UnixMilli(int64(t)).UTC()
			return &v
		}
		v := time.Unix(int64(t), 0).UTC()
		return &v
	case json.Number:
		if unix, err := t.Int64(); err == nil {
			if unix > 1e12 {
				v := time.UnixMilli(unix).UTC()
				return &v
			}
			v := time.Unix(unix, 0).UTC()
			return &v
		}
	}
	return nil
}

func marshalJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(data)
}

func verifyPolarWebhookSignature(secret string, payload []byte, headers http.Header, now time.Time) error {
	msgID := strings.TrimSpace(headers.Get(polarHeaderWebhookID))
	msgSignature := strings.TrimSpace(headers.Get(polarHeaderWebhookSignature))
	msgTimestamp := strings.TrimSpace(headers.Get(polarHeaderWebhookTimestamp))
	if msgID == "" || msgSignature == "" || msgTimestamp == "" {
		return errors.New("missing required signature headers")
	}

	tsUnix, err := strconv.ParseInt(msgTimestamp, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid webhook timestamp: %w", err)
	}
	ts := time.Unix(tsUnix, 0).UTC()
	if now.Sub(ts) > polarWebhookTimestampTolerance {
		return errors.New("webhook timestamp too old")
	}
	if ts.After(now.Add(polarWebhookTimestampTolerance)) {
		return errors.New("webhook timestamp too new")
	}

	key, err := decodePolarWebhookSecret(secret)
	if err != nil {
		return err
	}
	canonical := fmt.Sprintf("%s.%d.%s", msgID, ts.Unix(), payload)
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(canonical))
	expected := make([]byte, base64.StdEncoding.EncodedLen(h.Size()))
	base64.StdEncoding.Encode(expected, h.Sum(nil))

	for _, part := range strings.Fields(msgSignature) {
		version, sig, ok := strings.Cut(part, ",")
		if !ok || strings.TrimSpace(version) != "v1" {
			continue
		}
		if hmac.Equal([]byte(strings.TrimSpace(sig)), expected) {
			return nil
		}
	}
	return errors.New("no matching signature")
}

func decodePolarWebhookSecret(secret string) ([]byte, error) {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return nil, errors.New("missing webhook secret")
	}
	if strings.HasPrefix(trimmed, polarWebhookSecretPrefix) {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(trimmed, polarWebhookSecretPrefix))
		if err != nil {
			return nil, fmt.Errorf("invalid prefixed webhook secret: %w", err)
		}
		if len(decoded) == 0 {
			return nil, errors.New("empty webhook secret")
		}
		return decoded, nil
	}
	return []byte(trimmed), nil
}
