package models

import (
	"strings"
	"time"
	"unicode"
)

type User struct {
	ID              int64      `json:"id"`
	Username        string     `json:"username"`
	Email           string     `json:"email"`
	PasswordHash    string     `json:"-"`
	IsAdmin         bool       `json:"is_admin"`
	EmailVerified   bool       `json:"email_verified"`
	EmailVerifiedAt *time.Time `json:"email_verified_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

type MagicLinkToken struct {
	ID        int64      `json:"id"`
	UserID    int64      `json:"user_id"`
	TokenHash string     `json:"-"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type SSHAuthChallenge struct {
	ID          string     `json:"id"`
	UserID      int64      `json:"user_id"`
	Fingerprint string     `json:"fingerprint"`
	Challenge   string     `json:"challenge"`
	ExpiresAt   time.Time  `json:"expires_at"`
	UsedAt      *time.Time `json:"used_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type WebAuthnCredential struct {
	ID           int64      `json:"id"`
	UserID       int64      `json:"user_id"`
	CredentialID string     `json:"credential_id"`
	DataJSON     string     `json:"-"`
	CreatedAt    time.Time  `json:"created_at"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
}

type OAuthIdentity struct {
	ID               int64     `json:"id"`
	UserID           int64     `json:"user_id"`
	Provider         string    `json:"provider"`
	ProviderUserID   string    `json:"provider_user_id"`
	ProviderUsername string    `json:"provider_username"`
	Email            string    `json:"email"`
	CreatedAt        time.Time `json:"created_at"`
}

type WebAuthnSession struct {
	ID        string     `json:"id"`
	UserID    int64      `json:"user_id"`
	Flow      string     `json:"flow"`
	DataJSON  string     `json:"-"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type UserSession struct {
	ID         string     `json:"id"`
	UserID     int64      `json:"user_id"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type AuthCleanupResult struct {
	MagicLinkTokens   int64 `json:"magic_link_tokens"`
	SSHAuthChallenges int64 `json:"ssh_auth_challenges"`
	WebAuthnSessions  int64 `json:"webauthn_sessions"`
	UserSessions      int64 `json:"user_sessions"`
}

func (r AuthCleanupResult) Total() int64 {
	return r.MagicLinkTokens + r.SSHAuthChallenges + r.WebAuthnSessions + r.UserSessions
}

type SSHKey struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"user_id"`
	Name        string    `json:"name"`
	Fingerprint string    `json:"fingerprint"`
	PublicKey   string    `json:"public_key"`
	KeyType     string    `json:"key_type"`
	CreatedAt   time.Time `json:"created_at"`
}

type Org struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
}

type OrgMember struct {
	OrgID    int64  `json:"org_id"`
	UserID   int64  `json:"user_id"`
	Username string `json:"username,omitempty"`
	Role     string `json:"role"` // "owner", "member"
}

type OrgTeam struct {
	ID          int64     `json:"id"`
	OrgID       int64     `json:"org_id"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
}

type OrgTeamMember struct {
	TeamID    int64  `json:"team_id"`
	UserID    int64  `json:"user_id"`
	Username  string `json:"username,omitempty"`
	TeamSlug  string `json:"team_slug,omitempty"`
	TeamName  string `json:"team_name,omitempty"`
	OrgID     int64  `json:"org_id,omitempty"`
	OrgName   string `json:"org_name,omitempty"`
	AddedRole string `json:"added_role,omitempty"`
}

type Repository struct {
	ID                        int64     `json:"id"`
	OwnerUserID               *int64    `json:"owner_user_id,omitempty"`
	OwnerOrgID                *int64    `json:"owner_org_id,omitempty"`
	ParentRepoID              *int64    `json:"parent_repo_id,omitempty"`
	ParentOwner               string    `json:"parent_owner,omitempty"`
	ParentName                string    `json:"parent_name,omitempty"`
	OwnerName                 string    `json:"owner_name"` // populated by service layer
	Name                      string    `json:"name"`
	Description               string    `json:"description"`
	DefaultBranch             string    `json:"default_branch"`
	AllowedMergeMethods       []string  `json:"allowed_merge_methods"`
	DeleteSourceBranchOnMerge *bool     `json:"default_delete_source_branch,omitempty"`
	IsPrivate                 bool      `json:"is_private"`
	IsArchived                bool      `json:"is_archived"`
	StoragePath               string    `json:"-"`
	CreatedAt                 time.Time `json:"created_at"`
	StarCount                 int       `json:"star_count,omitempty"`
}

type RepoPathRedirect struct {
	RepoID    int64     `json:"repo_id"`
	OwnerName string    `json:"owner_name"`
	RepoName  string    `json:"repo_name"`
	CreatedAt time.Time `json:"created_at"`
}

type IssueLabel struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

type IssueAssignee struct {
	Username string `json:"username"`
}

type ReleaseAsset struct {
	ID                int64     `json:"id"`
	RepoID            int64     `json:"repo_id"`
	TagName           string    `json:"tag_name"`
	Name              string    `json:"name"`
	ContentType       string    `json:"content_type"`
	Size              int64     `json:"size"`
	SHA256            string    `json:"sha256"`
	StoragePath       string    `json:"-"`
	CreatedByUserID   int64     `json:"created_by_user_id"`
	CreatedByUsername string    `json:"created_by_username,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

type Collaborator struct {
	RepoID            int64  `json:"repo_id"`
	UserID            int64  `json:"user_id"`
	Role              string `json:"role"` // "admin", "write", "read", "custom"
	CanPush           bool   `json:"can_push"`
	CanMerge          bool   `json:"can_merge"`
	CanManageIssues   bool   `json:"can_manage_issues"`
	CanManageSettings bool   `json:"can_manage_settings"`
}

const (
	CollaboratorRoleRead   = "read"
	CollaboratorRoleWrite  = "write"
	CollaboratorRoleAdmin  = "admin"
	CollaboratorRoleCustom = "custom"
)

type CollaboratorPermissions struct {
	CanPush           bool `json:"can_push"`
	CanMerge          bool `json:"can_merge"`
	CanManageIssues   bool `json:"can_manage_issues"`
	CanManageSettings bool `json:"can_manage_settings"`
}

type RepoTeamAccess struct {
	RepoID            int64     `json:"repo_id"`
	TeamID            int64     `json:"team_id"`
	OrgID             int64     `json:"org_id,omitempty"`
	TeamSlug          string    `json:"team_slug,omitempty"`
	TeamName          string    `json:"team_name,omitempty"`
	Role              string    `json:"role"`
	CanPush           bool      `json:"can_push"`
	CanMerge          bool      `json:"can_merge"`
	CanManageIssues   bool      `json:"can_manage_issues"`
	CanManageSettings bool      `json:"can_manage_settings"`
	CreatedAt         time.Time `json:"created_at,omitempty"`
}

type RepoWorkflow struct {
	ID                  int64     `json:"id"`
	RepoID              int64     `json:"repo_id"`
	Name                string    `json:"name"`
	Slug                string    `json:"slug"`
	Description         string    `json:"description,omitempty"`
	Enabled             bool      `json:"enabled"`
	AllowManualDispatch bool      `json:"allow_manual_dispatch"`
	DefaultRef          string    `json:"default_ref,omitempty"`
	CreatedByUserID     int64     `json:"created_by_user_id"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type WorkflowRun struct {
	ID                int64      `json:"id"`
	RepoID            int64      `json:"repo_id"`
	WorkflowID        *int64     `json:"workflow_id,omitempty"`
	WorkflowName      string     `json:"workflow_name"`
	SyncKey           string     `json:"-"`
	Trigger           string     `json:"trigger"`
	Status            string     `json:"status"`
	Conclusion        string     `json:"conclusion,omitempty"`
	Ref               string     `json:"ref,omitempty"`
	HeadCommit        string     `json:"head_commit,omitempty"`
	DetailsURL        string     `json:"details_url,omitempty"`
	ExternalID        string     `json:"external_id,omitempty"`
	PRID              *int64     `json:"pr_id,omitempty"`
	RequestedByUserID *int64     `json:"requested_by_user_id,omitempty"`
	RunNumber         int        `json:"run_number"`
	Attempt           int        `json:"attempt"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type WorkflowRunArtifact struct {
	ID                int64     `json:"id"`
	RepoID            int64     `json:"repo_id"`
	RunID             int64     `json:"run_id"`
	Name              string    `json:"name"`
	ContentType       string    `json:"content_type"`
	Size              int64     `json:"size"`
	SHA256            string    `json:"sha256"`
	StoragePath       string    `json:"-"`
	CreatedByUserID   int64     `json:"created_by_user_id"`
	CreatedByUsername string    `json:"created_by_username,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

type WorkflowRunDetail struct {
	WorkflowRun
	LogText   string                `json:"log_text,omitempty"`
	Artifacts []WorkflowRunArtifact `json:"artifacts,omitempty"`
}

func NormalizeCollaboratorRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case CollaboratorRoleAdmin:
		return CollaboratorRoleAdmin
	case CollaboratorRoleWrite:
		return CollaboratorRoleWrite
	case CollaboratorRoleCustom:
		return CollaboratorRoleCustom
	default:
		return CollaboratorRoleRead
	}
}

func CollaboratorPermissionsForRole(role string) CollaboratorPermissions {
	switch NormalizeCollaboratorRole(role) {
	case CollaboratorRoleAdmin:
		return CollaboratorPermissions{
			CanPush:           true,
			CanMerge:          true,
			CanManageIssues:   true,
			CanManageSettings: true,
		}
	case CollaboratorRoleWrite:
		return CollaboratorPermissions{
			CanPush:         true,
			CanMerge:        true,
			CanManageIssues: true,
		}
	default:
		return CollaboratorPermissions{}
	}
}

func MergeCollaboratorPermissions(perms ...CollaboratorPermissions) CollaboratorPermissions {
	merged := CollaboratorPermissions{}
	for _, perm := range perms {
		merged.CanPush = merged.CanPush || perm.CanPush
		merged.CanMerge = merged.CanMerge || perm.CanMerge
		merged.CanManageIssues = merged.CanManageIssues || perm.CanManageIssues
		merged.CanManageSettings = merged.CanManageSettings || perm.CanManageSettings
	}
	return merged
}

func InferCollaboratorRole(perms CollaboratorPermissions) string {
	switch perms {
	case CollaboratorPermissions{}:
		return CollaboratorRoleRead
	case CollaboratorPermissionsForRole(CollaboratorRoleWrite):
		return CollaboratorRoleWrite
	case CollaboratorPermissionsForRole(CollaboratorRoleAdmin):
		return CollaboratorRoleAdmin
	default:
		return CollaboratorRoleCustom
	}
}

func (c Collaborator) Permissions() CollaboratorPermissions {
	perms := CollaboratorPermissions{
		CanPush:           c.CanPush,
		CanMerge:          c.CanMerge,
		CanManageIssues:   c.CanManageIssues,
		CanManageSettings: c.CanManageSettings,
	}
	if perms == (CollaboratorPermissions{}) {
		return CollaboratorPermissionsForRole(c.Role)
	}
	return perms
}

func (c *Collaborator) NormalizePermissions() {
	if c == nil {
		return
	}
	perms := c.Permissions()
	c.CanPush = perms.CanPush
	c.CanMerge = perms.CanMerge
	c.CanManageIssues = perms.CanManageIssues
	c.CanManageSettings = perms.CanManageSettings
	c.Role = InferCollaboratorRole(perms)
}

func (a RepoTeamAccess) Permissions() CollaboratorPermissions {
	perms := CollaboratorPermissions{
		CanPush:           a.CanPush,
		CanMerge:          a.CanMerge,
		CanManageIssues:   a.CanManageIssues,
		CanManageSettings: a.CanManageSettings,
	}
	if perms == (CollaboratorPermissions{}) {
		return CollaboratorPermissionsForRole(a.Role)
	}
	return perms
}

func (a *RepoTeamAccess) NormalizePermissions() {
	if a == nil {
		return
	}
	perms := a.Permissions()
	a.CanPush = perms.CanPush
	a.CanMerge = perms.CanMerge
	a.CanManageIssues = perms.CanManageIssues
	a.CanManageSettings = perms.CanManageSettings
	a.Role = InferCollaboratorRole(perms)
}

func NormalizeTeamSlug(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return ""
	}
	var b strings.Builder
	lastHyphen := false
	for _, r := range value {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastHyphen = false
		case r == ' ' || r == '-' || r == '_' || r == '/':
			if b.Len() == 0 || lastHyphen {
				continue
			}
			b.WriteByte('-')
			lastHyphen = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func NormalizeWorkflowSlug(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return ""
	}
	var b strings.Builder
	lastHyphen := false
	for _, r := range value {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastHyphen = false
		case r == ' ' || r == '-' || r == '_' || r == '/' || r == '.':
			if b.Len() == 0 || lastHyphen {
				continue
			}
			b.WriteByte('-')
			lastHyphen = true
		}
	}
	return strings.Trim(b.String(), "-")
}

