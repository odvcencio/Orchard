package service

import (
	"container/heap"
	"context"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/apperr"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
)

// TreeEntry represents a file or directory in a tree listing.
type TreeEntry struct {
	Name           string `json:"name"`
	IsDir          bool   `json:"is_dir"`
	BlobHash       string `json:"blob_hash,omitempty"`
	EntityListHash string `json:"entity_list_hash,omitempty"`
	SubtreeHash    string `json:"subtree_hash,omitempty"`
}

// FileEntry represents a file with its full path (flattened tree).
type FileEntry struct {
	Path           string `json:"path"`
	BlobHash       string `json:"blob_hash"`
	EntityListHash string `json:"entity_list_hash,omitempty"`
	Mode           string `json:"mode,omitempty"`
}

// CommitInfo is a summary of a commit for API responses.
type CommitInfo struct {
	Hash               string   `json:"hash"`
	TreeHash           string   `json:"tree_hash"`
	Parents            []string `json:"parents"`
	Author             string   `json:"author"`
	Timestamp          int64    `json:"timestamp"`
	Message            string   `json:"message"`
	Signature          string   `json:"signature,omitempty"`
	Verified           bool     `json:"verified"`
	Signer             string   `json:"signer,omitempty"`
	SignatureAlgorithm string   `json:"signature_algorithm,omitempty"`
	QuantumResistant   bool     `json:"quantum_resistant,omitempty"`
}

type commitQueueItem struct {
	hash   object.Hash
	commit *object.CommitObj
}

type commitPriorityQueue []commitQueueItem

func (pq commitPriorityQueue) Len() int { return len(pq) }

func (pq commitPriorityQueue) Less(i, j int) bool {
	if pq[i].commit.Timestamp == pq[j].commit.Timestamp {
		return string(pq[i].hash) < string(pq[j].hash)
	}
	return pq[i].commit.Timestamp > pq[j].commit.Timestamp
}

func (pq commitPriorityQueue) Swap(i, j int) {
	pq[i], pq[j] = pq[j], pq[i]
}

func (pq *commitPriorityQueue) Push(x any) {
	*pq = append(*pq, x.(commitQueueItem))
}

func (pq *commitPriorityQueue) Pop() any {
	old := *pq
	n := len(old)
	item := old[n-1]
	*pq = old[:n-1]
	return item
}

// CodeBlockHighlight holds pre-computed highlights for a code block inside a markdown file.
type CodeBlockHighlight struct {
	Language   string           `json:"language"`
	Code       string           `json:"code"`
	Highlights []HighlightRange `json:"highlights,omitempty"`
}

// BlobContent holds file content for API responses.
type BlobContent struct {
	Hash                string               `json:"hash"`
	Data                []byte               `json:"data"`
	Size                int                  `json:"size"`
	Language            string               `json:"language,omitempty"`
	Highlights          []HighlightRange     `json:"highlights,omitempty"`
	Entities            []EntityInfo         `json:"entities,omitempty"`
	CodeBlockHighlights []CodeBlockHighlight `json:"code_block_highlights,omitempty"`
}

type BrowseService struct {
	repoSvc          *RepoService
	highlightSvc     *HighlightService
	hlCache          *HighlightCache
	mdCodeBlockCache sync.Map // map[string][]CodeBlockHighlight — keyed by "cb:{blobHash}"
}

func NewBrowseService(repoSvc *RepoService) *BrowseService {
	return NewBrowseServiceWithHighlighting(repoSvc, NewHighlightService(), nil)
}

func NewBrowseServiceWithHighlighting(
	repoSvc *RepoService,
	highlightSvc *HighlightService,
	hlCache *HighlightCache,
) *BrowseService {
	if highlightSvc == nil {
		highlightSvc = NewHighlightService()
	}
	return &BrowseService{
		repoSvc:      repoSvc,
		highlightSvc: highlightSvc,
		hlCache:      hlCache,
	}
}

// ResolveRef resolves a branch/tag name to a commit hash.
func (s *BrowseService) ResolveRef(ctx context.Context, owner, repo, ref string) (object.Hash, error) {
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return "", err
	}
	// Try branches first, then tags, then treat as raw hash
	if h, err := store.Refs.Get("heads/" + ref); err == nil {
		return h, nil
	}
	if h, err := store.Refs.Get("tags/" + ref); err == nil {
		// Dereference annotated tags to their target commit
		return dereferenceToCommit(store, h)
	}
	// Assume it's a raw commit hash
	if store.Objects.Has(object.Hash(ref)) {
		return object.Hash(ref), nil
	}
	return "", apperr.Newf(apperr.NotFound, nil, "ref not found: %s", ref)
}

