package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	gotdiff "github.com/odvcencio/graft/pkg/diff"
	"github.com/odvcencio/graft/pkg/object"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
	"m31labs.dev/canopy/pkg/structdiff"
	"m31labs.dev/canopy/pkg/xref"
)

type MergeGateResult struct {
	Allowed              bool                      `json:"allowed"`
	Reasons              []string                  `json:"reasons,omitempty"`
	EntityOwnerApprovals []EntityOwnerApprovalGate `json:"entity_owner_approvals,omitempty"`
	SourceCommit         string                    `json:"source_commit,omitempty"`
	TargetCommit         string                    `json:"target_commit,omitempty"`
}

type EntityOwnerApprovalGate struct {
	Path            string   `json:"path"`
	EntityKey       string   `json:"entity_key"`
	RequiredOwners  []string `json:"required_owners,omitempty"`
	ApprovedBy      []string `json:"approved_by,omitempty"`
	MissingOwners   []string `json:"missing_owners,omitempty"`
	UnresolvedTeams []string `json:"unresolved_teams,omitempty"`
	Satisfied       bool     `json:"satisfied"`
}

func (s *PRService) UpsertBranchProtectionRule(ctx context.Context, rule *models.BranchProtectionRule) error {
	rule.RequiredChecks = normalizeChecks(rule.RequiredChecks)
	rule.RequiredChecksCSV = strings.Join(rule.RequiredChecks, ",")
	if rule.RequiredApprovals <= 0 {
		rule.RequiredApprovals = 1
	}
	if err := s.db.UpsertBranchProtectionRule(ctx, rule); err != nil {
		return err
	}
	rule.RequiredChecks = parseChecksCSV(rule.RequiredChecksCSV)
	return nil
}

func (s *PRService) GetBranchProtectionRule(ctx context.Context, repoID int64, branch string) (*models.BranchProtectionRule, error) {
	rule, err := s.db.GetBranchProtectionRule(ctx, repoID, branch)
	if err != nil {
		return nil, err
	}
	rule.RequiredChecks = parseChecksCSV(rule.RequiredChecksCSV)
	return rule, nil
}

func (s *PRService) DeleteBranchProtectionRule(ctx context.Context, repoID int64, branch string) error {
	return s.db.DeleteBranchProtectionRule(ctx, repoID, branch)
}

func (s *PRService) UpsertPRCheckRun(ctx context.Context, run *models.PRCheckRun) error {
	run.Name = strings.TrimSpace(run.Name)
	run.Status = normalizeStatus(run.Status)
	run.Conclusion = strings.TrimSpace(strings.ToLower(run.Conclusion))
	if err := s.db.UpsertPRCheckRun(ctx, run); err != nil {
		return err
	}
	return s.syncWorkflowRunFromPRCheck(ctx, run)
}

func (s *PRService) ListPRCheckRuns(ctx context.Context, prID int64) ([]models.PRCheckRun, error) {
	return s.db.ListPRCheckRuns(ctx, prID)
}

func (s *PRService) ListPRCheckRunsPage(ctx context.Context, prID int64, page, perPage int) ([]models.PRCheckRun, error) {
	limit, offset := normalizePage(page, perPage, 50, 200)
	return s.db.ListPRCheckRunsPage(ctx, prID, limit, offset)
}

// EvaluateBranchUpdateGate evaluates branch-protection checks that can be
// enforced for direct ref updates (pushes and deletions).
func (s *PRService) EvaluateBranchUpdateGate(ctx context.Context, repoID int64, branch string, oldHead, newHead object.Hash) ([]string, error) {
	if strings.TrimSpace(branch) == "" {
		return nil, nil
	}

	rule, err := s.GetBranchProtectionRule(ctx, repoID, branch)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if !rule.Enabled {
		return nil, nil
	}
	if newHead == "" {
		return []string{fmt.Sprintf("protected branch %q cannot be deleted", branch)}, nil
	}

	store, err := s.repoSvc.OpenStoreByID(ctx, repoID)
	if err != nil {
		return nil, err
	}

	var reasons []string
	if rule.RequireApprovals || rule.RequireStatusChecks || rule.RequireEntityOwnerApproval || rule.RequireLintPass || rule.RequireNoNewDeadCode {
		reasons = append(reasons, "direct pushes are blocked on this protected branch; open a pull request")
	}
	if rule.RequireSignedCommits {
		signedReasons, err := s.evaluateSignedCommitRange(ctx, store, newHead, oldHead)
		if err != nil {
			return nil, err
		}
		reasons = append(reasons, signedReasons...)
	}

	sort.Strings(reasons)
	return reasons, nil
}

