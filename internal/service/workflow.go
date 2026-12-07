package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/odvcencio/orchard/internal/models"
)

const (
	WorkflowTriggerCheckRun  = "check_run"
	WorkflowTriggerDispatch  = "workflow_dispatch"
	WorkflowTriggerRerun     = "workflow_rerun"
	WorkflowTriggerScheduled = "scheduled"
)

func workflowRunSyncKey(repoID int64, workflowID *int64, workflowName, trigger string, runNumber, attempt int) string {
	workflowPart := strings.TrimSpace(workflowName)
	if workflowID != nil {
		workflowPart = fmt.Sprintf("workflow-%d", *workflowID)
	}
	if workflowPart == "" {
		workflowPart = "workflow"
	}
	triggerPart := strings.TrimSpace(trigger)
	if triggerPart == "" {
		triggerPart = "run"
	}
	return fmt.Sprintf("repo-%d:%s:%s:%d:%d", repoID, workflowPart, triggerPart, runNumber, attempt)
}

func (s *PRService) ListRepoWorkflows(ctx context.Context, repoID int64) ([]models.RepoWorkflow, error) {
	return s.db.ListRepoWorkflows(ctx, repoID)
}

func (s *PRService) CreateRepoWorkflow(ctx context.Context, workflow *models.RepoWorkflow) error {
	workflow.Name = strings.TrimSpace(workflow.Name)
	workflow.Slug = strings.TrimSpace(workflow.Slug)
	if workflow.Slug == "" {
		workflow.Slug = models.NormalizeWorkflowSlug(workflow.Name)
	}
	if workflow.Slug == "" {
		return fmt.Errorf("workflow slug is required")
	}
	if workflow.Name == "" {
		workflow.Name = workflow.Slug
	}
	return s.db.CreateRepoWorkflow(ctx, workflow)
}

func (s *PRService) GetRepoWorkflow(ctx context.Context, repoID, workflowID int64) (*models.RepoWorkflow, error) {
	return s.db.GetRepoWorkflow(ctx, repoID, workflowID)
}

func (s *PRService) ListWorkflowRuns(ctx context.Context, repoID int64, page, perPage int) ([]models.WorkflowRun, error) {
	limit, offset := normalizePage(page, perPage, 50, 200)
	return s.db.ListWorkflowRunsPage(ctx, repoID, limit, offset)
}

func (s *PRService) GetWorkflowRun(ctx context.Context, repoID, runID int64) (*models.WorkflowRun, error) {
	return s.db.GetWorkflowRun(ctx, repoID, runID)
}

func (s *PRService) DispatchWorkflow(ctx context.Context, workflow *models.RepoWorkflow, requestedByUserID int64, ref string) (*models.WorkflowRun, error) {
	if workflow == nil {
		return nil, fmt.Errorf("workflow not found")
	}
	if !workflow.Enabled {
		return nil, fmt.Errorf("workflow is disabled")
	}
	if !workflow.AllowManualDispatch {
		return nil, fmt.Errorf("manual dispatch is disabled")
	}
	if strings.TrimSpace(ref) == "" {
		ref = workflow.DefaultRef
	}
	run := &models.WorkflowRun{
		RepoID:            workflow.RepoID,
		WorkflowID:        &workflow.ID,
		WorkflowName:      workflow.Name,
		Trigger:           WorkflowTriggerDispatch,
		Status:            "queued",
		Ref:               strings.TrimSpace(ref),
		RequestedByUserID: &requestedByUserID,
		Attempt:           1,
	}
	if err := s.db.CreateWorkflowRun(ctx, run); err != nil {
		return nil, err
	}
	return run, nil
}

func (s *PRService) RerunWorkflowRun(ctx context.Context, repoID, runID, requestedByUserID int64) (*models.WorkflowRun, error) {
	existing, err := s.db.GetWorkflowRun(ctx, repoID, runID)
	if err != nil {
		return nil, err
	}
	if existing.WorkflowID != nil {
		workflow, err := s.db.GetRepoWorkflow(ctx, repoID, *existing.WorkflowID)
		if err != nil {
			return nil, err
		}
		if !workflow.Enabled {
			return nil, fmt.Errorf("workflow is disabled")
		}
	}
	attempt := existing.Attempt + 1
	run := &models.WorkflowRun{
		RepoID:            existing.RepoID,
		WorkflowID:        existing.WorkflowID,
		WorkflowName:      existing.WorkflowName,
		Trigger:           WorkflowTriggerRerun,
		Status:            "queued",
		Ref:               existing.Ref,
		HeadCommit:        existing.HeadCommit,
		DetailsURL:        existing.DetailsURL,
		ExternalID:        existing.ExternalID,
		PRID:              existing.PRID,
		RequestedByUserID: &requestedByUserID,
		RunNumber:         existing.RunNumber,
		Attempt:           attempt,
	}
	if err := s.db.CreateWorkflowRun(ctx, run); err != nil {
		return nil, err
	}
	return run, nil
}

func (s *PRService) syncWorkflowRunFromPRCheck(ctx context.Context, check *models.PRCheckRun) error {
	pr, err := s.db.GetPullRequestByID(ctx, check.PRID)
	if err != nil {
		return err
	}
	run := &models.WorkflowRun{
		RepoID:       pr.RepoID,
		WorkflowName: strings.TrimSpace(check.Name),
		Trigger:      WorkflowTriggerCheckRun,
		Status:       normalizeStatus(check.Status),
		Conclusion:   strings.TrimSpace(strings.ToLower(check.Conclusion)),
		Ref:          "",
		HeadCommit:   check.HeadCommit,
		DetailsURL:   check.DetailsURL,
		ExternalID:   check.ExternalID,
		PRID:         &check.PRID,
		RunNumber:    1,
		Attempt:      1,
	}
	run.SyncKey = fmt.Sprintf("repo-%d:prcheck-%d:%s", pr.RepoID, check.PRID, models.NormalizeWorkflowSlug(check.Name))
	return s.db.UpsertWorkflowRunFromPRCheck(ctx, run)
}