// dereferenceToCommit follows tag objects until it reaches a commit.
func dereferenceToCommit(store *gotstore.RepoStore, h object.Hash) (object.Hash, error) {
	for i := 0; i < 10; i++ { // limit depth to prevent cycles
		objType, _, err := store.Objects.Read(h)
		if err != nil {
			return h, nil // can't read, return as-is
		}
		if objType == object.TypeCommit {
			return h, nil
		}
		if objType == object.TypeTag {
			tag, err := store.Objects.ReadTag(h)
			if err != nil {
				return h, nil
			}
			h = tag.TargetHash
			continue
		}
		return h, nil // not a tag or commit, return as-is
	}
	return h, nil
}

// TagInfo is a summary of a tag for API responses.
type TagInfo struct {
	Name    string `json:"name"`
	Hash    string `json:"hash"`
	Tagger  string `json:"tagger,omitempty"`
	Message string `json:"message,omitempty"`
	Date    int64  `json:"date,omitempty"`
}

// ListTags returns all tag names with their target hashes and, for annotated
// tags, tagger identity and message.
func (s *BrowseService) ListTags(ctx context.Context, owner, repo string) ([]TagInfo, error) {
	_, err := s.repoSvc.Get(ctx, owner, repo)
	if err != nil {
		return nil, err
	}

	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	refs, err := store.Refs.ListAll()
	if err != nil {
		return nil, err
	}

	tags := make([]TagInfo, 0)
	for refName, hash := range refs {
		name, ok := strings.CutPrefix(refName, "tags/")
		if !ok || name == "" {
			continue
		}
		info := TagInfo{
			Name: name,
			Hash: string(hash),
		}
		// Try to read as annotated tag to extract tagger/message.
		if tagObj, tagErr := store.Objects.ReadTag(hash); tagErr == nil {
			info.Hash = string(tagObj.TargetHash)
			tagger, message, date := parseTagData(tagObj.Data)
			info.Tagger = tagger
			info.Message = message
			info.Date = date
		}
		tags = append(tags, info)
	}
	sort.Slice(tags, func(i, j int) bool { return tags[i].Name < tags[j].Name })
	return tags, nil
}

// parseTagData extracts tagger identity, message, and timestamp from raw annotated
// tag object bytes. Returns zero values on any parse failure.
func parseTagData(data []byte) (tagger string, message string, date int64) {
	text := string(data)
	headerEnd := strings.Index(text, "\n\n")
	var headerBlock, body string
	if headerEnd >= 0 {
		headerBlock = text[:headerEnd]
		body = strings.TrimLeft(text[headerEnd+2:], "")
	} else {
		headerBlock = text
	}
	message = strings.TrimSpace(body)

	for _, line := range strings.Split(headerBlock, "\n") {
		if !strings.HasPrefix(line, "tagger ") {
			continue
		}
		raw := strings.TrimPrefix(line, "tagger ")
		// Format: "Name <email> unixtime tz"
		// Strip trailing timezone
		rest := strings.TrimSpace(raw)
		if idx := strings.LastIndex(rest, " "); idx >= 0 {
			tzCandidate := rest[idx+1:]
			if len(tzCandidate) >= 4 && (tzCandidate[0] == '+' || tzCandidate[0] == '-') {
				rest = strings.TrimSpace(rest[:idx])
			}
		}
		// Strip trailing unix timestamp
		if idx := strings.LastIndex(rest, " "); idx >= 0 {
			tsCandidate := rest[idx+1:]
			if ts, parseErr := strconv.ParseInt(tsCandidate, 10, 64); parseErr == nil {
				date = ts
				rest = strings.TrimSpace(rest[:idx])
			}
		}
		tagger = rest
		break
	}
	return tagger, message, date
}

