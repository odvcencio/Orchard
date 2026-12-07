package api

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"m31labs.dev/arbiter"
	arbvm "m31labs.dev/arbiter/vm"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

//go:embed policies/account_onboarding.arb
var accountOnboardingPolicySource []byte

//go:embed policies/repo_creation.arb
var repoCreationPolicySource []byte

//go:embed policies/release_access.arb
var releaseAccessPolicySource []byte

//go:embed policies/repo_access.arb
var repoAccessPolicySource []byte

//go:embed policies/repo_merge_policy.arb
var repoMergePolicySource []byte

//go:embed policies/repo_transfer.arb
var repoTransferPolicySource []byte

//go:embed policies/workflow_access.arb
var workflowAccessPolicySource []byte

// launchPolicyEvaluator centralizes instance-level business rules so handlers
// can stay thin. Orchard gathers live facts from the database, then Arbiter
// evaluates the decision logic from embedded policy files.
type launchPolicyEvaluator interface {
	accountOnboardingStatus(ctx context.Context, userID int64) (bool, []string, error)
	validateRepoVisibilityPolicy(ctx context.Context, userID int64, isPrivate bool) (int, string)
	evaluateRepoCreationPolicy(ctx context.Context, userID int64, username string) (repoCreationPolicy, error)
	repoReleasesEnabled(repo *models.Repository) bool
	repoActionAllowed(facts repoAccessPolicyFacts) (bool, error)
	repoMergeMethodAllowed(repo *models.Repository, method string) (bool, error)
	repoTransferAllowed(facts repoTransferPolicyFacts) (bool, error)
	workflowActionAllowed(facts repoAccessPolicyFacts) (bool, error)
}

type launchPolicyConfig struct {
	HostedMode               bool
	RestrictPublicOnly       bool
	MaxPublicRepos           int
	RequirePrivatePlan       bool
	MaxPrivateRepos          int
	PrivateRepoAllowed       map[string]struct{}
	ReleaseAllowed           map[string]struct{}
	RequireVerifiedEmail     bool
	RequirePasskeyEnrollment bool
}

type arbiterLaunchPolicy struct {
	db                       database.DB
	hostedMode               bool
	restrictPublicOnly       bool
	maxPublicRepos           int
	requirePrivatePlan       bool
	maxPrivateRepos          int
	privateRepoAllowed       map[string]struct{}
	releaseAllowed           map[string]struct{}
	requireVerifiedEmail     bool
	requirePasskeyEnrollment bool
	accountOnboardingRules   *arbiter.Program
	repoCreationRules        *arbiter.Program
	releaseAccessRules       *arbiter.Program
	repoAccessRules          *arbiter.Program
	repoMergePolicyRules     *arbiter.Program
	repoTransferRules        *arbiter.Program
	workflowAccessRules      *arbiter.Program
}

type repoAccessPolicyFacts struct {
	Action string

	IsInstanceAdmin bool
	IsUserOwner     bool
	IsOrgOwner      bool
	IsOrgMember     bool
	RepoIsArchived  bool

	RepoHasTeamRules bool

	HasCollaborator               bool
	CollaboratorCanPush           bool
	CollaboratorCanMerge          bool
	CollaboratorCanManageIssues   bool
	CollaboratorCanManageSettings bool

	HasTeamAccess         bool
	TeamCanPush           bool
	TeamCanMerge          bool
	TeamCanManageIssues   bool
	TeamCanManageSettings bool
}

type repoMergePolicyFacts struct {
	Method          string
	AllowStructural bool
	AllowSquash     bool
	AllowRebase     bool
}

type repoTransferPolicyFacts struct {
	HasSourceOwnershipControl bool
	IsInstanceAdmin           bool
	TargetExists              bool
	TargetIsUser              bool
	TargetIsOrg               bool
	TargetActorIsOrgOwner     bool
}

