package api

import (
	"context"
	"errors"
	"strings"

	"github.com/odvcencio/graft/pkg/object"
)

func (s *Server) validateProtectedRefUpdate(ctx context.Context, repoID int64, refName string, oldHash, newHash object.Hash) error {
	switch {
	case strings.HasPrefix(refName, "heads/"):
		branch := strings.TrimPrefix(refName, "heads/")
		if branch == "" || newHash == "" {
			return nil
		}
		reasons, err := s.prSvc.EvaluateBranchUpdateGate(ctx, repoID, branch, oldHash, newHash)
		if err != nil {
			return err
		}
		if len(reasons) == 0 {
			return nil
		}
		return errors.New(strings.Join(reasons, "; "))
	case strings.HasPrefix(refName, "tags/"):
		tag := strings.TrimPrefix(refName, "tags/")
		if tag == "" {
			return nil
		}
		reasons, err := s.prSvc.EvaluateProtectedTagUpdateGate(ctx, repoID, tag, oldHash, newHash)
		if err != nil {
			return err
		}
		if len(reasons) == 0 {
			return nil
		}
		return errors.New(strings.Join(reasons, "; "))
	default:
		return nil
	}
}

// ValidateProtectedRefUpdateForTest exposes the shared ref-update validator for API tests.
func (s *Server) ValidateProtectedRefUpdateForTest(ctx context.Context, repoID int64, refName string, oldHash, newHash object.Hash) error {
	return s.validateProtectedRefUpdate(ctx, repoID, refName, oldHash, newHash)
}