// ListBranches returns all branch names (without the heads/ prefix).
func (s *BrowseService) ListBranches(ctx context.Context, owner, repo string) ([]string, error) {
	repoModel, err := s.repoSvc.Get(ctx, owner, repo)
	if err != nil {
		return nil, err
	}

	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	refs, err := store.Refs.List("heads")
	if err != nil {
		return nil, err
	}

	defaultBranch := strings.TrimSpace(repoModel.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	branchSet := make(map[string]struct{}, len(refs)+1)
	branchSet[defaultBranch] = struct{}{}
	for refName := range refs {
		branch := strings.TrimPrefix(refName, "heads/")
		if branch == "" {
			continue
		}
		branchSet[branch] = struct{}{}
	}

	branches := make([]string, 0, len(branchSet))
	for branch := range branchSet {
		branches = append(branches, branch)
	}
	sort.Strings(branches)
	return branches, nil
}

// ListTree returns the entries of a directory at the given path within a commit.
func (s *BrowseService) ListTree(ctx context.Context, owner, repo, ref, dirPath string) ([]TreeEntry, error) {
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	commitHash, err := s.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		if isRefNotFoundError(err) {
			if unborn, checkErr := isUnbornRepository(store); checkErr == nil && unborn {
				return []TreeEntry{}, nil
			}
		}
		return nil, err
	}
	commit, err := store.Objects.ReadCommit(commitHash)
	if err != nil {
		return nil, fmt.Errorf("read commit: %w", err)
	}

	treeHash := commit.TreeHash
	// Walk down to the target directory
	if dirPath != "" && dirPath != "." {
		var walkErr error
		treeHash, walkErr = walkToDir(store.Objects, treeHash, dirPath)
		if walkErr != nil {
			return nil, walkErr
		}
	}

	tree, err := store.Objects.ReadTree(treeHash)
	if err != nil {
		return nil, fmt.Errorf("read tree: %w", err)
	}

	entries := make([]TreeEntry, len(tree.Entries))
	for i, e := range tree.Entries {
		entries[i] = TreeEntry{
			Name:           e.Name,
			IsDir:          e.IsDir,
			BlobHash:       string(e.BlobHash),
			EntityListHash: string(e.EntityListHash),
			SubtreeHash:    string(e.SubtreeHash),
		}
	}
	return entries, nil
}

// GetBlob returns the content of a file at the given path within a commit.
func (s *BrowseService) GetBlob(ctx context.Context, owner, repo, ref, filePath string) (*BlobContent, error) {
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	commitHash, err := s.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		return nil, err
	}
	commit, err := store.Objects.ReadCommit(commitHash)
	if err != nil {
		return nil, fmt.Errorf("read commit: %w", err)
	}

	blobHash, err := findBlob(store.Objects, commit.TreeHash, filePath)
	if err != nil {
		return nil, err
	}

	blob, err := store.Objects.ReadBlob(blobHash)
	if err != nil {
		return nil, fmt.Errorf("read blob: %w", err)
	}
	content := &BlobContent{
		Hash: string(blobHash),
		Data: blob.Data,
		Size: len(blob.Data),
	}
	if s.highlightSvc == nil {
		return content, nil
	}

	// Skip expensive tree-sitter highlighting for markdown files —
	// the frontend renders markdown with its own parser, and code blocks
	// are handled separately via CodeBlockHighlights.
	if isMarkdownFile(filePath) {
		content.Language = "markdown"
	} else {
		cacheKey := string(blobHash)
		expectedLang, expectedHash := s.highlightSvc.expectedHighlightCacheMatch(owner, repo, filePath)
		if cached, ok := s.hlCache.Get(cacheKey); ok &&
			cached.CacheVersion == currentHighlightCacheVersion &&
			cached.Language == expectedLang &&
			cached.GrammarHash == expectedHash {
			content.Language = cached.Language
			content.Highlights = cached.Highlights
			content.Entities = cached.Entities
		} else {
			result := s.highlightSvc.HighlightInRepo(ctx, owner, repo, ref, filePath, blob.Data)
			content.Language = result.Language
			content.Highlights = result.Highlights
			content.Entities = result.Entities
			if result.Language != "" {
				s.hlCache.Put(cacheKey, result)
			}
		}
	}

	// Pre-highlight code blocks inside markdown files.
	// Use cached results if available; otherwise trigger background computation
	// so the first request isn't blocked by expensive tree-sitter parsing.
	if isMarkdownFile(filePath) {
		// Include grammar registry version in the cache key so that
		// cached results are invalidated when new grammars register.
		grammarVer := uint64(0)
		if s.highlightSvc != nil && s.highlightSvc.grammarRegistry != nil {
			grammarVer = s.highlightSvc.grammarRegistry.Version()
		}
		cbKey := fmt.Sprintf("cb:%s:g%d", string(blobHash), grammarVer)
		if cached, ok := s.mdCodeBlockCache.Load(cbKey); ok {
			content.CodeBlockHighlights = cached.([]CodeBlockHighlight)
		} else {
			// Compute synchronously while the request is active so disconnected
			// clients do not keep burning CPU on markdown highlighting.
			highlights := s.highlightMarkdownCodeBlocks(ctx, owner, repo, ref, blob.Data)
			content.CodeBlockHighlights = highlights
			s.mdCodeBlockCache.Store(cbKey, highlights)
		}
	}

	return content, nil
}

