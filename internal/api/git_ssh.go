package api

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/gitinterop"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/service"
	"golang.org/x/crypto/ssh"
)

func (s *Server) NewGitSSHServer(signers []ssh.Signer) (*gitinterop.SSHServer, error) {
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

	sshServer, err := gitinterop.NewSSHServer(
		signers,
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
		s.authenticateGitSSHPublicKey,
		s.authorizeGitSSHRepoAccess,
		indexByRepoID,
	)
	if err != nil {
		return nil, err
	}

	sshServer.SetRefUpdateValidator(func(ctx context.Context, owner, repo string, repoID int64, refName string, oldHash, newHash object.Hash) error {
		return s.validateProtectedRefUpdate(ctx, repoID, refName, oldHash, newHash)
	})
	sshServer.SetPostRefUpdateHook(func(ctx context.Context, owner, repo string, repoID int64, refName string, newHash object.Hash) {
		if strings.HasPrefix(refName, "tags/") {
			s.pushMirrorSvc.SyncRepoAsync(repoID, owner, repo)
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
		scanBaseCtx := context.Background()
		if tenantID, ok := database.TenantIDFromContext(ctx); ok && tenantID != "" {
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

	return sshServer, nil
}

func (s *Server) authenticateGitSSHPublicKey(ctx context.Context, sshUser string, pubKey ssh.PublicKey) (int64, string, error) {
	storedKey, err := s.db.GetSSHKeyByFingerprint(ctx, ssh.FingerprintSHA256(pubKey))
	if err != nil {
		return 0, "", errors.New("unknown ssh key")
	}

	user, err := s.db.GetUserByID(ctx, storedKey.UserID)
	if err != nil {
		return 0, "", errors.New("ssh key owner not found")
	}

	configuredUser := strings.TrimSpace(s.gitSSHUser)
	if configuredUser == "" {
		configuredUser = "git"
	}
	sshUser = strings.TrimSpace(sshUser)
	if sshUser != "" && !strings.EqualFold(sshUser, configuredUser) && !strings.EqualFold(sshUser, user.Username) {
		return 0, "", errors.New("ssh username is not allowed for this key")
	}

	return user.ID, user.Username, nil
}

func (s *Server) authorizeGitSSHRepoAccess(ctx context.Context, owner, repo string, claims *auth.Claims, write bool) error {
	if claims == nil {
		return errors.New("authentication required")
	}

	repoModel, err := s.repoSvc.Get(ctx, owner, repo)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("repository not found")
		}
		return errors.New("repository lookup failed")
	}

	user, err := s.db.GetUserByID(ctx, claims.UserID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("invalid user")
		}
		return errors.New("user lookup failed")
	}

	if write {
		ready, reasons, err := s.accountOnboardingStatus(ctx, user.ID)
		if err != nil {
			return errors.New("authorization failed")
		}
		if !ready {
			return errors.New(formatOnboardingReasons(reasons))
		}
	}

	allowed, err := s.userHasRepoAccess(ctx, repoModel, user.ID, write)
	if err != nil {
		return errors.New("authorization failed")
	}
	if !allowed {
		return errors.New("forbidden")
	}

	return nil
}