func (s *PRService) EvaluateMergeGate(ctx context.Context, repoID int64, pr *models.PullRequest) (*MergeGateResult, error) {
	result := &MergeGateResult{Allowed: true}
	if pr != nil && pr.IsDraft {
		result.Allowed = false
		result.Reasons = append(result.Reasons, "pull request is still a draft")
		return result, nil
	}

	// Snapshot the source and target commits once so every merge-gate check and
	// the subsequent Merge() execution evaluate the exact same commit pair.
	var srcHash, tgtHash object.Hash
	var snapshotErr error
	if pr != nil {
		store, openErr := s.repoSvc.OpenStoreByID(ctx, repoID)
		if openErr != nil {
			snapshotErr = openErr
		} else if store != nil {
			if h, err := store.Refs.Get("heads/" + pr.SourceBranch); err == nil {
				srcHash = h
				result.SourceCommit = string(h)
			} else if !errors.Is(err, os.ErrNotExist) && !strings.Contains(strings.ToLower(err.Error()), "no such file") {
				snapshotErr = err
			}
			if h, err := store.Refs.Get("heads/" + pr.TargetBranch); err == nil {
				tgtHash = h
				result.TargetCommit = string(h)
			} else if !errors.Is(err, os.ErrNotExist) && !strings.Contains(strings.ToLower(err.Error()), "no such file") {
				snapshotErr = err
			}
		}
	}

	rule, err := s.GetBranchProtectionRule(ctx, repoID, pr.TargetBranch)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return result, nil
		}
		return nil, err
	}
	if !rule.Enabled {
		return result, nil
	}
	if snapshotErr != nil {
		result.Allowed = false
		result.Reasons = append(result.Reasons, fmt.Sprintf("unable to resolve branch snapshot: %v", snapshotErr))
		return result, nil
	}

	var reviews []models.PRReview
	if rule.RequireApprovals || rule.RequireEntityOwnerApproval {
		reviews, err = s.db.ListPRReviews(ctx, pr.ID)
		if err != nil {
			return nil, fmt.Errorf("list reviews: %w", err)
		}
	}

	if rule.RequireApprovals {
		approvals, hasChangesRequested := evaluateApprovals(reviews, pr.AuthorID, string(srcHash))
		if hasChangesRequested {
			result.Reasons = append(result.Reasons, "changes requested review is blocking merge")
		}
		if approvals < rule.RequiredApprovals {
			result.Reasons = append(result.Reasons, fmt.Sprintf("requires %d approving review(s), currently %d", rule.RequiredApprovals, approvals))
		}
	}

	if rule.RequireEntityOwnerApproval {
		reasons, approvals, evalErr := s.evaluateEntityOwnerApprovals(ctx, repoID, pr, reviews, srcHash, tgtHash)
		if evalErr != nil {
			result.Reasons = append(result.Reasons, fmt.Sprintf("unable to evaluate entity owner approvals: %v", evalErr))
		}
		if len(approvals) > 0 {
			result.EntityOwnerApprovals = approvals
		}
		result.Reasons = append(result.Reasons, reasons...)
	}

	if rule.RequireLintPass {
		reasons, evalErr := s.evaluateLintPass(ctx, repoID, pr, srcHash, tgtHash)
		if evalErr != nil {
			result.Reasons = append(result.Reasons, fmt.Sprintf("unable to evaluate lint gate: %v", evalErr))
		}
		result.Reasons = append(result.Reasons, reasons...)
	}

	if rule.RequireNoNewDeadCode {
		reasons, evalErr := s.evaluateNoNewDeadCode(ctx, repoID, pr, srcHash, tgtHash)
		if evalErr != nil {
			result.Reasons = append(result.Reasons, fmt.Sprintf("unable to evaluate dead-code gate: %v", evalErr))
		}
		result.Reasons = append(result.Reasons, reasons...)
	}

	if rule.RequireSignedCommits {
		reasons, evalErr := s.evaluateSignedCommits(ctx, repoID, pr, srcHash, tgtHash)
		if evalErr != nil {
			result.Reasons = append(result.Reasons, fmt.Sprintf("unable to evaluate signed-commit gate: %v", evalErr))
		}
		result.Reasons = append(result.Reasons, reasons...)
	}

	if rule.RequireStatusChecks {
		runs, err := s.db.ListPRCheckRuns(ctx, pr.ID)
		if err != nil {
			return nil, fmt.Errorf("list check runs: %w", err)
		}
		missing := evaluateRequiredChecks(rule.RequiredChecks, runs, string(srcHash))
		for _, reason := range missing {
			result.Reasons = append(result.Reasons, reason)
		}
	}

	result.Allowed = len(result.Reasons) == 0
	return result, nil
}