// GetCommit returns info about a single commit.
func (s *BrowseService) GetCommit(ctx context.Context, owner, repo, hash string) (*CommitInfo, error) {
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	commit, err := store.Objects.ReadCommit(object.Hash(hash))
	if err != nil {
		return nil, fmt.Errorf("read commit: %w", err)
	}
	info := commitToInfo(hash, commit)
	sigRes, _ := verifyCommitSignatureDetail(ctx, s.repoSvc.db, commit)
	info.Verified = sigRes.Verified
	info.Signer = sigRes.Signer
	info.SignatureAlgorithm = sigRes.Algorithm
	info.QuantumResistant = sigRes.QuantumResistant
	return info, nil
}

// ListCommits returns the commit log starting from a ref, walking parents.
func (s *BrowseService) ListCommits(ctx context.Context, owner, repo, ref string, limit, offset int) ([]CommitInfo, error) {
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	head, err := s.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		if isRefNotFoundError(err) {
			if unborn, checkErr := isUnbornRepository(store); checkErr == nil && unborn {
				return []CommitInfo{}, nil
			}
		}
		return nil, err
	}
	if limit <= 0 {
		limit = 30
	}
	if offset < 0 {
		offset = 0
	}

	commits := make([]CommitInfo, 0, limit)
	enqueued := map[object.Hash]bool{}
	skipped := 0
	queue := commitPriorityQueue{}
	heap.Init(&queue)

	pushCommit := func(h object.Hash) {
		if h == "" || enqueued[h] {
			return
		}
		commit, err := store.Objects.ReadCommit(h)
		if err != nil {
			return
		}
		enqueued[h] = true
		heap.Push(&queue, commitQueueItem{hash: h, commit: commit})
	}
	pushCommit(head)

	for queue.Len() > 0 && len(commits) < limit {
		item := heap.Pop(&queue).(commitQueueItem)
		commit := item.commit
		if skipped < offset {
			skipped++
		} else {
			info := commitToInfo(string(item.hash), commit)
			sigRes, _ := verifyCommitSignatureDetail(ctx, s.repoSvc.db, commit)
			info.Verified = sigRes.Verified
			info.Signer = sigRes.Signer
			info.SignatureAlgorithm = sigRes.Algorithm
			info.QuantumResistant = sigRes.QuantumResistant
			commits = append(commits, *info)
		}
		for _, p := range commit.Parents {
			pushCommit(p)
		}
	}
	return commits, nil
}

// FlattenTree returns all files recursively under a commit's tree.
func (s *BrowseService) FlattenTree(ctx context.Context, owner, repo, ref string) ([]FileEntry, error) {
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	commitHash, err := s.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		return nil, err
	}
	commit, err := store.Objects.ReadCommit(commitHash)
	if err != nil {
		return nil, fmt.Errorf("read commit: %w", err)
	}
	return flattenTree(store.Objects, commit.TreeHash, "")
}

// --- helpers ---

func walkToDir(store *object.Store, treeHash object.Hash, dirPath string) (object.Hash, error) {
	parts := strings.Split(strings.Trim(dirPath, "/"), "/")
	current := treeHash
	for _, part := range parts {
		tree, err := store.ReadTree(current)
		if err != nil {
			return "", fmt.Errorf("read tree: %w", err)
		}
		found := false
		for _, e := range tree.Entries {
			if e.Name == part && e.IsDir {
				current = e.SubtreeHash
				found = true
				break
			}
		}
		if !found {
			return "", fmt.Errorf("directory not found: %s", dirPath)
		}
	}
	return current, nil
}

func findBlob(store *object.Store, treeHash object.Hash, filePath string) (object.Hash, error) {
	dir := path.Dir(filePath)
	name := path.Base(filePath)

	targetTree := treeHash
	if dir != "." && dir != "" {
		var err error
		targetTree, err = walkToDir(store, treeHash, dir)
		if err != nil {
			return "", err
		}
	}

	tree, err := store.ReadTree(targetTree)
	if err != nil {
		return "", fmt.Errorf("read tree: %w", err)
	}
	for _, e := range tree.Entries {
		if e.Name == name && !e.IsDir {
			return e.BlobHash, nil
		}
	}
	return "", fmt.Errorf("file not found: %s", filePath)
}

