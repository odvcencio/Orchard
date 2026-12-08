package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	gitdiff "github.com/odvcencio/graft/pkg/diff"
	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/graft/pkg/pqc"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
)

type webhookDB interface {
	database.WebhookStore
	database.RepoStore
}

type WebhookService struct {
	db                   webhookDB
	client               *http.Client
	allowPrivateOutbound bool
	pqcMu                sync.RWMutex
	pqcKey               *pqc.HybridPrivateKey
}

const (
	webhookJobStatusQueued     = "queued"
	webhookJobStatusInProgress = "in_progress"
	webhookJobStatusDelivered  = "delivered"
	webhookJobStatusFailed     = "failed"
	webhookMaxAttempts         = 3
)

func NewWebhookService(db webhookDB) *WebhookService {
	pqcKey, _, _ := pqc.GenerateHybridKeypair()
	return &WebhookService{
		db:     db,
		client: NewOutboundHTTPClient(5*time.Second, false),
		pqcKey: pqcKey,
	}
}

// SetAllowPrivateOutbound controls whether webhook URLs may target loopback or
// private/link-local addresses (disabled by default to prevent SSRF).
func (s *WebhookService) SetAllowPrivateOutbound(allow bool) {
	s.allowPrivateOutbound = allow
	s.client = NewOutboundHTTPClient(5*time.Second, allow)
}

