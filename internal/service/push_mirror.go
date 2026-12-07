package service

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/gitinterop"
	"github.com/odvcencio/orchard/internal/models"
)

// PushMirrorService manages outbound Git Smart HTTP push mirrors (e.g. GitHub)
// and automatically syncs them when refs are pushed to Orchard.
type PushMirrorService struct {
	db           database.DB
	repoSvc      *RepoService
	httpClient   *http.Client
	secretBox    *SecretBox
	allowPrivate bool
	syncLocks    sync.Map // map[int64]*sync.Mutex (per-repo serialization)
}

func NewPushMirrorService(db database.DB, repoSvc *RepoService) *PushMirrorService {
	return &PushMirrorService{
		db:         db,
		repoSvc:    repoSvc,
		httpClient: NewOutboundHTTPClient(2*time.Minute, false),
	}
}

func (s *PushMirrorService) SetEncryptionSecret(secret string) {
	s.secretBox = NewSecretBox(secret)
}

func (s *PushMirrorService) SetAllowPrivateOutbound(allow bool) {
	s.allowPrivate = allow
	s.httpClient = NewOutboundHTTPClient(2*time.Minute, allow)
}

func (s *PushMirrorService) SetHTTPClient(c *http.Client) {
	if c != nil {
		s.httpClient = c
		// Custom test clients (e.g. httptest.Server on 127.0.0.1) imply local test destinations.
		s.allowPrivate = true
	}
}

func validateMirrorURL(raw string, hasCredentials, allowPrivate bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("remote_url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid remote_url: %w", err)
	}
	if u.User != nil {
		return "", fmt.Errorf("embed credentials via auth_token, not in remote_url")
	}
	requireHTTPS := hasCredentials && !allowPrivate
	if err := ValidateOutboundURL(trimmed, requireHTTPS, allowPrivate); err != nil {
		return "", fmt.Errorf("remote_url: %w", err)
	}
	cleaned := strings.TrimRight(trimmed, "/")
	if !strings.HasSuffix(cleaned, ".git") {
		cleaned += ".git"
	}
	return cleaned, nil
}

func (s *PushMirrorService) CreateMirror(ctx context.Context, mirror *models.PushMirror) error {
	rawToken := strings.TrimSpace(mirror.AuthToken)
	cleanedURL, err := validateMirrorURL(mirror.RemoteURL, rawToken != "", s.allowPrivate)
	if err != nil {
		return err
	}
	mirror.RemoteURL = cleanedURL
	if rawToken != "" && s.secretBox != nil {
		enc, err := s.secretBox.Encrypt(rawToken)
		if err != nil {
			return fmt.Errorf("encrypt mirror token: %w", err)
		}
		mirror.AuthToken = enc
	} else {
		mirror.AuthToken = rawToken
	}
	mirror.LastStatus = "pending"
	mirror.LastError = ""
	return s.db.CreatePushMirror(ctx, mirror)
}

func (s *PushMirrorService) ListMirrors(ctx context.Context, repoID int64) ([]models.PushMirror, error) {
	return s.db.ListPushMirrors(ctx, repoID)
}

func (s *PushMirrorService) GetMirror(ctx context.Context, repoID, id int64) (*models.PushMirror, error) {
	return s.db.GetPushMirror(ctx, repoID, id)
}

func (s *PushMirrorService) DeleteMirror(ctx context.Context, repoID, id int64) error {
	return s.db.DeletePushMirror(ctx, repoID, id)
}