func flattenTree(store *object.Store, treeHash object.Hash, prefix string) ([]FileEntry, error) {
	tree, err := store.ReadTree(treeHash)
	if err != nil {
		return nil, fmt.Errorf("read tree: %w", err)
	}
	var result []FileEntry
	for _, e := range tree.Entries {
		fullPath := e.Name
		if prefix != "" {
			fullPath = prefix + "/" + e.Name
		}
		if e.IsDir {
			sub, err := flattenTree(store, e.SubtreeHash, fullPath)
			if err != nil {
				return nil, err
			}
			result = append(result, sub...)
		} else {
			result = append(result, FileEntry{
				Path:           fullPath,
				BlobHash:       string(e.BlobHash),
				EntityListHash: string(e.EntityListHash),
				Mode:           e.Mode,
			})
		}
	}
	return result, nil
}

func commitToInfo(hash string, c *object.CommitObj) *CommitInfo {
	parents := make([]string, len(c.Parents))
	for i, p := range c.Parents {
		parents[i] = string(p)
	}
	return &CommitInfo{
		Hash:      hash,
		TreeHash:  string(c.TreeHash),
		Parents:   parents,
		Author:    maskAuthorEmail(c.Author),
		Timestamp: c.Timestamp,
		Message:   c.Message,
		Signature: c.Signature,
	}
}

// maskAuthorEmail replaces the email in a git-style author string
// ("Name <email>") with a noreply address derived from the name.
// This prevents real email addresses from leaking in API responses.
func maskAuthorEmail(author string) string {
	openBracket := strings.Index(author, "<")
	closeBracket := strings.Index(author, ">")
	if openBracket < 0 || closeBracket < 0 || closeBracket <= openBracket {
		return author
	}
	name := strings.TrimSpace(author[:openBracket])
	// Use a sanitized version of the name as the noreply local part.
	local := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(name), " ", "-"))
	if local == "" {
		local = "user"
	}
	return name + " <" + local + "@noreply.orchard.m31labs.dev>"
}

func isRefNotFoundError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "ref not found")
}

func isUnbornRepository(store *gotstore.RepoStore) (bool, error) {
	heads, err := store.Refs.List("heads")
	if err != nil {
		return false, err
	}
	tags, err := store.Refs.List("tags")
	if err != nil {
		return false, err
	}
	return len(heads) == 0 && len(tags) == 0, nil
}

type MergeBaseOptions struct {
	GenerationLookup func(hash object.Hash) (uint64, bool, error)
}

// FindMergeBase finds the first common ancestor of two commits using BFS.
func FindMergeBase(store *object.Store, a, b object.Hash) (object.Hash, error) {
	return FindMergeBaseWithOptions(store, a, b, MergeBaseOptions{})
}

// FindMergeBaseWithOptions finds the first common ancestor and can use
// persisted generation metadata when available.
func FindMergeBaseWithOptions(store *object.Store, a, b object.Hash, opts MergeBaseOptions) (object.Hash, error) {
	if a == "" || b == "" {
		return "", fmt.Errorf("no common ancestor")
	}
	if a == b {
		return a, nil
	}
	if cached, ok := getCachedMergeBase(a, b); ok {
		return cached, nil
	}

	state := &mergeBaseSearchState{
		store:            store,
		commits:          make(map[object.Hash]*object.CommitObj),
		generations:      make(map[object.Hash]uint64),
		visiting:         make(map[object.Hash]bool),
		generationLookup: opts.GenerationLookup,
	}

	genA, err := state.generation(a)
	if err != nil {
		return "", err
	}
	genB, err := state.generation(b)
	if err != nil {
		return "", err
	}

	// Fast-path: one side already contains the other.
	if genA <= genB {
		isAncestor, err := state.isAncestor(a, b, genA, genB)
		if err != nil {
			return "", err
		}
		if isAncestor {
			setCachedMergeBase(a, b, a)
			return a, nil
		}
		isAncestor, err = state.isAncestor(b, a, genB, genA)
		if err != nil {
			return "", err
		}
		if isAncestor {
			setCachedMergeBase(a, b, b)
			return b, nil
		}
	} else {
		isAncestor, err := state.isAncestor(b, a, genB, genA)
		if err != nil {
			return "", err
		}
		if isAncestor {
			setCachedMergeBase(a, b, b)
			return b, nil
		}
		isAncestor, err = state.isAncestor(a, b, genA, genB)
		if err != nil {
			return "", err
		}
		if isAncestor {
			setCachedMergeBase(a, b, a)
			return a, nil
		}
	}

	// Build ancestor set from the older head first, then walk the newer head
	// and keep the highest-generation common ancestor.
	if genA <= genB {
		ancestors, err := state.collectAncestors(a)
		if err != nil {
			return "", err
		}
		base, found, err := state.findBestCommon(b, ancestors)
		if err != nil {
			return "", err
		}
		if found {
			setCachedMergeBase(a, b, base)
			return base, nil
		}
	} else {
		ancestors, err := state.collectAncestors(b)
		if err != nil {
			return "", err
		}
		base, found, err := state.findBestCommon(a, ancestors)
		if err != nil {
			return "", err
		}
		if found {
			setCachedMergeBase(a, b, base)
			return base, nil
		}
	}

	return "", fmt.Errorf("no common ancestor")
}