func (s *PRService) evaluateEntityOwnerApprovals(ctx context.Context, repoID int64, pr *models.PullRequest, reviews []models.PRReview, srcHash, tgtHash object.Hash) ([]string, []EntityOwnerApprovalGate, error) {
	store, err := s.repoSvc.OpenStoreByID(ctx, repoID)
	if err != nil {
		return nil, nil, err
	}
	repo, err := s.repoSvc.GetByID(ctx, repoID)
	if err != nil {
		return nil, nil, err
	}

	cfg, err := loadGraftOwnersForCommit(store, pr.TargetBranch, tgtHash)
	if err != nil {
		return nil, nil, err
	}
	if len(cfg.rules) == 0 {
		return nil, nil, nil
	}

	changes, err := listPREntityChanges(store, pr.SourceBranch, pr.TargetBranch, srcHash, tgtHash)
	if err != nil {
		return nil, nil, err
	}
	if len(changes) == 0 {
		return nil, nil, nil
	}

	approvedUsers := make(map[string]bool, len(reviews))
	for authorID, review := range latestReviewsByAuthor(reviews, string(srcHash)) {
		if authorID == pr.AuthorID {
			continue
		}
		if review.DismissedAt != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(review.State), models.ReviewStateApproved) {
			u := strings.ToLower(strings.TrimSpace(review.AuthorName))
			if u != "" {
				approvedUsers[u] = true
			}
		}
	}

	reasons := make([]string, 0)
	approvals := make([]EntityOwnerApprovalGate, 0, len(changes))
	seenReasons := make(map[string]bool)
	for _, ch := range changes {
		owners := cfg.ownersForChange(ch)
		if len(owners) == 0 {
			continue
		}

		requiredUsers, unresolvedTeams, err := cfg.resolveOwners(ctx, s.repoSvc.db, repo, owners)
		if err != nil {
			return nil, nil, err
		}

		approval := EntityOwnerApprovalGate{
			Path:            ch.Path,
			EntityKey:       ch.Key,
			RequiredOwners:  append([]string(nil), requiredUsers...),
			UnresolvedTeams: append([]string(nil), unresolvedTeams...),
		}
		if len(unresolvedTeams) > 0 {
			reason := fmt.Sprintf("entity %q references undefined team(s): %s", ch.Key, formatTeamRefs(unresolvedTeams))
			if !seenReasons[reason] {
				seenReasons[reason] = true
				reasons = append(reasons, reason)
			}
		}
		for _, user := range requiredUsers {
			if approvedUsers[user] {
				approval.ApprovedBy = append(approval.ApprovedBy, user)
				continue
			}
			approval.MissingOwners = append(approval.MissingOwners, user)
		}
		approval.Satisfied = len(approval.ApprovedBy) > 0
		if len(approval.RequiredOwners) > 0 || len(approval.UnresolvedTeams) > 0 {
			approvals = append(approvals, approval)
		}

		if len(requiredUsers) == 0 || approval.Satisfied {
			continue
		}

		reason := fmt.Sprintf("entity %q requires approval from %s", ch.Key, formatUserMentions(requiredUsers))
		if !seenReasons[reason] {
			seenReasons[reason] = true
			reasons = append(reasons, reason)
		}
	}

	sort.Slice(approvals, func(i, j int) bool {
		if approvals[i].Path == approvals[j].Path {
			return approvals[i].EntityKey < approvals[j].EntityKey
		}
		return approvals[i].Path < approvals[j].Path
	})
	sort.Strings(reasons)
	return reasons, approvals, nil
}