func newLaunchPolicy(db database.DB, cfg launchPolicyConfig) launchPolicyEvaluator {
	return &arbiterLaunchPolicy{
		db:                       db,
		hostedMode:               cfg.HostedMode,
		restrictPublicOnly:       cfg.RestrictPublicOnly,
		maxPublicRepos:           cfg.MaxPublicRepos,
		requirePrivatePlan:       cfg.RequirePrivatePlan,
		maxPrivateRepos:          cfg.MaxPrivateRepos,
		privateRepoAllowed:       cfg.PrivateRepoAllowed,
		releaseAllowed:           cfg.ReleaseAllowed,
		requireVerifiedEmail:     cfg.RequireVerifiedEmail,
		requirePasskeyEnrollment: cfg.RequirePasskeyEnrollment,
		accountOnboardingRules:   mustCompileLaunchPolicy("account onboarding", accountOnboardingPolicySource),
		repoCreationRules:        mustCompileLaunchPolicy("repo creation", repoCreationPolicySource),
		releaseAccessRules:       mustCompileLaunchPolicy("release access", releaseAccessPolicySource),
		repoAccessRules:          mustCompileLaunchPolicy("repo access", repoAccessPolicySource),
		repoMergePolicyRules:     mustCompileLaunchPolicy("repo merge policy", repoMergePolicySource),
		repoTransferRules:        mustCompileLaunchPolicy("repo transfer policy", repoTransferPolicySource),
		workflowAccessRules:      mustCompileLaunchPolicy("workflow access", workflowAccessPolicySource),
	}
}

func mustCompileLaunchPolicy(name string, source []byte) *arbiter.Program {
	ruleset, err := arbiter.Compile(source)
	if err != nil {
		panic(fmt.Errorf("compile %s launch policy: %w", name, err))
	}
	return ruleset
}

func (p *arbiterLaunchPolicy) accountOnboardingStatus(ctx context.Context, userID int64) (bool, []string, error) {
	hasVerifiedEmail := true
	if p.requireVerifiedEmail {
		verified, err := p.db.HasVerifiedEmail(ctx, userID)
		if err != nil {
			return false, nil, err
		}
		hasVerifiedEmail = verified
	}

	hasPasskey := true
	if p.requirePasskeyEnrollment {
		passkey, err := p.db.HasWebAuthnCredential(ctx, userID)
		if err != nil {
			return false, nil, err
		}
		hasPasskey = passkey
	}

	matched, err := p.evalRules(p.accountOnboardingRules, map[string]any{
		"policy": map[string]any{
			"require_verified_email":     p.requireVerifiedEmail,
			"require_passkey_enrollment": p.requirePasskeyEnrollment,
		},
		"account": map[string]any{
			"has_verified_email": hasVerifiedEmail,
			"has_passkey":        hasPasskey,
		},
	})
	if err != nil {
		return false, nil, err
	}

	reasons := make([]string, 0, len(matched))
	seen := make(map[string]struct{}, len(matched))
	for _, match := range matched {
		if match.Action != "BlockOnboarding" {
			continue
		}
		reason := matchStringParam(match, "reason")
		if reason == "" {
			continue
		}
		if _, ok := seen[reason]; ok {
			continue
		}
		seen[reason] = struct{}{}
		reasons = append(reasons, reason)
	}

	return len(reasons) == 0, reasons, nil
}

func (p *arbiterLaunchPolicy) validateRepoVisibilityPolicy(ctx context.Context, userID int64, isPrivate bool) (int, string) {
	policy, err := p.evaluateRepoCreationPolicy(ctx, userID, "")
	if err != nil {
		return http.StatusInternalServerError, "internal error"
	}
	if isPrivate {
		if policy.CanCreatePrivate {
			return 0, ""
		}
		if policy.PrivateReason != "" {
			return http.StatusForbidden, policy.PrivateReason
		}
		return http.StatusForbidden, "private repositories are not available for this account"
	}
	if policy.CanCreatePublic {
		return 0, ""
	}
	if policy.PublicReason != "" {
		return http.StatusForbidden, policy.PublicReason
	}
	return http.StatusForbidden, "public repositories are not available for this account"
}