const (
	maxMergeBaseTraversalSteps = 1_000_000
	maxMergeBaseTraversalDepth = 1_000_000
	mergeBaseCacheMaxEntries   = 4096
)

type mergeBaseQueueItem struct {
	hash  object.Hash
	depth int
}

type mergeBaseSearchState struct {
	store            *object.Store
	commits          map[object.Hash]*object.CommitObj
	generations      map[object.Hash]uint64
	visiting         map[object.Hash]bool
	generationLookup func(hash object.Hash) (uint64, bool, error)
}

func (s *mergeBaseSearchState) readCommit(h object.Hash) (*object.CommitObj, error) {
	if c, ok := s.commits[h]; ok {
		return c, nil
	}
	c, err := s.store.ReadCommit(h)
	if err != nil {
		return nil, fmt.Errorf("read commit %s: %w", h, err)
	}
	s.commits[h] = c
	return c, nil
}

func (s *mergeBaseSearchState) generation(h object.Hash) (uint64, error) {
	if g, ok := s.generations[h]; ok {
		return g, nil
	}
	if s.generationLookup != nil {
		if g, ok, err := s.generationLookup(h); err != nil {
			return 0, err
		} else if ok && g > 0 {
			s.generations[h] = g
			return g, nil
		}
	}
	if s.visiting[h] {
		return 0, fmt.Errorf("commit graph cycle detected at %s", h)
	}
	s.visiting[h] = true
	defer delete(s.visiting, h)

	commit, err := s.readCommit(h)
	if err != nil {
		return 0, err
	}
	maxParent := uint64(0)
	for _, p := range commit.Parents {
		if p == "" {
			continue
		}
		parentGen, err := s.generation(p)
		if err != nil {
			return 0, err
		}
		if parentGen > maxParent {
			maxParent = parentGen
		}
	}
	gen := maxParent + 1
	s.generations[h] = gen
	return gen, nil
}

func (s *mergeBaseSearchState) isAncestor(ancestor, descendant object.Hash, ancestorGen, descendantGen uint64) (bool, error) {
	if ancestor == descendant {
		return true, nil
	}
	if ancestorGen > descendantGen {
		return false, nil
	}
	visited := map[object.Hash]struct{}{descendant: {}}
	queue := []mergeBaseQueueItem{{hash: descendant, depth: 0}}
	steps := 0

	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		steps++
		if steps > maxMergeBaseTraversalSteps {
			return false, fmt.Errorf("find merge base: traversal exceeded maximum steps (%d)", maxMergeBaseTraversalSteps)
		}
		if item.depth > maxMergeBaseTraversalDepth {
			return false, fmt.Errorf("find merge base: traversal exceeded maximum depth (%d)", maxMergeBaseTraversalDepth)
		}

		cur := item.hash
		if cur == ancestor {
			return true, nil
		}

		curGen, err := s.generation(cur)
		if err != nil {
			return false, err
		}
		if curGen <= ancestorGen {
			continue
		}

		commit, err := s.readCommit(cur)
		if err != nil {
			return false, err
		}
		for _, p := range commit.Parents {
			if p == "" {
				continue
			}
			if _, seen := visited[p]; seen {
				continue
			}
			parentGen, err := s.generation(p)
			if err != nil {
				return false, err
			}
			if parentGen < ancestorGen {
				continue
			}
			visited[p] = struct{}{}
			queue = append(queue, mergeBaseQueueItem{hash: p, depth: item.depth + 1})
		}
	}

	return false, nil
}