func (s *PRService) evaluateLintPass(ctx context.Context, repoID int64, pr *models.PullRequest, srcHash, tgtHash object.Hash) ([]string, error) {
	store, err := s.repoSvc.OpenStoreByID(ctx, repoID)
	if err != nil {
		return nil, err
	}

	changedSet, srcMap, srcFiles, err := resolveChangedFiles(store, pr.SourceBranch, pr.TargetBranch, srcHash, tgtHash)
	if err != nil {
		return nil, err
	}
	if len(changedSet) == 0 {
		return nil, nil
	}

	tmpDir, sourceDataByPath, err := materializeSourceTree(store, srcFiles, changedSet)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	parseErrByPath, symbolCountByPath, err := buildLintIndex(tmpDir)
	if err != nil {
		return nil, err
	}

	reasons := collectLintViolations(changedSet, srcMap, parseErrByPath, symbolCountByPath, sourceDataByPath)
	return reasons, nil
}

// resolveChangedFiles resolves the source and target branch heads, flattens their
// trees, and returns the set of changed paths along with the source file map and list.
func resolveChangedFiles(store *gotstore.RepoStore, srcBranch, tgtBranch string, srcHash, tgtHash object.Hash) (map[string]struct{}, map[string]FileEntry, []FileEntry, error) {
	var err error
	if srcHash == "" {
		srcHash, err = store.Refs.Get("heads/" + srcBranch)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("resolve source branch %q: %w", srcBranch, err)
		}
	}
	if tgtHash == "" {
		tgtHash, err = store.Refs.Get("heads/" + tgtBranch)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("resolve target branch %q: %w", tgtBranch, err)
		}
	}
	srcCommit, err := store.Objects.ReadCommit(srcHash)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read source commit %q: %w", string(srcHash), err)
	}
	tgtCommit, err := store.Objects.ReadCommit(tgtHash)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read target commit %q: %w", string(tgtHash), err)
	}

	srcFiles, err := flattenTree(store.Objects, srcCommit.TreeHash, "")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("flatten source tree: %w", err)
	}
	tgtFiles, err := flattenTree(store.Objects, tgtCommit.TreeHash, "")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("flatten target tree: %w", err)
	}

	srcMap := make(map[string]FileEntry, len(srcFiles))
	for _, f := range srcFiles {
		srcMap[f.Path] = f
	}
	tgtMap := make(map[string]FileEntry, len(tgtFiles))
	for _, f := range tgtFiles {
		tgtMap[f.Path] = f
	}

	changedSet := make(map[string]struct{})
	for path, srcEntry := range srcMap {
		if tgtEntry, ok := tgtMap[path]; !ok || tgtEntry.BlobHash != srcEntry.BlobHash {
			changedSet[path] = struct{}{}
		}
	}
	for path := range tgtMap {
		if _, ok := srcMap[path]; !ok {
			changedSet[path] = struct{}{}
		}
	}
	return changedSet, srcMap, srcFiles, nil
}

// materializeSourceTree writes all source files to a temporary directory rooted
// with os.OpenRoot (preventing path traversal from crafted tree entries) and
// returns the temp dir path plus the content bytes for files in the changed set.
func materializeSourceTree(store *gotstore.RepoStore, srcFiles []FileEntry, changedSet map[string]struct{}) (string, map[string][]byte, error) {
	tmpDir, err := os.MkdirTemp("", "orchard-pr-lint-*")
	if err != nil {
		return "", nil, err
	}
	root, err := os.OpenRoot(tmpDir)
	if err != nil {
		os.RemoveAll(tmpDir)
		return "", nil, err
	}
	defer root.Close()

	sourceDataByPath := make(map[string][]byte, len(srcFiles))
	for _, fe := range srcFiles {
		if strings.TrimSpace(fe.BlobHash) == "" {
			continue
		}
		if !fs.ValidPath(fe.Path) || fe.Path == "." {
			os.RemoveAll(tmpDir)
			return "", nil, fmt.Errorf("invalid tree path %q", fe.Path)
		}
		blob, readErr := store.Objects.ReadBlob(object.Hash(fe.BlobHash))
		if readErr != nil {
			os.RemoveAll(tmpDir)
			return "", nil, fmt.Errorf("read blob %s for %s: %w", fe.BlobHash, fe.Path, readErr)
		}
		relPath := filepath.FromSlash(fe.Path)
		if dir := filepath.Dir(relPath); dir != "." && dir != "" {
			if err := root.MkdirAll(dir, 0o700); err != nil {
				os.RemoveAll(tmpDir)
				return "", nil, err
			}
		}
		if err := root.WriteFile(relPath, blob.Data, 0o600); err != nil {
			os.RemoveAll(tmpDir)
			return "", nil, err
		}
		if _, tracked := changedSet[fe.Path]; tracked {
			sourceDataByPath[fe.Path] = blob.Data
		}
	}
	return tmpDir, sourceDataByPath, nil
}