func (p *arbiterLaunchPolicy) evaluateRepoCreationPolicy(ctx context.Context, userID int64, username string) (repoCreationPolicy, error) {
	policy := repoCreationPolicy{
		MaxPublicRepos:      p.maxPublicRepos,
		MaxPrivateRepos:     p.maxPrivateRepos,
		RestrictToPublic:    p.restrictPublicOnly,
		RequirePrivatePlan:  p.requirePrivatePlan,
		PrivatePlanEligible: !p.requirePrivatePlan,
	}

	publicCount, err := p.countUserOwnedRepositoriesByVisibility(ctx, userID, false)
	if err != nil {
		return repoCreationPolicy{}, err
	}
	privateCount, err := p.countUserOwnedRepositoriesByVisibility(ctx, userID, true)
	if err != nil {
		return repoCreationPolicy{}, err
	}
	policy.PublicRepoCount = publicCount
	policy.PrivateRepoCount = privateCount

	if p.requirePrivatePlan {
		eligible, err := p.privateRepoPlanEligible(ctx, userID, username)
		if err != nil {
			return repoCreationPolicy{}, err
		}
		policy.PrivatePlanEligible = eligible
	}

	matched, err := p.evalRules(p.repoCreationRules, map[string]any{
		"policy": map[string]any{
			"restrict_to_public":   p.restrictPublicOnly,
			"max_public_repos":     p.maxPublicRepos,
			"require_private_plan": p.requirePrivatePlan,
			"max_private_repos":    p.maxPrivateRepos,
		},
		"account": map[string]any{
			"public_repo_count":     publicCount,
			"private_repo_count":    privateCount,
			"private_plan_eligible": policy.PrivatePlanEligible,
		},
	})
	if err != nil {
		return repoCreationPolicy{}, err
	}

	policy.CanCreatePublic, policy.PublicReason = resolvePolicyDecision(
		matched,
		"AllowPublic",
		"DenyPublic",
		"public repositories are not available for this account",
	)
	policy.CanCreatePrivate, policy.PrivateReason = resolvePolicyDecision(
		matched,
		"AllowPrivate",
		"DenyPrivate",
		"private repositories are not available for this account",
	)
	return policy, nil
}

func (p *arbiterLaunchPolicy) countUserOwnedRepositoriesByVisibility(ctx context.Context, userID int64, isPrivate bool) (int, error) {
	count, err := p.db.CountUserOwnedRepositoriesByVisibility(ctx, userID, isPrivate)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return count, nil
}

func (p *arbiterLaunchPolicy) privateRepoPlanEligible(ctx context.Context, userID int64, username string) (bool, error) {
	hasEntitlement, err := p.db.HasUserEntitlement(ctx, userID, models.EntitlementFeaturePrivateRepos, time.Now().UTC())
	if err != nil {
		return false, err
	}
	if hasEntitlement {
		return true, nil
	}

	candidate := normalizeUsernameKey(username)
	if candidate == "" {
		user, err := p.db.GetUserByID(ctx, userID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			return false, err
		}
		if user == nil {
			return false, nil
		}
		candidate = normalizeUsernameKey(user.Username)
	}
	_, ok := p.privateRepoAllowed[candidate]
	return ok, nil
}