func (s *mergeBaseSearchState) collectAncestors(start object.Hash) (map[object.Hash]struct{}, error) {
	visited := map[object.Hash]struct{}{start: {}}
	queue := []mergeBaseQueueItem{{hash: start, depth: 0}}
	steps := 0

	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		steps++
		if steps > maxMergeBaseTraversalSteps {
			return nil, fmt.Errorf("find merge base: traversal exceeded maximum steps (%d)", maxMergeBaseTraversalSteps)
		}
		if item.depth > maxMergeBaseTraversalDepth {
			return nil, fmt.Errorf("find merge base: traversal exceeded maximum depth (%d)", maxMergeBaseTraversalDepth)
		}

		commit, err := s.readCommit(item.hash)
		if err != nil {
			return nil, err
		}
		for _, p := range commit.Parents {
			if p == "" {
				continue
			}
			if _, seen := visited[p]; seen {
				continue
			}
			visited[p] = struct{}{}
			queue = append(queue, mergeBaseQueueItem{hash: p, depth: item.depth + 1})
		}
	}

	return visited, nil
}

func (s *mergeBaseSearchState) findBestCommon(start object.Hash, ancestors map[object.Hash]struct{}) (object.Hash, bool, error) {
	visited := map[object.Hash]struct{}{start: {}}
	queue := []mergeBaseQueueItem{{hash: start, depth: 0}}
	steps := 0

	var best object.Hash
	bestGen := uint64(0)

	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		steps++
		if steps > maxMergeBaseTraversalSteps {
			return "", false, fmt.Errorf("find merge base: traversal exceeded maximum steps (%d)", maxMergeBaseTraversalSteps)
		}
		if item.depth > maxMergeBaseTraversalDepth {
			return "", false, fmt.Errorf("find merge base: traversal exceeded maximum depth (%d)", maxMergeBaseTraversalDepth)
		}

		cur := item.hash
		curGen, err := s.generation(cur)
		if err != nil {
			return "", false, err
		}
		if _, ok := ancestors[cur]; ok && (best == "" || curGen > bestGen) {
			best = cur
			bestGen = curGen
		}
		if best != "" && curGen <= bestGen {
			continue
		}

		commit, err := s.readCommit(cur)
		if err != nil {
			return "", false, err
		}
		for _, p := range commit.Parents {
			if p == "" {
				continue
			}
			if _, seen := visited[p]; seen {
				continue
			}
			visited[p] = struct{}{}
			queue = append(queue, mergeBaseQueueItem{hash: p, depth: item.depth + 1})
		}
	}

	if best == "" {
		return "", false, nil
	}
	return best, true, nil
}

var (
	mergeBaseCacheMu    sync.RWMutex
	mergeBaseCache      = make(map[string]object.Hash)
	mergeBaseCacheOrder []string
)

func mergeBaseCacheKey(a, b object.Hash) string {
	if a < b {
		return string(a) + "|" + string(b)
	}
	return string(b) + "|" + string(a)
}

func getCachedMergeBase(a, b object.Hash) (object.Hash, bool) {
	key := mergeBaseCacheKey(a, b)
	mergeBaseCacheMu.RLock()
	base, ok := mergeBaseCache[key]
	mergeBaseCacheMu.RUnlock()
	return base, ok
}

func setCachedMergeBase(a, b, base object.Hash) {
	key := mergeBaseCacheKey(a, b)
	mergeBaseCacheMu.Lock()
	if _, exists := mergeBaseCache[key]; exists {
		mergeBaseCache[key] = base
		mergeBaseCacheMu.Unlock()
		return
	}
	for len(mergeBaseCache) >= mergeBaseCacheMaxEntries && len(mergeBaseCacheOrder) > 0 {
		evictKey := mergeBaseCacheOrder[0]
		mergeBaseCacheOrder = mergeBaseCacheOrder[1:]
		delete(mergeBaseCache, evictKey)
	}
	if len(mergeBaseCache) >= mergeBaseCacheMaxEntries {
		for evictKey := range mergeBaseCache {
			delete(mergeBaseCache, evictKey)
			break
		}
	}
	mergeBaseCache[key] = base
	mergeBaseCacheOrder = append(mergeBaseCacheOrder, key)
	mergeBaseCacheMu.Unlock()
}

// isMarkdownFile returns true if the file path has a markdown extension.
func isMarkdownFile(filePath string) bool {
	switch strings.ToLower(path.Ext(filePath)) {
	case ".md", ".markdown", ".mdown", ".mkd":
		return true
	}
	return false
}