// buildLintIndex runs the gts index builder over the given directory and returns
// maps of parse errors and symbol counts keyed by normalized file path.
func buildLintIndex(tmpDir string) (map[string]string, map[string]int, error) {
	builder := newCodeIntelIndexBuilder()
	idx, err := builder.BuildPath(tmpDir)
	if err != nil {
		return nil, nil, err
	}

	parseErrByPath := make(map[string]string, len(idx.Errors))
	for _, pe := range idx.Errors {
		p := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(pe.Path)), "./")
		if p == "" {
			continue
		}
		parseErrByPath[p] = strings.TrimSpace(pe.Error)
	}
	symbolCountByPath := make(map[string]int, len(idx.Files))
	for _, f := range idx.Files {
		p := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(f.Path)), "./")
		if p == "" {
			continue
		}
		symbolCountByPath[p] = len(f.Symbols)
	}
	return parseErrByPath, symbolCountByPath, nil
}

// collectLintViolations checks each changed file for parse errors or missing
// symbols and returns deduplicated, sorted violation reason strings.
func collectLintViolations(changedSet map[string]struct{}, srcMap map[string]FileEntry, parseErrByPath map[string]string, symbolCountByPath map[string]int, sourceDataByPath map[string][]byte) []string {
	reasons := make([]string, 0)
	seen := make(map[string]bool)
	for rawPath := range changedSet {
		path := strings.TrimPrefix(filepath.ToSlash(rawPath), "./")
		if parseErr, ok := parseErrByPath[path]; ok {
			reason := fmt.Sprintf("lint parse error in %s: %s", path, parseErr)
			if !seen[reason] {
				seen[reason] = true
				reasons = append(reasons, reason)
			}
			continue
		}
		if _, existsInSource := srcMap[path]; !existsInSource {
			continue
		}
		if symbolCountByPath[path] == 0 && hasLikelySymbolSyntax(sourceDataByPath[path]) {
			reason := fmt.Sprintf("lint symbol extraction failed in %s", path)
			if !seen[reason] {
				seen[reason] = true
				reasons = append(reasons, reason)
			}
		}
	}
	sort.Strings(reasons)
	return reasons
}