func (p *arbiterLaunchPolicy) repoReleasesEnabled(repo *models.Repository) bool {
	if repo == nil {
		return false
	}

	_, ownerAllowed := p.releaseAllowed[normalizeUsernameKey(repo.OwnerName)]
	matched, err := p.evalRules(p.releaseAccessRules, map[string]any{
		"policy": map[string]any{
			"hosted_mode":               p.hostedMode,
			"release_allowlist_enabled": len(p.releaseAllowed) > 0,
		},
		"repo": map[string]any{
			"owner_is_user":         repo.OwnerUserID != nil,
			"owner_release_allowed": ownerAllowed,
		},
	})
	if err != nil {
		slog.Error("evaluate release access launch policy", "error", err, "repo_id", repo.ID)
		return false
	}
	enabled, _ := resolvePolicyDecision(matched, "EnableReleases", "DisableReleases", "")
	return enabled
}

func (p *arbiterLaunchPolicy) repoActionAllowed(facts repoAccessPolicyFacts) (bool, error) {
	matched, err := p.evalRules(p.repoAccessRules, map[string]any{
		"request": map[string]any{
			"action": facts.Action,
		},
		"actor": map[string]any{
			"is_instance_admin":                facts.IsInstanceAdmin,
			"is_user_owner":                    facts.IsUserOwner,
			"is_org_owner":                     facts.IsOrgOwner,
			"is_org_member":                    facts.IsOrgMember,
			"has_collaborator":                 facts.HasCollaborator,
			"collaborator_can_push":            facts.CollaboratorCanPush,
			"collaborator_can_merge":           facts.CollaboratorCanMerge,
			"collaborator_can_manage_issues":   facts.CollaboratorCanManageIssues,
			"collaborator_can_manage_settings": facts.CollaboratorCanManageSettings,
			"has_team_access":                  facts.HasTeamAccess,
			"team_can_push":                    facts.TeamCanPush,
			"team_can_merge":                   facts.TeamCanMerge,
			"team_can_manage_issues":           facts.TeamCanManageIssues,
			"team_can_manage_settings":         facts.TeamCanManageSettings,
		},
		"repo": map[string]any{
			"is_archived":    facts.RepoIsArchived,
			"has_team_rules": facts.RepoHasTeamRules,
		},
	})
	if err != nil {
		return false, err
	}
	return hasActionMatch(matched, "AllowRepoAction"), nil
}

func (p *arbiterLaunchPolicy) repoMergeMethodAllowed(repo *models.Repository, method string) (bool, error) {
	if repo == nil {
		return false, nil
	}
	normalizedMethod := strings.ToLower(strings.TrimSpace(method))
	switch normalizedMethod {
	case "structural", "squash", "rebase":
	default:
		return false, fmt.Errorf("unsupported merge method %q", method)
	}

	allowedMethods := make(map[string]struct{}, len(repo.AllowedMergeMethods))
	for _, allowed := range repo.AllowedMergeMethods {
		allowedMethods[strings.ToLower(strings.TrimSpace(allowed))] = struct{}{}
	}
	matched, err := p.evalRules(p.repoMergePolicyRules, map[string]any{
		"request": map[string]any{
			"method": normalizedMethod,
		},
		"repo": map[string]any{
			"allow_structural": hasStringKey(allowedMethods, "structural"),
			"allow_squash":     hasStringKey(allowedMethods, "squash"),
			"allow_rebase":     hasStringKey(allowedMethods, "rebase"),
		},
	})
	if err != nil {
		return false, err
	}
	return hasActionMatch(matched, "AllowRepoMergeMethod"), nil
}

func (p *arbiterLaunchPolicy) repoTransferAllowed(facts repoTransferPolicyFacts) (bool, error) {
	matched, err := p.evalRules(p.repoTransferRules, map[string]any{
		"source": map[string]any{
			"has_ownership_control": facts.HasSourceOwnershipControl,
		},
		"actor": map[string]any{
			"is_instance_admin":   facts.IsInstanceAdmin,
			"is_target_org_owner": facts.TargetActorIsOrgOwner,
		},
		"target": map[string]any{
			"exists":  facts.TargetExists,
			"is_user": facts.TargetIsUser,
			"is_org":  facts.TargetIsOrg,
		},
	})
	if err != nil {
		return false, err
	}
	return hasActionMatch(matched, "AllowRepoTransfer"), nil
}

