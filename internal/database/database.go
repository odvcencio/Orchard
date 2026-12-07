package database

import (
	"context"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

// UserStore covers user accounts, sessions, magic links, SSH auth challenges,
// WebAuthn credentials, entitlements, SSH keys, and interest signups.
type UserStore interface {
	// Users
	CreateUser(ctx context.Context, user *models.User) error
	GetUserByID(ctx context.Context, id int64) (*models.User, error)
	GetUsersByIDs(ctx context.Context, ids []int64) (map[int64]*models.User, error)
	GetUserByUsername(ctx context.Context, username string) (*models.User, error)
	GetUserByEmail(ctx context.Context, email string) (*models.User, error)
	HasVerifiedEmail(ctx context.Context, userID int64) (bool, error)
	HasWebAuthnCredential(ctx context.Context, userID int64) (bool, error)
	MarkEmailVerified(ctx context.Context, userID int64) error
	UpdateUserPassword(ctx context.Context, userID int64, passwordHash string) error
	UpdateUserProfile(ctx context.Context, userID int64, username, email string) error
	UpsertUserEntitlement(ctx context.Context, entitlement *models.UserEntitlement) error
	HasUserEntitlement(ctx context.Context, userID int64, feature string, at time.Time) (bool, error)
	GetUserEntitlements(ctx context.Context, userID int64) ([]*models.UserEntitlement, error)
	CreateMagicLinkToken(ctx context.Context, token *models.MagicLinkToken) error
	ConsumeMagicLinkToken(ctx context.Context, tokenHash string, now time.Time) (*models.User, error)
	CreateSSHAuthChallenge(ctx context.Context, challenge *models.SSHAuthChallenge) error
	ConsumeSSHAuthChallenge(ctx context.Context, id string, now time.Time) (*models.SSHAuthChallenge, error)
	CreateWebAuthnCredential(ctx context.Context, credential *models.WebAuthnCredential) error
	ListWebAuthnCredentials(ctx context.Context, userID int64) ([]models.WebAuthnCredential, error)
	GetWebAuthnCredentialByCredentialID(ctx context.Context, credentialID string) (*models.WebAuthnCredential, error)
	UpdateWebAuthnCredential(ctx context.Context, credential *models.WebAuthnCredential) error
	DeleteWebAuthnCredential(ctx context.Context, id, userID int64) error
	CreateWebAuthnSession(ctx context.Context, session *models.WebAuthnSession) error
	ConsumeWebAuthnSession(ctx context.Context, id, flow string, now time.Time) (*models.WebAuthnSession, error)

	// OAuth Identities
	UpsertOAuthIdentity(ctx context.Context, identity *models.OAuthIdentity) error
	GetOAuthIdentity(ctx context.Context, provider, providerUserID string) (*models.OAuthIdentity, error)
	ListOAuthIdentities(ctx context.Context, userID int64) ([]models.OAuthIdentity, error)
	DeleteOAuthIdentity(ctx context.Context, userID int64, provider string) error
	CreateUserSession(ctx context.Context, session *models.UserSession) error
	GetUserSession(ctx context.Context, sessionID string) (*models.UserSession, error)
	TouchUserSession(ctx context.Context, sessionID string, usedAt, expiresAt time.Time) error
	RevokeUserSession(ctx context.Context, sessionID string, userID int64, revokedAt time.Time) error
	CleanupExpiredAuthArtifacts(ctx context.Context, now time.Time) (models.AuthCleanupResult, error)

	// SSH Keys
	CreateSSHKey(ctx context.Context, key *models.SSHKey) error
	ListSSHKeys(ctx context.Context, userID int64) ([]models.SSHKey, error)
	GetSSHKeyByFingerprint(ctx context.Context, fingerprint string) (*models.SSHKey, error)
	DeleteSSHKey(ctx context.Context, id, userID int64) error

	// Interest Signups
	CreateInterestSignup(ctx context.Context, signup *models.InterestSignup) error
	ListInterestSignupsPage(ctx context.Context, limit, offset int) ([]models.InterestSignup, error)
}

// RepoStore covers repository CRUD, stars, and collaborators.
type RepoStore interface {
	// Repositories
	CreateRepository(ctx context.Context, repo *models.Repository) error
	UpdateRepositoryStoragePath(ctx context.Context, id int64, storagePath string) error
	CloneRepoMetadata(ctx context.Context, sourceRepoID, targetRepoID int64) error
	GetRepository(ctx context.Context, ownerName, repoName string) (*models.Repository, error)
	GetRepositoryByRedirect(ctx context.Context, ownerName, repoName string) (*models.Repository, error)
	GetRepositoryByID(ctx context.Context, id int64) (*models.Repository, error)
	ListUserRepositories(ctx context.Context, userID int64) ([]models.Repository, error)
	ListUserRepositoriesPage(ctx context.Context, userID int64, limit, offset int) ([]models.Repository, error)
	CountUserOwnedRepositoriesByVisibility(ctx context.Context, userID int64, isPrivate bool) (int, error)
	ListRepositoryForks(ctx context.Context, parentRepoID int64) ([]models.Repository, error)
	ListRepositoryForksPage(ctx context.Context, parentRepoID int64, limit, offset int) ([]models.Repository, error)
	ListPublicRepositoriesPage(ctx context.Context, sort string, limit, offset int) ([]models.Repository, error)
	ListPublicRepositoriesByOwner(ctx context.Context, ownerName string) ([]models.Repository, error)
	UpdateRepository(ctx context.Context, repo *models.Repository) error
	TransferRepository(ctx context.Context, repoID int64, ownerUserID, ownerOrgID *int64, name string) error
	CreateRepoPathRedirect(ctx context.Context, redirect *models.RepoPathRedirect) error
	DeleteRepository(ctx context.Context, id int64) error

	// Stars
	AddRepoStar(ctx context.Context, repoID, userID int64) error
	RemoveRepoStar(ctx context.Context, repoID, userID int64) error
	IsRepoStarred(ctx context.Context, repoID, userID int64) (bool, error)
	CountRepoStars(ctx context.Context, repoID int64) (int, error)
	ListRepoStargazers(ctx context.Context, repoID int64) ([]models.User, error)
	ListRepoStargazersPage(ctx context.Context, repoID int64, limit, offset int) ([]models.User, error)
	ListUserStarredRepositories(ctx context.Context, userID int64) ([]models.Repository, error)
	ListUserStarredRepositoriesPage(ctx context.Context, userID int64, limit, offset int) ([]models.Repository, error)

	// Collaborators
	AddCollaborator(ctx context.Context, c *models.Collaborator) error
	GetCollaborator(ctx context.Context, repoID, userID int64) (*models.Collaborator, error)
	ListCollaborators(ctx context.Context, repoID int64) ([]models.Collaborator, error)
	ListCollaboratorsPage(ctx context.Context, repoID int64, limit, offset int) ([]models.Collaborator, error)
	RemoveCollaborator(ctx context.Context, repoID, userID int64) error

	// Team Access
	AddRepoTeamAccess(ctx context.Context, access *models.RepoTeamAccess) error
	ListRepoTeamAccess(ctx context.Context, repoID int64) ([]models.RepoTeamAccess, error)
	ListRepoTeamAccessPage(ctx context.Context, repoID int64, limit, offset int) ([]models.RepoTeamAccess, error)
	RemoveRepoTeamAccess(ctx context.Context, repoID, teamID int64) error
	ClearRepoTeamAccess(ctx context.Context, repoID int64) error
	HasRepoTeamAccessRules(ctx context.Context, repoID int64) (bool, error)
	GetRepoTeamPermissions(ctx context.Context, repoID, userID int64) (models.CollaboratorPermissions, bool, error)
}

// ReleaseStore covers release-asset metadata for tag-backed releases.
type ReleaseStore interface {
	CreateReleaseAsset(ctx context.Context, asset *models.ReleaseAsset) error
	GetReleaseAsset(ctx context.Context, repoID, assetID int64) (*models.ReleaseAsset, error)
	ListReleaseAssets(ctx context.Context, repoID int64) ([]models.ReleaseAsset, error)
	DeleteReleaseAsset(ctx context.Context, repoID, assetID int64) error
}

// PRStore covers pull requests, PR comments, PR reviews, branch protection rules,
// protected tag rules, check runs, and runner tokens.
type PRStore interface {
	// Pull Requests
	CreatePullRequest(ctx context.Context, pr *models.PullRequest) error
	GetPullRequestByID(ctx context.Context, id int64) (*models.PullRequest, error)
	GetPullRequest(ctx context.Context, repoID int64, number int) (*models.PullRequest, error)
	ListPullRequests(ctx context.Context, repoID int64, state string) ([]models.PullRequest, error)
	ListPullRequestsPage(ctx context.Context, repoID int64, state string, limit, offset int) ([]models.PullRequest, error)
	UpdatePullRequest(ctx context.Context, pr *models.PullRequest) error

	// PR Comments
	CreatePRComment(ctx context.Context, comment *models.PRComment) error
	GetPRComment(ctx context.Context, commentID int64) (*models.PRComment, error)
	ListPRComments(ctx context.Context, prID int64) ([]models.PRComment, error)
	ListPRCommentsPage(ctx context.Context, prID int64, limit, offset int) ([]models.PRComment, error)
	DeletePRComment(ctx context.Context, commentID, authorID int64) error

	// PR Reviews
	CreatePRReview(ctx context.Context, review *models.PRReview) error
	ListPRReviews(ctx context.Context, prID int64) ([]models.PRReview, error)
	ListPRReviewsPage(ctx context.Context, prID int64, limit, offset int) ([]models.PRReview, error)
	DismissPRReview(ctx context.Context, prID, reviewID, dismissedByUserID int64, reason string, dismissedAt time.Time) error
	DismissApprovedReviewsByPRID(ctx context.Context, prID int64, reason string, dismissedAt time.Time) (int, error)

	// Branch Protection
	UpsertBranchProtectionRule(ctx context.Context, rule *models.BranchProtectionRule) error
	GetBranchProtectionRule(ctx context.Context, repoID int64, branch string) (*models.BranchProtectionRule, error)
	DeleteBranchProtectionRule(ctx context.Context, repoID int64, branch string) error
	UpsertProtectedTagRule(ctx context.Context, rule *models.ProtectedTagRule) error
	GetProtectedTagRule(ctx context.Context, repoID int64, pattern string) (*models.ProtectedTagRule, error)
	ListProtectedTagRules(ctx context.Context, repoID int64) ([]models.ProtectedTagRule, error)
	DeleteProtectedTagRule(ctx context.Context, repoID int64, pattern string) error

	// PR Check Runs
	UpsertPRCheckRun(ctx context.Context, run *models.PRCheckRun) error
	ListPRCheckRuns(ctx context.Context, prID int64) ([]models.PRCheckRun, error)
	ListPRCheckRunsPage(ctx context.Context, prID int64, limit, offset int) ([]models.PRCheckRun, error)
	CreateRepoWorkflow(ctx context.Context, workflow *models.RepoWorkflow) error
	ListRepoWorkflows(ctx context.Context, repoID int64) ([]models.RepoWorkflow, error)
	GetRepoWorkflow(ctx context.Context, repoID, workflowID int64) (*models.RepoWorkflow, error)
	CreateWorkflowRun(ctx context.Context, run *models.WorkflowRun) error
	GetWorkflowRun(ctx context.Context, repoID, runID int64) (*models.WorkflowRun, error)
	ListWorkflowRunsPage(ctx context.Context, repoID int64, limit, offset int) ([]models.WorkflowRun, error)
	UpsertWorkflowRunFromPRCheck(ctx context.Context, run *models.WorkflowRun) error
	GetWorkflowRunDetail(ctx context.Context, repoID, runID int64) (*models.WorkflowRunDetail, error)
	UpdateWorkflowRunLog(ctx context.Context, repoID, runID int64, logText string) error
	CreateWorkflowRunArtifact(ctx context.Context, artifact *models.WorkflowRunArtifact) error
	GetWorkflowRunArtifact(ctx context.Context, repoID, runID, artifactID int64) (*models.WorkflowRunArtifact, error)
	ListWorkflowRunArtifacts(ctx context.Context, repoID, runID int64) ([]models.WorkflowRunArtifact, error)
	CreateRepoRunnerToken(ctx context.Context, token *models.RepoRunnerToken) error
	ListRepoRunnerTokens(ctx context.Context, repoID int64) ([]models.RepoRunnerToken, error)
	DeleteRepoRunnerToken(ctx context.Context, repoID, tokenID int64) error
	GetRepoRunnerTokenByHash(ctx context.Context, tokenHash string) (*models.RepoRunnerToken, error)
	TouchRepoRunnerTokenUsed(ctx context.Context, tokenID int64, usedAt time.Time) error
}

// IssueStore covers issues and issue comments.
type IssueStore interface {
	// Issues
	CreateIssue(ctx context.Context, issue *models.Issue) error
	GetIssue(ctx context.Context, repoID int64, number int) (*models.Issue, error)
	ListIssues(ctx context.Context, repoID int64, state string) ([]models.Issue, error)
	ListIssuesPage(ctx context.Context, repoID int64, state string, limit, offset int) ([]models.Issue, error)
	UpdateIssue(ctx context.Context, issue *models.Issue) error
	ListIssueLabelsForIssues(ctx context.Context, issueIDs []int64) (map[int64][]models.IssueLabel, error)
	ListIssueAssigneesForIssues(ctx context.Context, issueIDs []int64) (map[int64][]models.IssueAssignee, error)

	// Issue Comments
	CreateIssueComment(ctx context.Context, comment *models.IssueComment) error
	ListIssueComments(ctx context.Context, issueID int64) ([]models.IssueComment, error)
	ListIssueCommentsPage(ctx context.Context, issueID int64, limit, offset int) ([]models.IssueComment, error)
	DeleteIssueComment(ctx context.Context, commentID, authorID int64) error
}

// WebhookStore covers webhooks, webhook deliveries, and the webhook delivery job queue.
type WebhookStore interface {
	// Webhooks
	CreateWebhook(ctx context.Context, hook *models.Webhook) error
	GetWebhook(ctx context.Context, repoID, webhookID int64) (*models.Webhook, error)
	ListWebhooks(ctx context.Context, repoID int64) ([]models.Webhook, error)
	ListWebhooksPage(ctx context.Context, repoID int64, limit, offset int) ([]models.Webhook, error)
	DeleteWebhook(ctx context.Context, repoID, webhookID int64) error

	// Webhook Deliveries
	CreateWebhookDelivery(ctx context.Context, delivery *models.WebhookDelivery) error
	GetWebhookDelivery(ctx context.Context, repoID, webhookID, deliveryID int64) (*models.WebhookDelivery, error)
	ListWebhookDeliveries(ctx context.Context, repoID, webhookID int64) ([]models.WebhookDelivery, error)
	ListWebhookDeliveriesPage(ctx context.Context, repoID, webhookID int64, limit, offset int) ([]models.WebhookDelivery, error)

	// Webhook Jobs
	EnqueueWebhookDeliveryJob(ctx context.Context, job *models.WebhookDeliveryJob) error
	ClaimWebhookDeliveryJob(ctx context.Context, now time.Time) (*models.WebhookDeliveryJob, error)
	CompleteWebhookDeliveryJob(ctx context.Context, jobID int64, attemptCount int, status, lastError string, completedAt time.Time) error
	RequeueWebhookDeliveryJob(ctx context.Context, jobID int64, attemptCount int, lastError string, nextAttemptAt time.Time) error
}

// CodeIntelStore covers hash mappings, commit metadata, merge base cache, indexing jobs,
// entity identity/version/index, and XRef graph data.
type CodeIntelStore interface {
	// Hash Mapping
	SetHashMapping(ctx context.Context, m *models.HashMapping) error
	SetHashMappings(ctx context.Context, mappings []models.HashMapping) error
	GetGotHash(ctx context.Context, repoID int64, gitHash string) (string, error)
	GetGitHash(ctx context.Context, repoID int64, gotHash string) (string, error)

	// Commit Metadata
	UpsertCommitMetadata(ctx context.Context, metadata *models.CommitMetadata) error
	GetCommitMetadata(ctx context.Context, repoID int64, commitHash string) (*models.CommitMetadata, bool, error)
	SetMergeBaseCache(ctx context.Context, repoID int64, leftHash, rightHash, baseHash string) error
	GetMergeBaseCache(ctx context.Context, repoID int64, leftHash, rightHash string) (string, bool, error)

	// Indexing Jobs
	EnqueueIndexingJob(ctx context.Context, job *models.IndexingJob) error
	ClaimIndexingJob(ctx context.Context) (*models.IndexingJob, error)
	CompleteIndexingJob(ctx context.Context, jobID int64, status models.IndexJobStatus, errMsg string) error
	RequeueIndexingJob(ctx context.Context, jobID int64, errMsg string, nextAttemptAt time.Time) error
	GetIndexingJobStatus(ctx context.Context, repoID int64, commitHash string) (*models.IndexingJob, error)
	SetCommitIndex(ctx context.Context, repoID int64, commitHash, indexHash string) error
	GetCommitIndex(ctx context.Context, repoID int64, commitHash string) (string, error)
	SetGitTreeEntryModes(ctx context.Context, repoID int64, gotTreeHash string, modes map[string]string) error
	GetGitTreeEntryModes(ctx context.Context, repoID int64, gotTreeHash string) (map[string]string, error)

	// Entity Identity / Version / Index
	UpsertEntityIdentity(ctx context.Context, identity *models.EntityIdentity) error
	SetEntityVersion(ctx context.Context, version *models.EntityVersion) error
	ListEntityVersionsByCommit(ctx context.Context, repoID int64, commitHash string) ([]models.EntityVersion, error)
	CountEntityVersionsByCommitFiltered(ctx context.Context, repoID int64, commitHash, stableID, name, bodyHash string) (int, error)
	ListEntityVersionsByCommitFilteredPage(ctx context.Context, repoID int64, commitHash, stableID, name, bodyHash string, limit, offset int) ([]models.EntityVersion, error)
	HasEntityVersionsForCommit(ctx context.Context, repoID int64, commitHash string) (bool, error)
	SetEntityIndexEntries(ctx context.Context, repoID int64, commitHash string, entries []models.EntityIndexEntry) error
	ListEntityIndexEntriesByCommit(ctx context.Context, repoID int64, commitHash, kind string, limit int) ([]models.EntityIndexEntry, error)
	SearchEntityIndexEntries(ctx context.Context, repoID int64, commitHash, textQuery, kind string, limit int) ([]models.EntityIndexEntry, error)
	HasEntityIndexForCommit(ctx context.Context, repoID int64, commitHash string) (bool, error)

	// XRef Graph
	SetCommitXRefGraph(ctx context.Context, repoID int64, commitHash string, defs []models.XRefDefinition, edges []models.XRefEdge) error
	HasXRefGraphForCommit(ctx context.Context, repoID int64, commitHash string) (bool, error)
	FindXRefDefinitionsByName(ctx context.Context, repoID int64, commitHash, name string) ([]models.XRefDefinition, error)
	GetXRefDefinition(ctx context.Context, repoID int64, commitHash, entityID string) (*models.XRefDefinition, error)
	ListXRefEdgesFrom(ctx context.Context, repoID int64, commitHash, sourceEntityID, kind string) ([]models.XRefEdge, error)
	ListXRefEdgesTo(ctx context.Context, repoID int64, commitHash, targetEntityID, kind string) ([]models.XRefEdge, error)
}

// NotificationStore covers user notification creation, listing, and read-state management.
type NotificationStore interface {
	CreateNotification(ctx context.Context, n *models.Notification) error
	ListNotifications(ctx context.Context, userID int64, unreadOnly bool) ([]models.Notification, error)
	ListNotificationsPage(ctx context.Context, userID int64, unreadOnly bool, limit, offset int) ([]models.Notification, error)
	CountUnreadNotifications(ctx context.Context, userID int64) (int, error)
	MarkNotificationRead(ctx context.Context, id, userID int64) error
	MarkAllNotificationsRead(ctx context.Context, userID int64) error
}

// OrgStore covers organizations, org members, org teams, and org repositories.
type OrgStore interface {
	// Organizations
	CreateOrg(ctx context.Context, o *models.Org) error
	GetOrg(ctx context.Context, name string) (*models.Org, error)
	GetOrgByID(ctx context.Context, id int64) (*models.Org, error)
	ListUserOrgs(ctx context.Context, userID int64) ([]models.Org, error)
	ListUserOrgsPage(ctx context.Context, userID int64, limit, offset int) ([]models.Org, error)
	DeleteOrg(ctx context.Context, id int64) error

	// Org Members
	AddOrgMember(ctx context.Context, m *models.OrgMember) error
	GetOrgMember(ctx context.Context, orgID, userID int64) (*models.OrgMember, error)
	ListOrgMembers(ctx context.Context, orgID int64) ([]models.OrgMember, error)
	ListOrgMembersPage(ctx context.Context, orgID int64, limit, offset int) ([]models.OrgMember, error)
	RemoveOrgMember(ctx context.Context, orgID, userID int64) error

	// Org Teams
	CreateOrgTeam(ctx context.Context, team *models.OrgTeam) error
	GetOrgTeam(ctx context.Context, orgID int64, slug string) (*models.OrgTeam, error)
	GetOrgTeamByID(ctx context.Context, teamID int64) (*models.OrgTeam, error)
	ListOrgTeams(ctx context.Context, orgID int64) ([]models.OrgTeam, error)
	ListOrgTeamsPage(ctx context.Context, orgID int64, limit, offset int) ([]models.OrgTeam, error)
	DeleteOrgTeam(ctx context.Context, orgID, teamID int64) error
	AddOrgTeamMember(ctx context.Context, teamID, userID int64) error
	ListOrgTeamMembers(ctx context.Context, teamID int64) ([]models.OrgTeamMember, error)
	ListOrgTeamMembersPage(ctx context.Context, teamID int64, limit, offset int) ([]models.OrgTeamMember, error)
	RemoveOrgTeamMember(ctx context.Context, teamID, userID int64) error

	// Org Repositories
	ListOrgRepositories(ctx context.Context, orgID int64) ([]models.Repository, error)
	ListOrgRepositoriesPage(ctx context.Context, orgID int64, limit, offset int) ([]models.Repository, error)
}

// AgentTokenStore covers agent token creation, listing, revocation, and lookup.
type AgentTokenStore interface {
	CreateAgentToken(ctx context.Context, token *models.AgentToken) error
	ListAgentTokens(ctx context.Context, userID int64) ([]models.AgentToken, error)
	ListAgentTokensForRepo(ctx context.Context, repoID int64) ([]models.AgentToken, error)
	RevokeAgentToken(ctx context.Context, userID, tokenID int64) error
	GetAgentTokenByHash(ctx context.Context, tokenHash string) (*models.AgentToken, error)
	TouchAgentTokenUsed(ctx context.Context, tokenID int64, usedAt time.Time) error
}

// PushMirrorStore covers outbound Git push mirrors configured per repository.
type PushMirrorStore interface {
	CreatePushMirror(ctx context.Context, mirror *models.PushMirror) error
	ListPushMirrors(ctx context.Context, repoID int64) ([]models.PushMirror, error)
	GetPushMirror(ctx context.Context, repoID, id int64) (*models.PushMirror, error)
	UpdatePushMirrorSyncStatus(ctx context.Context, id int64, status, errMsg string, syncedAt time.Time) error
	DeletePushMirror(ctx context.Context, repoID, id int64) error
}

// DB defines the data access interface. Implemented by SQLite and PostgreSQL backends.
type DB interface {
	UserStore
	RepoStore
	ReleaseStore
	PRStore
	IssueStore
	WebhookStore
	PushMirrorStore
	CodeIntelStore
	NotificationStore
	OrgStore
	AgentTokenStore
	Close() error
	Migrate(ctx context.Context) error
	Ping(ctx context.Context) error
}
