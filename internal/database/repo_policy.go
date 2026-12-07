package database

import (
	"fmt"
	"strings"

	"github.com/odvcencio/orchard/internal/models"
)

const (
	RepoMergeMethodStructural = "structural"
	RepoMergeMethodSquash     = "squash"
	RepoMergeMethodRebase     = "rebase"
)

var defaultRepoAllowedMergeMethods = []string{
	RepoMergeMethodStructural,
	RepoMergeMethodSquash,
	RepoMergeMethodRebase,
}

func DefaultAllowedMergeMethods() []string {
	return append([]string(nil), defaultRepoAllowedMergeMethods...)
}

func NormalizeAllowedMergeMethods(methods []string, defaultOnNil bool) ([]string, error) {
	if methods == nil {
		if defaultOnNil {
			return DefaultAllowedMergeMethods(), nil
		}
		return nil, nil
	}
	if len(methods) == 0 {
		return nil, fmt.Errorf("allowed_merge_methods must include at least one method")
	}

	seen := make(map[string]struct{}, len(methods))
	normalized := make([]string, 0, len(methods))
	for _, method := range methods {
		trimmed := strings.ToLower(strings.TrimSpace(method))
		switch trimmed {
		case RepoMergeMethodStructural, RepoMergeMethodSquash, RepoMergeMethodRebase:
		default:
			return nil, fmt.Errorf("unsupported merge method %q", method)
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		normalized = append(normalized, trimmed)
	}
	if len(normalized) == 0 {
		return nil, fmt.Errorf("allowed_merge_methods must include at least one method")
	}
	return normalized, nil
}

func AllowedMergeMethodsCSV(methods []string, defaultOnNil bool) (string, error) {
	normalized, err := NormalizeAllowedMergeMethods(methods, defaultOnNil)
	if err != nil {
		return "", err
	}
	if len(normalized) == 0 {
		return "", nil
	}
	return strings.Join(normalized, ","), nil
}

func AllowedMergeMethodsFromCSV(csv string) []string {
	trimmed := strings.TrimSpace(csv)
	if trimmed == "" {
		return DefaultAllowedMergeMethods()
	}

	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		method := strings.ToLower(strings.TrimSpace(part))
		switch method {
		case RepoMergeMethodStructural, RepoMergeMethodSquash, RepoMergeMethodRebase:
		default:
			continue
		}
		if _, ok := seen[method]; ok {
			continue
		}
		seen[method] = struct{}{}
		out = append(out, method)
	}
	if len(out) == 0 {
		return DefaultAllowedMergeMethods()
	}
	return out
}

type repositoryScanner interface {
	Scan(dest ...any) error
}

func scanRepository(scanner repositoryScanner, repo *models.Repository, extraDest ...any) error {
	if repo == nil {
		return fmt.Errorf("repo is required")
	}

	var allowedMergeMethodsCSV string
	var deleteSourceBranchOnMerge bool
	dest := []any{
		&repo.ID,
		&repo.OwnerUserID,
		&repo.OwnerOrgID,
		&repo.ParentRepoID,
		&repo.Name,
		&repo.Description,
		&repo.DefaultBranch,
		&allowedMergeMethodsCSV,
		&deleteSourceBranchOnMerge,
		&repo.IsPrivate,
		&repo.IsArchived,
		&repo.StoragePath,
		&repo.CreatedAt,
	}
	dest = append(dest, extraDest...)
	if err := scanner.Scan(dest...); err != nil {
		return err
	}
	repo.AllowedMergeMethods = AllowedMergeMethodsFromCSV(allowedMergeMethodsCSV)
	repo.DeleteSourceBranchOnMerge = BoolPtr(deleteSourceBranchOnMerge)
	SetRepositoryDefaults(repo)
	return nil
}

func BoolPtr(v bool) *bool {
	return &v
}

func BoolValue(v *bool, defaultValue bool) bool {
	if v == nil {
		return defaultValue
	}
	return *v
}

func CopyRepositoryMergeMethods(methods []string) []string {
	if len(methods) == 0 {
		return nil
	}
	return append([]string(nil), methods...)
}

func SetRepositoryDefaults(repo *models.Repository) {
	if repo == nil {
		return
	}
	if repo.AllowedMergeMethods == nil {
		repo.AllowedMergeMethods = DefaultAllowedMergeMethods()
	}
	if repo.DeleteSourceBranchOnMerge == nil {
		repo.DeleteSourceBranchOnMerge = BoolPtr(true)
	}
}