func (p *arbiterLaunchPolicy) workflowActionAllowed(facts repoAccessPolicyFacts) (bool, error) {
	matched, err := p.evalRules(p.workflowAccessRules, map[string]any{
		"request": map[string]any{
			"action": facts.Action,
		},
		"actor": map[string]any{
			"is_instance_admin":                facts.IsInstanceAdmin,
			"is_user_owner":                    facts.IsUserOwner,
			"is_org_owner":                     facts.IsOrgOwner,
			"is_org_member":                    facts.IsOrgMember,
			"has_collaborator":                 facts.HasCollaborator,
			"collaborator_can_push":            facts.CollaboratorCanPush,
			"collaborator_can_manage_settings": facts.CollaboratorCanManageSettings,
			"has_team_access":                  facts.HasTeamAccess,
			"team_can_push":                    facts.TeamCanPush,
			"team_can_manage_settings":         facts.TeamCanManageSettings,
		},
		"repo": map[string]any{
			"is_archived":    facts.RepoIsArchived,
			"has_team_rules": facts.RepoHasTeamRules,
		},
	})
	if err != nil {
		return false, err
	}
	return hasActionMatch(matched, "AllowWorkflowAction"), nil
}

func (p *arbiterLaunchPolicy) evalRules(rs *arbiter.Program, facts map[string]any) ([]arbvm.MatchedRule, error) {
	return arbiter.Eval(rs, arbiter.DataFromMap(facts, rs))
}

func resolvePolicyDecision(matches []arbvm.MatchedRule, allowAction, denyAction, defaultReason string) (bool, string) {
	for _, match := range matches {
		switch match.Action {
		case allowAction:
			return true, ""
		case denyAction:
			reason := matchStringParam(match, "reason")
			if reason == "" {
				reason = defaultReason
			}
			return false, reason
		}
	}
	return false, defaultReason
}

func hasActionMatch(matches []arbvm.MatchedRule, action string) bool {
	for _, match := range matches {
		if match.Action == action {
			return true
		}
	}
	return false
}

func hasStringKey(values map[string]struct{}, key string) bool {
	_, ok := values[key]
	return ok
}

func matchStringParam(match arbvm.MatchedRule, key string) string {
	if match.Params == nil {
		return ""
	}
	value, ok := match.Params[key]
	if !ok {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

func newUsernameSet(usernames []string) map[string]struct{} {
	out := make(map[string]struct{}, len(usernames))
	for _, username := range usernames {
		key := normalizeUsernameKey(username)
		if key == "" {
			continue
		}
		out[key] = struct{}{}
	}
	return out
}

func normalizeUsernameKey(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

func (s *Server) accountOnboardingStatus(ctx context.Context, userID int64) (bool, []string, error) {
	return s.launchPolicy.accountOnboardingStatus(ctx, userID)
}

func (s *Server) validateRepoVisibilityPolicy(ctx context.Context, userID int64, isPrivate bool) (int, string) {
	return s.launchPolicy.validateRepoVisibilityPolicy(ctx, userID, isPrivate)
}

func (s *Server) evaluateRepoCreationPolicy(ctx context.Context, userID int64, username string) (repoCreationPolicy, error) {
	return s.launchPolicy.evaluateRepoCreationPolicy(ctx, userID, username)
}

func (s *Server) repoReleasesEnabled(repo *models.Repository) bool {
	return s.launchPolicy.repoReleasesEnabled(repo)
}

func (s *Server) repoMergeMethodAllowed(repo *models.Repository, method string) (bool, error) {
	return s.launchPolicy.repoMergeMethodAllowed(repo, method)
}

func (s *Server) repoTransferAllowed(facts repoTransferPolicyFacts) (bool, error) {
	return s.launchPolicy.repoTransferAllowed(facts)
}