const (
	PullRequestStateOpen   = "open"
	PullRequestStateClosed = "closed"
	PullRequestStateMerged = "merged"
)

const (
	IssueStateOpen   = "open"
	IssueStateClosed = "closed"
)

const (
	ReviewStateApproved         = "approved"
	ReviewStateChangesRequested = "changes_requested"
	ReviewStateCommented        = "commented"
)

const (
	WebhookActionOpened   = "opened"
	WebhookActionEdited   = "edited"
	WebhookActionClosed   = "closed"
	WebhookActionReopened = "reopened"
	WebhookActionMerged   = "merged"
)

func IsIssueState(state string) bool {
	switch state {
	case IssueStateOpen, IssueStateClosed:
		return true
	default:
		return false
	}
}

func IsPullRequestState(state string) bool {
	switch state {
	case PullRequestStateOpen, PullRequestStateClosed, PullRequestStateMerged:
		return true
	default:
		return false
	}
}

func IsPRReviewState(state string) bool {
	switch state {
	case ReviewStateApproved, ReviewStateChangesRequested, ReviewStateCommented:
		return true
	default:
		return false
	}
}

type PullRequest struct {
	ID           int64      `json:"id"`
	RepoID       int64      `json:"repo_id"`
	Number       int        `json:"number"`
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	State        string     `json:"state"` // "open", "closed", "merged"
	IsDraft      bool       `json:"is_draft"`
	AuthorID     int64      `json:"author_id"`
	AuthorName   string     `json:"author_name,omitempty"`
	SourceBranch string     `json:"source_branch"`
	TargetBranch string     `json:"target_branch"`
	SourceCommit string     `json:"source_commit"`
	TargetCommit string     `json:"target_commit"`
	MergeCommit  string     `json:"merge_commit,omitempty"`
	MergeMethod  string     `json:"merge_method,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	MergedAt     *time.Time `json:"merged_at,omitempty"`
}

type PRComment struct {
	ID              int64     `json:"id"`
	PRID            int64     `json:"pr_id"`
	AuthorID        int64     `json:"author_id"`
	AuthorName      string    `json:"author_name,omitempty"`
	Body            string    `json:"body"`
	FilePath        string    `json:"file_path,omitempty"`
	EntityKey       string    `json:"entity_key,omitempty"`
	EntityStableID  string    `json:"entity_stable_id,omitempty"`
	LineNumber      *int      `json:"line_number,omitempty"`
	CommitHash      string    `json:"commit_hash,omitempty"`
	ParentCommentID *int64    `json:"parent_comment_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type PRReview struct {
	ID                int64      `json:"id"`
	PRID              int64      `json:"pr_id"`
	AuthorID          int64      `json:"author_id"`
	AuthorName        string     `json:"author_name,omitempty"`
	State             string     `json:"state"` // "approved", "changes_requested", "commented"
	Body              string     `json:"body"`
	CommitHash        string     `json:"commit_hash"`
	DismissedAt       *time.Time `json:"dismissed_at,omitempty"`
	DismissedByUserID *int64     `json:"dismissed_by_user_id,omitempty"`
	DismissedByName   string     `json:"dismissed_by_name,omitempty"`
	DismissalReason   string     `json:"dismissal_reason,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
}

type BranchProtectionRule struct {
	ID                         int64     `json:"id"`
	RepoID                     int64     `json:"repo_id"`
	Branch                     string    `json:"branch"`
	Enabled                    bool      `json:"enabled"`
	RequireApprovals           bool      `json:"require_approvals"`
	RequiredApprovals          int       `json:"required_approvals"`
	RequireStatusChecks        bool      `json:"require_status_checks"`
	RequireEntityOwnerApproval bool      `json:"require_entity_owner_approval"`
	RequireLintPass            bool      `json:"require_lint_pass"`
	RequireNoNewDeadCode       bool      `json:"require_no_new_dead_code"`
	RequireSignedCommits       bool      `json:"require_signed_commits"`
	RequiredChecksCSV          string    `json:"-"`
	RequiredChecks             []string  `json:"required_checks,omitempty"`
	CreatedAt                  time.Time `json:"created_at"`
	UpdatedAt                  time.Time `json:"updated_at"`
}

type ProtectedTagRule struct {
	ID          int64     `json:"id"`
	RepoID      int64     `json:"repo_id"`
	Pattern     string    `json:"pattern"`
	Enabled     bool      `json:"enabled"`
	AllowUpdate bool      `json:"allow_update"`
	AllowDelete bool      `json:"allow_delete"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type PRCheckRun struct {
	ID         int64     `json:"id"`
	PRID       int64     `json:"pr_id"`
	Name       string    `json:"name"`
	Status     string    `json:"status"`               // "queued", "in_progress", "completed"
	Conclusion string    `json:"conclusion,omitempty"` // "success", "failure", "cancelled", ...
	DetailsURL string    `json:"details_url,omitempty"`
	ExternalID string    `json:"external_id,omitempty"` // CI provider run ID
	HeadCommit string    `json:"head_commit,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type RepoRunnerToken struct {
	ID              int64      `json:"id"`
	RepoID          int64      `json:"repo_id"`
	Name            string     `json:"name"`
	TokenHash       string     `json:"-"`
	TokenPrefix     string     `json:"token_prefix"`
	CreatedByUserID int64      `json:"created_by_user_id"`
	CreatedAt       time.Time  `json:"created_at"`
	LastUsedAt      *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
}

type Webhook struct {
	ID        int64     `json:"id"`
	RepoID    int64     `json:"repo_id"`
	URL       string    `json:"url"`
	Secret    string    `json:"-"`
	EventsCSV string    `json:"-"`
	Events    []string  `json:"events,omitempty"`
	Active    bool      `json:"active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type WebhookDelivery struct {
	ID             int64     `json:"id"`
	RepoID         int64     `json:"repo_id"`
	WebhookID      int64     `json:"webhook_id"`
	Event          string    `json:"event"`
	DeliveryUID    string    `json:"delivery_uid"`
	Attempt        int       `json:"attempt"`
	StatusCode     int       `json:"status_code"`
	Success        bool      `json:"success"`
	Error          string    `json:"error,omitempty"`
	RequestBody    string    `json:"request_body,omitempty"`
	ResponseBody   string    `json:"response_body,omitempty"`
	DurationMS     int64     `json:"duration_ms"`
	RedeliveryOfID *int64    `json:"redelivery_of_id,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

type WebhookDeliveryJob struct {
	ID             int64      `json:"id"`
	RepoID         int64      `json:"repo_id"`
	WebhookID      int64      `json:"webhook_id"`
	TenantID       string     `json:"-"`
	Event          string     `json:"event"`
	DeliveryUID    string     `json:"delivery_uid"`
	RequestBody    string     `json:"request_body"`
	RedeliveryOfID *int64     `json:"redelivery_of_id,omitempty"`
	Status         string     `json:"status"`
	AttemptCount   int        `json:"attempt_count"`
	MaxAttempts    int        `json:"max_attempts"`
	LastError      string     `json:"last_error,omitempty"`
	NextAttemptAt  time.Time  `json:"next_attempt_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
}

type Issue struct {
	ID         int64           `json:"id"`
	RepoID     int64           `json:"repo_id"`
	Number     int             `json:"number"`
	Title      string          `json:"title"`
	Body       string          `json:"body"`
	State      string          `json:"state"` // "open", "closed"
	AuthorID   int64           `json:"author_id"`
	AuthorName string          `json:"author_name,omitempty"`
	Labels     []IssueLabel    `json:"labels"`
	Assignees  []IssueAssignee `json:"assignees"`
	CreatedAt  time.Time       `json:"created_at"`
	ClosedAt   *time.Time      `json:"closed_at,omitempty"`
}

type IssueComment struct {
	ID         int64     `json:"id"`
	IssueID    int64     `json:"issue_id"`
	AuthorID   int64     `json:"author_id"`
	AuthorName string    `json:"author_name,omitempty"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
}

type Notification struct {
	ID           int64      `json:"id"`
	UserID       int64      `json:"user_id"`
	ActorID      int64      `json:"actor_id"`
	ActorName    string     `json:"actor_name,omitempty"`
	Type         string     `json:"type"`
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	ResourcePath string     `json:"resource_path,omitempty"`
	RepoID       *int64     `json:"repo_id,omitempty"`
	PRID         *int64     `json:"pr_id,omitempty"`
	IssueID      *int64     `json:"issue_id,omitempty"`
	ReadAt       *time.Time `json:"read_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

type InterestSignup struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name,omitempty"`
	Company   string    `json:"company,omitempty"`
	Message   string    `json:"message,omitempty"`
	Source    string    `json:"source,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

const EntitlementFeaturePrivateRepos = "private_repos"

const (
	EntitlementFeatureProBundle      = "pro_bundle"
	EntitlementFeatureTeamBundle     = "team_bundle"
	EntitlementFeatureSemanticSearch = "semantic_search"
	EntitlementFeatureContextPacking = "context_packing"
	EntitlementFeatureCoordRelay     = "coord_relay"
	EntitlementFeatureMergeIntel     = "merge_intelligence"
)

type UserEntitlement struct {
	ID                 int64      `json:"id"`
	UserID             int64      `json:"user_id"`
	Feature            string     `json:"feature"`
	Source             string     `json:"source"`
	ExternalCustomerID string     `json:"external_customer_id,omitempty"`
	Active             bool       `json:"active"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
	MetadataJSON       string     `json:"metadata_json,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type AgentToken struct {
	ID          int64      `json:"id"`
	UserID      int64      `json:"user_id"`
	RepoID      *int64     `json:"repo_id,omitempty"`
	RepoOwner   string     `json:"repo_owner,omitempty"`
	RepoName    string     `json:"repo_name,omitempty"`
	Name        string     `json:"name"`
	TokenHash   string     `json:"-"`
	TokenPrefix string     `json:"token_prefix"`
	AgentType   string     `json:"agent_type"` // "claude", "codex", "cursor", "custom"
	Scopes      string     `json:"scopes"`     // "*", "read", "write"
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

type HashMapping struct {
	RepoID     int64  `json:"repo_id"`
	GotHash    string `json:"got_hash"`
	GitHash    string `json:"git_hash"`
	ObjectType string `json:"object_type"`
}

type CommitMetadata struct {
	RepoID      int64     `json:"repo_id"`
	CommitHash  string    `json:"commit_hash"`
	Generation  int64     `json:"generation"`
	ParentCount int       `json:"parent_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type IndexJobType string

const (
	IndexJobTypeCommitIndex IndexJobType = "commit_index"
)

type IndexJobStatus string

const (
	IndexJobQueued     IndexJobStatus = "queued"
	IndexJobInProgress IndexJobStatus = "in_progress"
	IndexJobCompleted  IndexJobStatus = "completed"
	IndexJobFailed     IndexJobStatus = "failed"
)

type IndexingJob struct {
	ID            int64          `json:"id"`
	RepoID        int64          `json:"repo_id"`
	TenantID      string         `json:"tenant_id,omitempty"`
	CommitHash    string         `json:"commit_hash"`
	JobType       IndexJobType   `json:"job_type"`
	Status        IndexJobStatus `json:"status"`
	AttemptCount  int            `json:"attempt_count"`
	MaxAttempts   int            `json:"max_attempts"`
	LastError     string         `json:"last_error,omitempty"`
	NextAttemptAt time.Time      `json:"next_attempt_at"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
	StartedAt     *time.Time     `json:"started_at,omitempty"`
	CompletedAt   *time.Time     `json:"completed_at,omitempty"`
}

type EntityIdentity struct {
	RepoID          int64     `json:"repo_id"`
	StableID        string    `json:"stable_id"`
	Name            string    `json:"name"`
	DeclKind        string    `json:"decl_kind"`
	Receiver        string    `json:"receiver,omitempty"`
	FirstSeenCommit string    `json:"first_seen_commit"`
	LastSeenCommit  string    `json:"last_seen_commit"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type EntityVersion struct {
	RepoID     int64     `json:"repo_id"`
	StableID   string    `json:"stable_id"`
	CommitHash string    `json:"commit_hash"`
	Path       string    `json:"path"`
	EntityHash string    `json:"entity_hash"`
	BodyHash   string    `json:"body_hash"`
	Name       string    `json:"name"`
	DeclKind   string    `json:"decl_kind"`
	Receiver   string    `json:"receiver,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type EntityIndexEntry struct {
	RepoID     int64     `json:"repo_id"`
	CommitHash string    `json:"commit_hash"`
	FilePath   string    `json:"file_path"`
	SymbolKey  string    `json:"symbol_key"`
	StableID   string    `json:"stable_id,omitempty"`
	Kind       string    `json:"kind"`
	Name       string    `json:"name"`
	Signature  string    `json:"signature,omitempty"`
	Receiver   string    `json:"receiver,omitempty"`
	Language   string    `json:"language,omitempty"`
	DocComment string    `json:"doc_comment,omitempty"`
	StartLine  int       `json:"start_line"`
	EndLine    int       `json:"end_line"`
	CreatedAt  time.Time `json:"created_at"`
}

type XRefDefinition struct {
	RepoID      int64     `json:"repo_id"`
	CommitHash  string    `json:"commit_hash"`
	EntityID    string    `json:"entity_id"`
	File        string    `json:"file"`
	PackageName string    `json:"package_name"`
	Kind        string    `json:"kind"`
	Name        string    `json:"name"`
	Signature   string    `json:"signature,omitempty"`
	Receiver    string    `json:"receiver,omitempty"`
	StartLine   int       `json:"start_line"`
	EndLine     int       `json:"end_line"`
	Callable    bool      `json:"callable"`
	CreatedAt   time.Time `json:"created_at"`
}

type XRefEdge struct {
	RepoID         int64     `json:"repo_id"`
	CommitHash     string    `json:"commit_hash"`
	SourceEntityID string    `json:"source_entity_id"`
	TargetEntityID string    `json:"target_entity_id"`
	Kind           string    `json:"kind"` // "call", "type_ref", "import"
	SourceFile     string    `json:"source_file"`
	SourceLine     int       `json:"source_line"`
	Resolution     string    `json:"resolution,omitempty"`
	Count          int       `json:"count"`
	CreatedAt      time.Time `json:"created_at"`
}

// PushMirror configures an outbound Git Smart HTTP mirror (e.g. GitHub) that
// Orchard syncs automatically whenever branches or tags are pushed.
type PushMirror struct {
	ID         int64      `json:"id"`
	RepoID     int64      `json:"repo_id"`
	RemoteURL  string     `json:"remote_url"`
	AuthToken  string     `json:"-"`
	HasToken   bool       `json:"has_token"`
	Enabled    bool       `json:"enabled"`
	SyncOnPush bool       `json:"sync_on_push"`
	LastSyncAt *time.Time `json:"last_sync_at,omitempty"`
	LastStatus string     `json:"last_status"`
	LastError  string     `json:"last_error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}