func (s *PRService) evaluateNoNewDeadCode(ctx context.Context, repoID int64, pr *models.PullRequest, srcHash, tgtHash object.Hash) ([]string, error) {
	if s.codeIntelSvc == nil {
		return nil, fmt.Errorf("code intelligence service is not configured")
	}

	repo, err := s.repoSvc.GetByID(ctx, repoID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(repo.OwnerName) == "" {
		return nil, fmt.Errorf("repository owner is unavailable")
	}

	baseRef := pr.TargetBranch
	if tgtHash != "" {
		baseRef = string(tgtHash)
	}
	headRef := pr.SourceBranch
	if srcHash != "" {
		headRef = string(srcHash)
	}
	baseIdx, err := s.codeIntelSvc.BuildIndex(ctx, repo.OwnerName, repo.Name, baseRef)
	if err != nil {
		return nil, fmt.Errorf("build base index: %w", err)
	}
	headIdx, err := s.codeIntelSvc.BuildIndex(ctx, repo.OwnerName, repo.Name, headRef)
	if err != nil {
		return nil, fmt.Errorf("build head index: %w", err)
	}

	report := structdiff.Compare(baseIdx, headIdx)
	if len(report.AddedSymbols) == 0 {
		return nil, nil
	}

	graph, err := xref.Build(headIdx)
	if err != nil {
		return nil, fmt.Errorf("build call graph: %w", err)
	}
	defByKey := make(map[string]xref.Definition, len(graph.Definitions))
	for _, def := range graph.Definitions {
		if !def.Callable {
			continue
		}
		defByKey[symbolLookupKey(def.File, def.Kind, def.Receiver, def.Name)] = def
	}

	reasons := make([]string, 0)
	seen := make(map[string]bool)
	for _, added := range report.AddedSymbols {
		def, ok := defByKey[symbolLookupKey(added.File, added.Kind, added.Receiver, added.Name)]
		if !ok || shouldIgnoreDeadCodeCandidate(def) {
			continue
		}
		if graph.IncomingCount(def.ID) > 0 || graph.OutgoingCount(def.ID) > 0 {
			continue
		}
		reason := fmt.Sprintf("new callable appears unused: %s (%s)", def.Name, def.File)
		if !seen[reason] {
			seen[reason] = true
			reasons = append(reasons, reason)
		}
	}
	sort.Strings(reasons)
	return reasons, nil
}

func (s *PRService) evaluateSignedCommits(ctx context.Context, repoID int64, pr *models.PullRequest, sourceHead, targetHead object.Hash) ([]string, error) {
	store, err := s.repoSvc.OpenStoreByID(ctx, repoID)
	if err != nil {
		return nil, err
	}

	if sourceHead == "" {
		sourceHead, err = store.Refs.Get("heads/" + pr.SourceBranch)
		if err != nil {
			return nil, fmt.Errorf("resolve source branch %q: %w", pr.SourceBranch, err)
		}
	}
	if targetHead == "" {
		targetHead, err = store.Refs.Get("heads/" + pr.TargetBranch)
		if err != nil {
			return nil, fmt.Errorf("resolve target branch %q: %w", pr.TargetBranch, err)
		}
	}

	return s.evaluateSignedCommitRange(ctx, store, sourceHead, targetHead)
}

func (s *PRService) evaluateSignedCommitRange(ctx context.Context, store *gotstore.RepoStore, sourceHead, targetHead object.Hash) ([]string, error) {
	commitHashes, err := sourceOnlyCommits(store.Objects, sourceHead, targetHead)
	if err != nil {
		return nil, err
	}
	if len(commitHashes) == 0 {
		return nil, nil
	}

	reasons := make([]string, 0)
	for _, h := range commitHashes {
		commit, err := store.Objects.ReadCommit(h)
		if err != nil {
			return nil, fmt.Errorf("read commit %q: %w", string(h), err)
		}
		verified, _, err := verifyCommitSignature(ctx, s.db, commit)
		if err != nil {
			return nil, fmt.Errorf("verify commit %q signature: %w", string(h), err)
		}
		if verified {
			continue
		}
		reasons = append(reasons, fmt.Sprintf("commit %s is not signed or signature is unverified", shortHash(h)))
	}
	sort.Strings(reasons)
	return reasons, nil
}

func sourceOnlyCommits(store *object.Store, sourceHead, targetHead object.Hash) ([]object.Hash, error) {
	targetReachable, err := collectReachableCommits(store, targetHead)
	if err != nil {
		return nil, err
	}

	queue := []object.Hash{sourceHead}
	visited := make(map[object.Hash]bool)
	out := make([]object.Hash, 0)
	for len(queue) > 0 {
		h := queue[0]
		queue = queue[1:]
		if h == "" || visited[h] {
			continue
		}
		visited[h] = true
		if targetReachable[h] {
			continue
		}

		commit, err := store.ReadCommit(h)
		if err != nil {
			return nil, fmt.Errorf("read source commit %q: %w", string(h), err)
		}
		out = append(out, h)
		for _, p := range commit.Parents {
			if !visited[p] {
				queue = append(queue, p)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func collectReachableCommits(store *object.Store, head object.Hash) (map[object.Hash]bool, error) {
	reachable := make(map[object.Hash]bool)
	queue := []object.Hash{head}
	for len(queue) > 0 {
		h := queue[0]
		queue = queue[1:]
		if h == "" || reachable[h] {
			continue
		}
		reachable[h] = true
		commit, err := store.ReadCommit(h)
		if err != nil {
			return nil, fmt.Errorf("read target commit %q: %w", string(h), err)
		}
		for _, p := range commit.Parents {
			if !reachable[p] {
				queue = append(queue, p)
			}
		}
	}
	return reachable, nil
}

func shortHash(h object.Hash) string {
	s := string(h)
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}

func loadGraftOwnersForCommit(store *gotstore.RepoStore, branch string, headHash object.Hash) (*graftOwnersConfig, error) {
	var err error
	if headHash == "" {
		headHash, err = store.Refs.Get("heads/" + branch)
		if err != nil {
			return nil, fmt.Errorf("resolve target branch %q: %w", branch, err)
		}
	}
	commit, err := store.Objects.ReadCommit(headHash)
	if err != nil {
		return nil, fmt.Errorf("read target commit %q: %w", string(headHash), err)
	}

	blobHash, err := findBlob(store.Objects, commit.TreeHash, ".graftowners")
	if err != nil {
		if isMissingFileErr(err) {
			return &graftOwnersConfig{teams: make(map[string][]string)}, nil
		}
		return nil, fmt.Errorf("read .graftowners: %w", err)
	}
	blob, err := store.Objects.ReadBlob(blobHash)
	if err != nil {
		return nil, fmt.Errorf("read .graftowners blob: %w", err)
	}
	return parseGraftOwners(blob.Data)
}

func listPREntityChanges(store *gotstore.RepoStore, sourceBranch, targetBranch string, srcHash, tgtHash object.Hash) ([]ownerEntityChange, error) {
	var err error
	if srcHash == "" {
		srcHash, err = store.Refs.Get("heads/" + sourceBranch)
		if err != nil {
			return nil, fmt.Errorf("resolve source branch %q: %w", sourceBranch, err)
		}
	}
	if tgtHash == "" {
		tgtHash, err = store.Refs.Get("heads/" + targetBranch)
		if err != nil {
			return nil, fmt.Errorf("resolve target branch %q: %w", targetBranch, err)
		}
	}

	srcCommit, err := store.Objects.ReadCommit(srcHash)
	if err != nil {
		return nil, fmt.Errorf("read source commit %q: %w", string(srcHash), err)
	}
	tgtCommit, err := store.Objects.ReadCommit(tgtHash)
	if err != nil {
		return nil, fmt.Errorf("read target commit %q: %w", string(tgtHash), err)
	}

	srcFiles, err := flattenTree(store.Objects, srcCommit.TreeHash, "")
	if err != nil {
		return nil, fmt.Errorf("flatten source tree: %w", err)
	}
	tgtFiles, err := flattenTree(store.Objects, tgtCommit.TreeHash, "")
	if err != nil {
		return nil, fmt.Errorf("flatten target tree: %w", err)
	}

	srcMap := make(map[string]FileEntry, len(srcFiles))
	for _, f := range srcFiles {
		srcMap[f.Path] = f
	}
	tgtMap := make(map[string]FileEntry, len(tgtFiles))
	for _, f := range tgtFiles {
		tgtMap[f.Path] = f
	}

	pathSet := make(map[string]struct{}, len(srcMap)+len(tgtMap))
	for path, srcEntry := range srcMap {
		if tgtEntry, ok := tgtMap[path]; !ok || tgtEntry.BlobHash != srcEntry.BlobHash {
			pathSet[path] = struct{}{}
		}
	}
	for path := range tgtMap {
		if _, ok := srcMap[path]; !ok {
			pathSet[path] = struct{}{}
		}
	}

	paths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	changes := make([]ownerEntityChange, 0)
	seen := make(map[string]bool)
	for _, path := range paths {
		srcEntry, hasSrc := srcMap[path]
		tgtEntry, hasTgt := tgtMap[path]

		var srcData, tgtData []byte
		if hasSrc && srcEntry.BlobHash != "" {
			srcData, err = readBlobData(store.Objects, object.Hash(srcEntry.BlobHash))
			if err != nil {
				return nil, fmt.Errorf("read source blob for %s: %w", path, err)
			}
		}
		if hasTgt && tgtEntry.BlobHash != "" {
			tgtData, err = readBlobData(store.Objects, object.Hash(tgtEntry.BlobHash))
			if err != nil {
				return nil, fmt.Errorf("read target blob for %s: %w", path, err)
			}
		}

		fd, err := gotdiff.DiffFiles(path, tgtData, srcData)
		if err != nil {
			return nil, fmt.Errorf("diff entities for %s: %w", path, err)
		}
		for _, c := range fd.Changes {
			key := path + "\x00" + c.Key
			if seen[key] {
				continue
			}
			seen[key] = true

			ch := ownerEntityChange{
				Path: path,
				Key:  c.Key,
			}
			if c.After != nil {
				ch.Name = c.After.Name
				ch.DeclKind = c.After.DeclKind
				ch.Receiver = c.After.Receiver
			} else if c.Before != nil {
				ch.Name = c.Before.Name
				ch.DeclKind = c.Before.DeclKind
				ch.Receiver = c.Before.Receiver
			}
			changes = append(changes, ch)
		}
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Path == changes[j].Path {
			return changes[i].Key < changes[j].Key
		}
		return changes[i].Path < changes[j].Path
	})
	return changes, nil
}

func isMissingFileErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "file not found")
}

func formatUserMentions(users []string) string {
	if len(users) == 0 {
		return ""
	}
	mentions := make([]string, len(users))
	for i, u := range users {
		mentions[i] = "@" + u
	}
	return strings.Join(mentions, " or ")
}

func formatTeamRefs(teams []string) string {
	if len(teams) == 0 {
		return ""
	}
	refs := make([]string, len(teams))
	for i, t := range teams {
		refs[i] = "@team/" + t
	}
	return strings.Join(refs, ", ")
}

func hasLikelySymbolSyntax(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	src := strings.ToLower(string(data))
	keywords := [...]string{
		"func ", "function ", "class ", "interface ", "struct ", "enum ", "def ", "type ",
	}
	for _, kw := range keywords {
		if strings.Contains(src, kw) {
			return true
		}
	}
	return false
}

func symbolLookupKey(file, kind, receiver, name string) string {
	return file + "|" + kind + "|" + receiver + "|" + name
}

func shouldIgnoreDeadCodeCandidate(def xref.Definition) bool {
	name := strings.TrimSpace(def.Name)
	if name == "" {
		return true
	}
	if name == "init" {
		return true
	}
	if name == "main" && filepath.Base(def.File) == "main.go" {
		return true
	}
	if strings.HasSuffix(def.File, "_test.go") && strings.HasPrefix(name, "Test") {
		return true
	}
	return false
}

func parseChecksCSV(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return nil
	}
	return normalizeChecks(strings.Split(csv, ","))
}

func normalizeChecks(checks []string) []string {
	seen := make(map[string]bool, len(checks))
	out := make([]string, 0, len(checks))
	for _, c := range checks {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

func normalizeStatus(status string) string {
	switch strings.TrimSpace(strings.ToLower(status)) {
	case "queued", "in_progress", "completed":
		return strings.TrimSpace(strings.ToLower(status))
	default:
		return "queued"
	}
}

func latestReviewsByAuthor(reviews []models.PRReview, headCommit string) map[int64]models.PRReview {
	headCommit = strings.TrimSpace(headCommit)
	latestByAuthor := make(map[int64]models.PRReview, len(reviews))
	for _, r := range reviews {
		if headCommit != "" && strings.TrimSpace(r.CommitHash) != "" && strings.TrimSpace(r.CommitHash) != headCommit {
			continue
		}
		prev, exists := latestByAuthor[r.AuthorID]
		if !exists || r.CreatedAt.After(prev.CreatedAt) {
			latestByAuthor[r.AuthorID] = r
		}
	}
	return latestByAuthor
}

func evaluateApprovals(reviews []models.PRReview, prAuthorID int64, headCommit string) (approvals int, hasChangesRequested bool) {
	for authorID, review := range latestReviewsByAuthor(reviews, headCommit) {
		if authorID == prAuthorID {
			continue
		}
		if review.DismissedAt != nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(review.State)) {
		case models.ReviewStateApproved:
			approvals++
		case models.ReviewStateChangesRequested:
			hasChangesRequested = true
		}
	}
	return approvals, hasChangesRequested
}

func evaluateRequiredChecks(required []string, runs []models.PRCheckRun, headCommit string) []string {
	if len(required) == 0 {
		return nil
	}
	headCommit = strings.TrimSpace(headCommit)

	latestByName := make(map[string]models.PRCheckRun, len(runs))
	for _, run := range runs {
		if headCommit != "" && strings.TrimSpace(run.HeadCommit) != "" && strings.TrimSpace(run.HeadCommit) != headCommit {
			continue
		}
		if _, exists := latestByName[run.Name]; !exists {
			latestByName[run.Name] = run
		}
	}

	var reasons []string
	for _, name := range required {
		run, exists := latestByName[name]
		if !exists {
			reasons = append(reasons, fmt.Sprintf("required check %q has not run", name))
			continue
		}
		if run.Status != "completed" || strings.ToLower(strings.TrimSpace(run.Conclusion)) != "success" {
			if run.Status != "completed" {
				reasons = append(reasons, fmt.Sprintf("required check %q is %s", name, run.Status))
			} else {
				reasons = append(reasons, fmt.Sprintf("required check %q concluded %s", name, run.Conclusion))
			}
		}
	}
	return reasons
}
