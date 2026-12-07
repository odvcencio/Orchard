package service

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"m31labs.dev/arbiter"
	arbvm "m31labs.dev/arbiter/vm"
	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/models"
)

//go:embed policies/protected_tag_update.arb
var protectedTagUpdatePolicySource []byte

var ErrInvalidProtectedTagPattern = errors.New("invalid protected tag pattern")

type protectedTagPolicy struct {
	ruleset *arbiter.Program
}

type protectedTagPolicyFacts struct {
	Operation   string
	IsProtected bool
	AllowUpdate bool
	AllowDelete bool
}

func newProtectedTagPolicy() *protectedTagPolicy {
	return &protectedTagPolicy{
		ruleset: mustCompileProtectedTagPolicy("protected tag update", protectedTagUpdatePolicySource),
	}
}

func mustCompileProtectedTagPolicy(name string, source []byte) *arbiter.Program {
	ruleset, err := arbiter.Compile(source)
	if err != nil {
		panic(fmt.Errorf("compile %s policy: %w", name, err))
	}
	return ruleset
}

func (s *PRService) UpsertProtectedTagRule(ctx context.Context, rule *models.ProtectedTagRule) error {
	rule.Pattern = strings.TrimSpace(rule.Pattern)
	if rule.Pattern == "" {
		return fmt.Errorf("%w: pattern is required", ErrInvalidProtectedTagPattern)
	}
	if _, err := path.Match(rule.Pattern, "protected-tag-validation"); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidProtectedTagPattern, err)
	}
	if err := s.db.UpsertProtectedTagRule(ctx, rule); err != nil {
		return err
	}
	return nil
}

func (s *PRService) GetProtectedTagRule(ctx context.Context, repoID int64, pattern string) (*models.ProtectedTagRule, error) {
	rule, err := s.db.GetProtectedTagRule(ctx, repoID, strings.TrimSpace(pattern))
	if err != nil {
		return nil, err
	}
	return rule, nil
}

func (s *PRService) ListProtectedTagRules(ctx context.Context, repoID int64) ([]models.ProtectedTagRule, error) {
	rules, err := s.db.ListProtectedTagRules(ctx, repoID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return rules, nil
}

func (s *PRService) DeleteProtectedTagRule(ctx context.Context, repoID int64, pattern string) error {
	return s.db.DeleteProtectedTagRule(ctx, repoID, strings.TrimSpace(pattern))
}

func (p *protectedTagPolicy) tagUpdateAllowed(operation string, facts protectedTagPolicyFacts) (bool, error) {
	if p == nil || p.ruleset == nil {
		return true, nil
	}

	matched, err := arbiter.Eval(p.ruleset, arbiter.DataFromMap(map[string]any{
		"request": map[string]any{
			"operation": strings.TrimSpace(operation),
		},
		"tag": map[string]any{
			"is_protected": facts.IsProtected,
			"allow_update": facts.AllowUpdate,
			"allow_delete": facts.AllowDelete,
		},
	}, p.ruleset))
	if err != nil {
		return false, err
	}
	return protectedTagHasActionMatch(matched, "AllowProtectedTagAction"), nil
}

func (s *PRService) EvaluateProtectedTagUpdateGate(ctx context.Context, repoID int64, tag string, oldHead, newHead object.Hash) ([]string, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" || newHead == "" && oldHead == "" {
		return nil, nil
	}
	if oldHead == "" && newHead != "" {
		return nil, nil
	}

	rules, err := s.db.ListProtectedTagRules(ctx, repoID)
	if err != nil {
		return nil, err
	}

	matched := make([]models.ProtectedTagRule, 0, len(rules))
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		ok, err := path.Match(rule.Pattern, tag)
		if err != nil || !ok {
			continue
		}
		matched = append(matched, rule)
	}
	if len(matched) == 0 {
		return nil, nil
	}

	operation := "update"
	allowUpdate := true
	allowDelete := true
	for _, rule := range matched {
		if !rule.AllowUpdate {
			allowUpdate = false
		}
		if !rule.AllowDelete {
			allowDelete = false
		}
	}
	if newHead == "" {
		operation = "delete"
	}

	if s.protectedTagPolicy == nil {
		s.protectedTagPolicy = newProtectedTagPolicy()
	}
	allowed, err := s.protectedTagPolicy.tagUpdateAllowed(operation, protectedTagPolicyFacts{
		Operation:   operation,
		IsProtected: len(matched) > 0,
		AllowUpdate: allowUpdate,
		AllowDelete: allowDelete,
	})
	if err != nil {
		return nil, err
	}
	if allowed {
		return nil, nil
	}

	reasons := make([]string, 0, len(matched))
	for _, rule := range matched {
		switch operation {
		case "update":
			if rule.AllowUpdate {
				continue
			}
			reasons = append(reasons, fmt.Sprintf("tag %q is protected from updates by pattern %q", tag, rule.Pattern))
		case "delete":
			if rule.AllowDelete {
				continue
			}
			reasons = append(reasons, fmt.Sprintf("tag %q is protected from deletes by pattern %q", tag, rule.Pattern))
		}
	}
	if len(reasons) == 0 {
		reasons = append(reasons, fmt.Sprintf("tag %q is protected by repository policy", tag))
	}
	sort.Strings(reasons)
	return reasons, nil
}

func protectedTagHasActionMatch(matches []arbvm.MatchedRule, action string) bool {
	for _, match := range matches {
		if match.Action == action {
			return true
		}
	}
	return false
}