func (s *PushMirrorService) repoLock(repoID int64) *sync.Mutex {
	v, _ := s.syncLocks.LoadOrStore(repoID, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// SyncMirror pushes all local heads/* and tags/* refs for owner/repo to one
// configured mirror and persists the sync result.
func (s *PushMirrorService) SyncMirror(ctx context.Context, owner, repo string, repoID, mirrorID int64) (gitinterop.PushMirrorStats, error) {
	mu := s.repoLock(repoID)
	mu.Lock()
	defer mu.Unlock()

	mirror, err := s.db.GetPushMirror(ctx, repoID, mirrorID)
	if err != nil {
		return gitinterop.PushMirrorStats{}, err
	}
	return s.syncOneLocked(ctx, owner, repo, mirror)
}

// SyncRepoAsync mirrors all enabled sync_on_push targets for owner/repo in a
// detached background goroutine (safe to invoke from post-push hooks).
func (s *PushMirrorService) SyncRepoAsync(repoID int64, owner, repo string) {
	s.SyncRepoAsyncWithContext(context.Background(), repoID, owner, repo)
}

// SyncRepoAsyncWithContext mirrors all enabled sync_on_push targets while
// preserving tenant context from parentCtx and starting the sync timeout only
// after the per-repository sync lock is acquired.
func (s *PushMirrorService) SyncRepoAsyncWithContext(parentCtx context.Context, repoID int64, owner, repo string) {
	if s == nil || s.db == nil || s.repoSvc == nil {
		return
	}
	baseCtx := context.Background()
	if tenantID, ok := database.TenantIDFromContext(parentCtx); ok {
		baseCtx = database.WithTenantID(baseCtx, tenantID)
	}
	go func() {
		mu := s.repoLock(repoID)
		mu.Lock()
		defer mu.Unlock()

		ctx, cancel := context.WithTimeout(baseCtx, 3*time.Minute)
		defer cancel()

		mirrors, err := s.db.ListPushMirrors(ctx, repoID)
		if err != nil || len(mirrors) == 0 {
			return
		}
		for i := range mirrors {
			m := &mirrors[i]
			if !m.Enabled || !m.SyncOnPush {
				continue
			}
			stats, syncErr := s.syncOneLocked(ctx, owner, repo, m)
			if syncErr != nil {
				slog.Warn("push mirror sync failed", "owner", owner, "repo", repo, "mirror_id", m.ID, "remote", m.RemoteURL, "error", syncErr)
			} else {
				slog.Info("push mirror synced", "owner", owner, "repo", repo, "mirror_id", m.ID, "remote", m.RemoteURL, "refs_updated", stats.RefsUpdated, "objects", stats.ObjectsPushed, "up_to_date", stats.UpToDate)
			}
		}
	}()
}

func (s *PushMirrorService) syncOneLocked(ctx context.Context, owner, repo string, mirror *models.PushMirror) (gitinterop.PushMirrorStats, error) {
	store, err := s.repoSvc.OpenExistingStoreByID(ctx, mirror.RepoID)
	if err != nil {
		_ = s.db.UpdatePushMirrorSyncStatus(ctx, mirror.ID, "error", err.Error(), time.Now().UTC())
		return gitinterop.PushMirrorStats{}, err
	}
	authToken := mirror.AuthToken
	if s.secretBox != nil {
		decrypted, decErr := s.secretBox.Decrypt(mirror.AuthToken)
		if decErr != nil {
			_ = s.db.UpdatePushMirrorSyncStatus(ctx, mirror.ID, "error", "failed to decrypt mirror token", time.Now().UTC())
			return gitinterop.PushMirrorStats{}, decErr
		}
		authToken = decrypted
	}
	stats, err := gitinterop.PushMirrorToRemote(ctx, store, s.db, mirror.RepoID, mirror.RemoteURL, authToken, s.httpClient)
	now := time.Now().UTC()
	if err != nil {
		errText := err.Error()
		if len(errText) > 500 {
			errText = errText[:500]
		}
		_ = s.db.UpdatePushMirrorSyncStatus(ctx, mirror.ID, "error", errText, now)
		return gitinterop.PushMirrorStats{}, err
	}
	_ = s.db.UpdatePushMirrorSyncStatus(ctx, mirror.ID, "ok", "", now)
	return stats, nil
}
