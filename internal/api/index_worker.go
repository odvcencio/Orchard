package api

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/jobs"
	"github.com/odvcencio/orchard/internal/models"
	"golang.org/x/sync/errgroup"
)

const (
	defaultIndexWorkerStopTimeout = 5 * time.Second
)

func (s *Server) newIndexWorker(workerCount int, pollInterval time.Duration) *jobs.WorkerPool {
	return jobs.NewWorkerPool(s.indexQueue, s.processIndexingJob, jobs.WorkerPoolOptions{
		Workers:      workerCount,
		PollInterval: pollInterval,
		Logger:       slog.Default(),
	})
}

func (s *Server) processIndexingJob(ctx context.Context, job *models.IndexingJob) error {
	if job == nil {
		return fmt.Errorf("indexing job is nil")
	}
	if job.JobType != models.IndexJobTypeCommitIndex {
		return fmt.Errorf("unsupported indexing job type %q", job.JobType)
	}

	commitHash := object.Hash(strings.TrimSpace(job.CommitHash))
	if commitHash == "" {
		return fmt.Errorf("commit hash is required")
	}

	if tenantID := strings.TrimSpace(job.TenantID); tenantID != "" {
		ctx = database.WithTenantID(ctx, tenantID)
	}
	store, err := s.repoSvc.OpenStoreByID(ctx, job.RepoID)
	if err != nil {
		return err
	}

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return s.lineageSvc.IndexCommit(ctx, job.RepoID, store, commitHash) })
	g.Go(func() error { return s.codeIntelSvc.EnsureCommitIndexed(ctx, job.RepoID, store, "", commitHash) })
	return g.Wait()
}

func (s *Server) StartBackgroundWorkers(ctx context.Context) error {
	s.startMaintenanceLoop(ctx)
	if s.asyncIndex && s.indexWorker != nil {
		if err := s.indexWorker.Start(ctx); err != nil {
			_ = s.stopMaintenanceLoop(context.Background())
			return err
		}
	}
	return nil
}

func (s *Server) StopBackgroundWorkers(ctx context.Context) error {
	var stopErr error
	if s.indexWorker == nil {
		goto maintenance
	}
	if err := s.indexWorker.Stop(ctx); err != nil {
		stopErr = err
	}

maintenance:
	if err := s.stopMaintenanceLoop(ctx); err != nil && stopErr == nil {
		stopErr = err
	}
	return stopErr
}

func (s *Server) StopBackgroundWorkersNow() {
	stopCtx, cancel := context.WithTimeout(context.Background(), defaultIndexWorkerStopTimeout)
	defer cancel()
	if err := s.StopBackgroundWorkers(stopCtx); err != nil {
		slog.Warn("stop background workers", "error", err)
	}
}
