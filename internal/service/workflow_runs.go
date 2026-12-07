package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/odvcencio/orchard/internal/models"
)

func (s *PRService) GetWorkflowRunDetail(ctx context.Context, repoID, runID int64) (*models.WorkflowRunDetail, error) {
	detail, err := s.db.GetWorkflowRunDetail(ctx, repoID, runID)
	if err != nil {
		return nil, err
	}
	return detail, nil
}

func (s *PRService) UpdateWorkflowRunLog(ctx context.Context, repoID, runID int64, logText string) error {
	return s.db.UpdateWorkflowRunLog(ctx, repoID, runID, logText)
}

func (s *PRService) UploadWorkflowRunArtifact(
	ctx context.Context,
	repo *models.Repository,
	runID int64,
	filename string,
	contentType string,
	content io.Reader,
	createdByUserID int64,
) (*models.WorkflowRunArtifact, error) {
	if repo == nil {
		return nil, errors.New("repository is required")
	}

	if _, err := s.db.GetWorkflowRun(ctx, repo.ID, runID); err != nil {
		return nil, err
	}

	root := s.repoSvc.StoragePathForRepo(ctx, repo)
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("repository storage path unavailable")
	}

	artifactRoot := filepath.Join(root, ".orchard", "workflow-artifacts", fmt.Sprintf("run-%d", runID))
	if err := os.MkdirAll(artifactRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create workflow artifact directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(artifactRoot, ".upload-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary workflow artifact: %w", err)
	}
	defer func() {
		_ = os.Remove(tmpFile.Name())
	}()

	hasher := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmpFile, hasher), content)
	if err != nil {
		_ = tmpFile.Close()
		return nil, fmt.Errorf("write workflow artifact: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return nil, fmt.Errorf("close temporary workflow artifact: %w", err)
	}

	name := sanitizeReleaseAssetName(filename)
	suffix, err := randomHex(6)
	if err != nil {
		return nil, fmt.Errorf("generate workflow artifact suffix: %w", err)
	}

	finalPath := filepath.Join(artifactRoot, suffix+"-"+name)
	if err := os.Rename(tmpFile.Name(), finalPath); err != nil {
		return nil, fmt.Errorf("persist workflow artifact: %w", err)
	}

	relPath, err := filepath.Rel(root, finalPath)
	if err != nil {
		_ = os.Remove(finalPath)
		return nil, fmt.Errorf("derive workflow artifact path: %w", err)
	}
	if isEscapingRelativePath(relPath) {
		_ = os.Remove(finalPath)
		return nil, errors.New("invalid workflow artifact path")
	}

	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}

	artifact := &models.WorkflowRunArtifact{
		RepoID:          repo.ID,
		RunID:           runID,
		Name:            name,
		ContentType:     contentType,
		Size:            size,
		SHA256:          hex.EncodeToString(hasher.Sum(nil)),
		StoragePath:     filepath.ToSlash(relPath),
		CreatedByUserID: createdByUserID,
	}
	if err := s.db.CreateWorkflowRunArtifact(ctx, artifact); err != nil {
		_ = os.Remove(finalPath)
		return nil, fmt.Errorf("create workflow artifact metadata: %w", err)
	}

	stored, err := s.db.GetWorkflowRunArtifact(ctx, repo.ID, runID, artifact.ID)
	if err != nil {
		return nil, fmt.Errorf("reload workflow artifact metadata: %w", err)
	}
	return stored, nil
}

func (s *PRService) OpenWorkflowRunArtifact(ctx context.Context, repo *models.Repository, runID, artifactID int64) (*models.WorkflowRunArtifact, *os.File, error) {
	if repo == nil {
		return nil, nil, errors.New("repository is required")
	}

	artifact, err := s.db.GetWorkflowRunArtifact(ctx, repo.ID, runID, artifactID)
	if err != nil {
		return nil, nil, err
	}

	root := s.repoSvc.StoragePathForRepo(ctx, repo)
	path, err := resolveReleaseAssetPath(root, artifact.StoragePath)
	if err != nil {
		return nil, nil, err
	}

	file, err := os.Open(path)
	if err != nil {
		return artifact, nil, err
	}
	return artifact, file, nil
}