// highlightMarkdownCodeBlocks parses fenced code blocks from markdown content
// and pre-highlights each one, eliminating per-block API round-trips on the frontend.
func (s *BrowseService) highlightMarkdownCodeBlocks(ctx context.Context, owner, repo, ref string, data []byte) []CodeBlockHighlight {
	if s.highlightSvc == nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	var results []CodeBlockHighlight

	for i := 0; i < len(lines); i++ {
		if err := ctx.Err(); err != nil {
			return results
		}
		line := lines[i]
		// Detect fenced code block opening: ```lang or ~~~lang
		trimmed := strings.TrimLeft(line, " ")
		var marker byte
		var markerLen int
		if strings.HasPrefix(trimmed, "```") {
			marker = '`'
			markerLen = 3
			for markerLen < len(trimmed) && trimmed[markerLen] == '`' {
				markerLen++
			}
		} else if strings.HasPrefix(trimmed, "~~~") {
			marker = '~'
			markerLen = 3
			for markerLen < len(trimmed) && trimmed[markerLen] == '~' {
				markerLen++
			}
		} else {
			continue
		}

		lang := strings.TrimSpace(trimmed[markerLen:])
		// Ignore info strings with backticks (per CommonMark)
		if marker == '`' && strings.ContainsRune(lang, '`') {
			continue
		}
		// Take only the first word as language
		if idx := strings.IndexAny(lang, " \t"); idx >= 0 {
			lang = lang[:idx]
		}

		// Collect code lines until closing fence
		i++
		var codeLines []string
		closed := false
		for i < len(lines) {
			if err := ctx.Err(); err != nil {
				return results
			}
			closeTrimmed := strings.TrimLeft(lines[i], " ")
			if len(closeTrimmed) >= markerLen {
				allMarker := true
				for j := 0; j < len(closeTrimmed); j++ {
					if closeTrimmed[j] != marker {
						allMarker = false
						break
					}
				}
				if allMarker && len(closeTrimmed) >= markerLen {
					closed = true
					break
				}
				// Check proper closing fence: marker chars followed by optional whitespace
				markerCount := 0
				for j := 0; j < len(closeTrimmed); j++ {
					if closeTrimmed[j] == marker {
						markerCount++
					} else {
						break
					}
				}
				if markerCount >= markerLen && strings.TrimSpace(closeTrimmed[markerCount:]) == "" {
					closed = true
					break
				}
			}
			codeLines = append(codeLines, lines[i])
			i++
		}
		if !closed {
			continue
		}

		code := strings.Join(codeLines, "\n")
		if code == "" || lang == "" {
			continue
		}

		// Map language to virtual filename for tree-sitter detection
		filename := langToFilename(lang)
		if filename == "" {
			continue
		}

		result := s.highlightSvc.HighlightInRepo(ctx, owner, repo, ref, filename, []byte(code))
		results = append(results, CodeBlockHighlight{
			Language:   lang,
			Code:       code,
			Highlights: result.Highlights,
		})
	}
	return results
}

// langToFilename maps a markdown code fence language to a virtual filename
// for tree-sitter language detection.
func langToFilename(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	m := map[string]string{
		"go": "s.go", "golang": "s.go",
		"js": "s.js", "javascript": "s.js",
		"ts": "s.ts", "typescript": "s.ts",
		"tsx": "s.tsx", "jsx": "s.jsx",
		"py": "s.py", "python": "s.py",
		"rb": "s.rb", "ruby": "s.rb",
		"rs": "s.rs", "rust": "s.rs",
		"sh": "s.sh", "bash": "s.sh", "zsh": "s.sh", "shell": "s.sh",
		"java": "s.java", "c": "s.c",
		"cc": "s.cpp", "cpp": "s.cpp", "cxx": "s.cpp", "c++": "s.cpp",
		"cs": "s.cs", "csharp": "s.cs",
		"php": "s.php", "swift": "s.swift",
		"kt": "s.kt", "kotlin": "s.kt",
		"scala": "s.scala", "lua": "s.lua",
		"sql": "s.sql", "html": "s.html",
		"css": "s.css", "scss": "s.scss",
		"xml": "s.xml", "json": "s.json",
		"yaml": "s.yaml", "yml": "s.yaml",
		"toml":       "s.toml",
		"dockerfile": "Dockerfile", "makefile": "Makefile", "make": "Makefile",
	}
	if f, ok := m[lang]; ok {
		return f
	}
	clean := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' || r == '_' || r == '-' {
			return r
		}
		return -1
	}, lang)
	if clean == "" {
		return ""
	}
	return "s." + clean
}

// unused import guard
var _ = (*gotstore.RepoStore)(nil)