// InitPQCKey loads a persisted webhook PQC signing key from keyPath, or
// generates and persists one atomically (mode 0600) so webhook receivers can
// pin Orchard's FIPS 204 Hybrid Ed25519 + ML-DSA-65 public key across restarts.
func (s *WebhookService) InitPQCKey(keyPath string) error {
	if strings.TrimSpace(keyPath) == "" {
		return nil
	}
	if data, err := os.ReadFile(keyPath); err == nil {
		key, parseErr := pqc.ParsePrivateKeyPEM(data)
		if parseErr != nil {
			return fmt.Errorf("parse webhook PQC signing key %q: %w", keyPath, parseErr)
		}
		s.pqcMu.Lock()
		s.pqcKey = key
		s.pqcMu.Unlock()
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read webhook PQC signing key %q: %w", keyPath, err)
	}

	key, _, err := pqc.GenerateHybridKeypair()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o755); err != nil {
		return fmt.Errorf("mkdir webhook PQC key dir: %w", err)
	}
	// Create exclusively with O_EXCL so concurrent replicas never overwrite each
	// other's signing identity; if another replica won, reload the winning key.
	f, createErr := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if createErr != nil {
		if errors.Is(createErr, os.ErrExist) {
			data, readErr := os.ReadFile(keyPath)
			if readErr != nil {
				return fmt.Errorf("reload concurrent webhook PQC key %q: %w", keyPath, readErr)
			}
			winner, parseErr := pqc.ParsePrivateKeyPEM(data)
			if parseErr != nil {
				return fmt.Errorf("parse concurrent webhook PQC key %q: %w", keyPath, parseErr)
			}
			s.pqcMu.Lock()
			s.pqcKey = winner
			s.pqcMu.Unlock()
			return nil
		}
		return fmt.Errorf("create webhook PQC key %q: %w", keyPath, createErr)
	}
	pemBytes := key.MarshalPEM()
	if _, err := f.Write(pemBytes); err != nil {
		_ = f.Close()
		_ = os.Remove(keyPath)
		return fmt.Errorf("write webhook PQC key %q: %w", keyPath, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(keyPath)
		return fmt.Errorf("sync webhook PQC key %q: %w", keyPath, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close webhook PQC key %q: %w", keyPath, err)
	}
	if d, err := os.Open(filepath.Dir(keyPath)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	s.pqcMu.Lock()
	s.pqcKey = key
	s.pqcMu.Unlock()
	return nil
}

// PQCPublicKeyLine returns Orchard's webhook PQC public key in authorized_keys format.
func (s *WebhookService) PQCPublicKeyLine() string {
	s.pqcMu.RLock()
	k := s.pqcKey
	s.pqcMu.RUnlock()
	if k == nil {
		return ""
	}
	return strings.TrimSpace(string(k.Public().MarshalAuthorized()))
}

// PQCFingerprint returns the PQC-SHA256 fingerprint of Orchard's webhook signing key.
func (s *WebhookService) PQCFingerprint() string {
	s.pqcMu.RLock()
	k := s.pqcKey
	s.pqcMu.RUnlock()
	if k == nil {
		return ""
	}
	return k.Public().Fingerprint()
}

func (s *WebhookService) CreateWebhook(ctx context.Context, hook *models.Webhook) error {
	hook.URL = strings.TrimSpace(hook.URL)
	if hook.URL == "" {
		return fmt.Errorf("url is required")
	}
	if err := ValidateOutboundURL(hook.URL, false, s.allowPrivateOutbound); err != nil {
		return fmt.Errorf("invalid webhook url: %w", err)
	}
	hook.Events = normalizeWebhookEvents(hook.Events)
	hook.EventsCSV = strings.Join(hook.Events, ",")
	if hook.EventsCSV == "" {
		hook.EventsCSV = "*"
	}
	if err := s.db.CreateWebhook(ctx, hook); err != nil {
		return err
	}
	hook.Events = parseWebhookEvents(hook.EventsCSV)
	return nil
}

func (s *WebhookService) GetWebhook(ctx context.Context, repoID, webhookID int64) (*models.Webhook, error) {
	hook, err := s.db.GetWebhook(ctx, repoID, webhookID)
	if err != nil {
		return nil, err
	}
	hook.Events = parseWebhookEvents(hook.EventsCSV)
	return hook, nil
}

func (s *WebhookService) ListWebhooks(ctx context.Context, repoID int64) ([]models.Webhook, error) {
	hooks, err := s.db.ListWebhooks(ctx, repoID)
	if err != nil {
		return nil, err
	}
	for i := range hooks {
		hooks[i].Events = parseWebhookEvents(hooks[i].EventsCSV)
	}
	return hooks, nil
}

func (s *WebhookService) ListWebhooksPage(ctx context.Context, repoID int64, page, perPage int) ([]models.Webhook, error) {
	limit, offset := normalizePage(page, perPage, 50, 200)
	hooks, err := s.db.ListWebhooksPage(ctx, repoID, limit, offset)
	if err != nil {
		return nil, err
	}
	for i := range hooks {
		hooks[i].Events = parseWebhookEvents(hooks[i].EventsCSV)
	}
	return hooks, nil
}

func (s *WebhookService) DeleteWebhook(ctx context.Context, repoID, webhookID int64) error {
	return s.db.DeleteWebhook(ctx, repoID, webhookID)
}

func (s *WebhookService) ListWebhookDeliveries(ctx context.Context, repoID, webhookID int64) ([]models.WebhookDelivery, error) {
	return s.db.ListWebhookDeliveries(ctx, repoID, webhookID)
}

func (s *WebhookService) ListWebhookDeliveriesPage(ctx context.Context, repoID, webhookID int64, page, perPage int) ([]models.WebhookDelivery, error) {
	limit, offset := normalizePage(page, perPage, 50, 200)
	return s.db.ListWebhookDeliveriesPage(ctx, repoID, webhookID, limit, offset)
}

func (s *WebhookService) Redeliver(ctx context.Context, repoID, webhookID, deliveryID int64) (*models.WebhookDelivery, error) {
	hook, err := s.db.GetWebhook(ctx, repoID, webhookID)
	if err != nil {
		return nil, err
	}
	prev, err := s.db.GetWebhookDelivery(ctx, repoID, webhookID, deliveryID)
	if err != nil {
		return nil, err
	}
	return s.deliverWithRetry(ctx, hook, prev.Event, []byte(prev.RequestBody), &prev.ID)
}

func (s *WebhookService) PingWebhook(ctx context.Context, repoID, webhookID int64) (*models.WebhookDelivery, error) {
	hook, err := s.db.GetWebhook(ctx, repoID, webhookID)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"zen":        "Keep it logically awesome.",
		"hook_id":    hook.ID,
		"repo_id":    repoID,
		"active":     hook.Active,
		"emitted_at": time.Now().UTC().Format(time.RFC3339),
	}
	body, _ := json.Marshal(payload)
	return s.deliverWithRetry(ctx, hook, "ping", body, nil)
}

func (s *WebhookService) EmitPullRequestEvent(ctx context.Context, repoID int64, action string, pr *models.PullRequest) error {
	payload := map[string]any{
		"action": action,
		"number": pr.Number,
		"pull_request": map[string]any{
			"id":            pr.ID,
			"number":        pr.Number,
			"title":         pr.Title,
			"body":          pr.Body,
			"state":         pr.State,
			"is_draft":      pr.IsDraft,
			"author_id":     pr.AuthorID,
			"author_name":   pr.AuthorName,
			"source_branch": pr.SourceBranch,
			"target_branch": pr.TargetBranch,
			"merge_commit":  pr.MergeCommit,
			"merge_method":  pr.MergeMethod,
			"created_at":    pr.CreatedAt,
			"merged_at":     pr.MergedAt,
		},
		"entities_changed":  []map[string]string{},
		"entities_added":    0,
		"entities_removed":  0,
		"entities_modified": 0,
	}
	if summary, err := s.computePREntityChanges(ctx, repoID, pr); err == nil {
		payload["entities_changed"] = summary.Changes
		payload["entities_added"] = summary.Added
		payload["entities_removed"] = summary.Removed
		payload["entities_modified"] = summary.Modified
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.enqueueRepoEvent(ctx, repoID, "pull_request", body)
}

type prEntityChangeSummary struct {
	Changes  []map[string]string
	Added    int
	Removed  int
	Modified int
}

func (s *WebhookService) computePREntityChanges(ctx context.Context, repoID int64, pr *models.PullRequest) (*prEntityChangeSummary, error) {
	repo, err := s.db.GetRepositoryByID(ctx, repoID)
	if err != nil {
		return nil, err
	}
	if repo.StoragePath == "" || repo.StoragePath == "pending" {
		return nil, fmt.Errorf("repo storage path unavailable")
	}
	store, err := gotstore.Open(repo.StoragePath)
	if err != nil {
		return nil, err
	}

	srcHash, err := store.Refs.Get("heads/" + pr.SourceBranch)
	if err != nil {
		return nil, err
	}
	tgtHash, err := store.Refs.Get("heads/" + pr.TargetBranch)
	if err != nil {
		return nil, err
	}
	srcCommit, err := store.Objects.ReadCommit(srcHash)
	if err != nil {
		return nil, err
	}
	tgtCommit, err := store.Objects.ReadCommit(tgtHash)
	if err != nil {
		return nil, err
	}

	srcFiles, err := flattenTree(store.Objects, srcCommit.TreeHash, "")
	if err != nil {
		return nil, err
	}
	tgtFiles, err := flattenTree(store.Objects, tgtCommit.TreeHash, "")
	if err != nil {
		return nil, err
	}

	srcMap := make(map[string]FileEntry, len(srcFiles))
	for _, f := range srcFiles {
		srcMap[f.Path] = f
	}
	tgtMap := make(map[string]FileEntry, len(tgtFiles))
	for _, f := range tgtFiles {
		tgtMap[f.Path] = f
	}

	pathSet := make(map[string]struct{}, len(srcMap)+len(tgtMap))
	for path, srcEntry := range srcMap {
		if tgtEntry, ok := tgtMap[path]; !ok || tgtEntry.BlobHash != srcEntry.BlobHash {
			pathSet[path] = struct{}{}
		}
	}
	for path := range tgtMap {
		if _, ok := srcMap[path]; !ok {
			pathSet[path] = struct{}{}
		}
	}

	paths := make([]string, 0, len(pathSet))
	for path := range pathSet {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	summary := &prEntityChangeSummary{
		Changes: make([]map[string]string, 0),
	}
	for _, path := range paths {
		srcEntry, hasSrc := srcMap[path]
		tgtEntry, hasTgt := tgtMap[path]
		var srcData, tgtData []byte
		if hasSrc && srcEntry.BlobHash != "" {
			srcData, err = readBlobData(store.Objects, object.Hash(srcEntry.BlobHash))
			if err != nil {
				continue
			}
		}
		if hasTgt && tgtEntry.BlobHash != "" {
			tgtData, err = readBlobData(store.Objects, object.Hash(tgtEntry.BlobHash))
			if err != nil {
				continue
			}
		}
		fd, err := gitdiff.DiffFiles(path, tgtData, srcData)
		if err != nil {
			continue
		}
		for _, c := range fd.Changes {
			changeType := changeTypeNames[c.Type]
			switch changeType {
			case "added":
				summary.Added++
			case "removed":
				summary.Removed++
			case "modified":
				summary.Modified++
			}
			summary.Changes = append(summary.Changes, map[string]string{
				"file": path,
				"type": changeType,
				"key":  c.Key,
			})
		}
	}
	return summary, nil
}

// PushRefUpdate describes a single ref change in a push event.
type PushRefUpdate struct {
	Name string `json:"name"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

// EmitPushEvent enqueues a "push" webhook delivery for all active webhooks
// subscribed to the push (or wildcard) event on the given repo.
// pusherUsername and pusherUserID identify who performed the push.
// refs lists the ref updates that occurred.
func (s *WebhookService) EmitPushEvent(ctx context.Context, repoID int64, owner, repoName, pusherUsername string, pusherUserID int64, refs []PushRefUpdate) error {
	type repoInfo struct {
		Owner string `json:"owner"`
		Name  string `json:"name"`
	}
	type pusherInfo struct {
		Username string `json:"username"`
		UserID   int64  `json:"user_id"`
	}
	payload := struct {
		Hook   string          `json:"hook"`
		Repo   repoInfo        `json:"repo"`
		Pusher pusherInfo      `json:"pusher"`
		Refs   []PushRefUpdate `json:"refs"`
	}{
		Hook:   "post-receive",
		Repo:   repoInfo{Owner: owner, Name: repoName},
		Pusher: pusherInfo{Username: pusherUsername, UserID: pusherUserID},
		Refs:   refs,
	}
	if payload.Refs == nil {
		payload.Refs = []PushRefUpdate{}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.enqueueRepoEvent(ctx, repoID, "push", body)
}

func (s *WebhookService) EmitIssueEvent(ctx context.Context, repoID int64, action string, number int, title, body, state string) error {
	payload := map[string]any{
		"action": action,
		"number": number,
		"issue": map[string]any{
			"number": number,
			"title":  title,
			"body":   body,
			"state":  state,
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.enqueueRepoEvent(ctx, repoID, "issues", data)
}

func (s *WebhookService) enqueueRepoEvent(ctx context.Context, repoID int64, event string, body []byte) error {
	hooks, err := s.db.ListWebhooks(ctx, repoID)
	if err != nil {
		return err
	}
	for i := range hooks {
		h := hooks[i]
		if !h.Active {
			continue
		}
		if !webhookEventMatches(h.EventsCSV, event) {
			continue
		}
		if err := s.enqueueWebhookDelivery(ctx, &h, event, body, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *WebhookService) enqueueWebhookDelivery(ctx context.Context, hook *models.Webhook, event string, body []byte, redeliveryOf *int64) error {
	job := &models.WebhookDeliveryJob{
		RepoID:         hook.RepoID,
		WebhookID:      hook.ID,
		Event:          event,
		DeliveryUID:    randomDeliveryUID(),
		RequestBody:    string(body),
		RedeliveryOfID: redeliveryOf,
		Status:         webhookJobStatusQueued,
		MaxAttempts:    webhookMaxAttempts,
		NextAttemptAt:  time.Now().UTC(),
	}
	return s.db.EnqueueWebhookDeliveryJob(ctx, job)
}

func (s *WebhookService) deliverWithRetry(ctx context.Context, hook *models.Webhook, event string, body []byte, redeliveryOf *int64) (*models.WebhookDelivery, error) {
	deliveryUID := randomDeliveryUID()
	var last *models.WebhookDelivery

	for attempt := 1; attempt <= webhookMaxAttempts; attempt++ {
		delivery, err := s.deliverAttempt(ctx, hook, event, body, deliveryUID, attempt, redeliveryOf)
		if delivery != nil {
			last = delivery
		}
		if err == nil {
			return delivery, nil
		}
		if attempt < webhookMaxAttempts {
			time.Sleep(webhookRetryDelay(attempt))
		}
	}

	if last == nil {
		return nil, fmt.Errorf("delivery failed")
	}
	return last, fmt.Errorf("delivery failed after retries: %s", last.Error)
}

func (s *WebhookService) deliverAttempt(ctx context.Context, hook *models.Webhook, event string, body []byte, deliveryUID string, attempt int, redeliveryOf *int64) (*models.WebhookDelivery, error) {
	start := time.Now()
	statusCode := 0
	respBody := ""
	errText := ""
	success := false

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook.URL, bytes.NewReader(body))
	if err != nil {
		errText = err.Error()
	} else {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "orchard-webhook/1.0")
		req.Header.Set("X-Orchard-Event", event)
		req.Header.Set("X-Orchard-Delivery", deliveryUID)
		if hook.Secret != "" {
			req.Header.Set("X-Hub-Signature-256", signBody(hook.Secret, body))
		}
		s.pqcMu.RLock()
		pqcKey := s.pqcKey
		s.pqcMu.RUnlock()
		if pqcKey != nil {
			if pqcSig, sigErr := pqcKey.Sign(body); sigErr == nil {
				req.Header.Set("X-Orchard-Signature-PQC", pqcSig)
				req.Header.Set("X-Orchard-Signature-PQC-Fingerprint", pqcKey.Public().Fingerprint())
			}
		}

		resp, err := s.client.Do(req)
		if err != nil {
			errText = err.Error()
		} else {
			statusCode = resp.StatusCode
			respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
			resp.Body.Close()
			respBody = string(respBytes)
			success = statusCode >= 200 && statusCode < 300
			if !success && errText == "" {
				errText = fmt.Sprintf("unexpected status code %d", statusCode)
			}
		}
	}

	delivery := &models.WebhookDelivery{
		RepoID:         hook.RepoID,
		WebhookID:      hook.ID,
		Event:          event,
		DeliveryUID:    deliveryUID,
		Attempt:        attempt,
		StatusCode:     statusCode,
		Success:        success,
		Error:          errText,
		RequestBody:    string(body),
		ResponseBody:   respBody,
		DurationMS:     time.Since(start).Milliseconds(),
		RedeliveryOfID: redeliveryOf,
	}
	if err := s.db.CreateWebhookDelivery(ctx, delivery); err != nil {
		return nil, err
	}
	if success {
		return delivery, nil
	}
	return delivery, fmt.Errorf("delivery failed: %s", errText)
}

func webhookRetryDelay(attempt int) time.Duration {
	if attempt <= 0 {
		return time.Second
	}
	return time.Duration(1<<uint(attempt-1)) * time.Second
}

func normalizeWebhookEvents(events []string) []string {
	if len(events) == 0 {
		return []string{"*"}
	}
	seen := make(map[string]bool, len(events))
	out := make([]string, 0, len(events))
	for _, e := range events {
		e = strings.TrimSpace(strings.ToLower(e))
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
	}
	if len(out) == 0 {
		return []string{"*"}
	}
	return out
}

func parseWebhookEvents(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return []string{"*"}
	}
	return normalizeWebhookEvents(strings.Split(csv, ","))
}

func webhookEventMatches(eventsCSV, event string) bool {
	events := parseWebhookEvents(eventsCSV)
	event = strings.TrimSpace(strings.ToLower(event))
	for _, e := range events {
		if e == "*" || e == event {
			return true
		}
	}
	return false
}

func signBody(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func randomDeliveryUID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("orchard-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
