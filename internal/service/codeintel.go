package service

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/graft/pkg/entity"
	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
	"m31labs.dev/canopy/pkg/index"
	"m31labs.dev/canopy/pkg/model"
)

const (
	repoIndexObjectType           object.ObjectType = "repoindex"
	repoIndexSchemaVersion                          = "0.1.0"
	defaultCodeIntelCacheMaxItems                   = 128
	defaultCodeIntelCacheTTL                        = 15 * time.Minute
	defaultSymbolSearchLimit                        = 500
)

var ErrInvalidSymbolSelector = errors.New("invalid symbol selector")

type codeIntelCacheEntry struct {
	key        string
	index      *model.Index
	lastAccess time.Time
	heapIndex  int
}

type codeIntelIndexAccessHeap []*codeIntelCacheEntry

func (h codeIntelIndexAccessHeap) Len() int { return len(h) }

func (h codeIntelIndexAccessHeap) Less(i, j int) bool {
	if h[i].lastAccess.Equal(h[j].lastAccess) {
		return h[i].key < h[j].key
	}
	return h[i].lastAccess.Before(h[j].lastAccess)
}

func (h codeIntelIndexAccessHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIndex = i
	h[j].heapIndex = j
}

func (h *codeIntelIndexAccessHeap) Push(x any) {
	entry := x.(*codeIntelCacheEntry)
	entry.heapIndex = len(*h)
	*h = append(*h, entry)
}

func (h *codeIntelIndexAccessHeap) Pop() any {
	old := *h
	n := len(old)
	entry := old[n-1]
	old[n-1] = nil
	entry.heapIndex = -1
	*h = old[:n-1]
	return entry
}

type codeIntelBloomCacheEntry struct {
	key        string
	filter     *symbolSearchBloomFilter
	lastAccess time.Time
	heapIndex  int
}

type codeIntelBloomAccessHeap []*codeIntelBloomCacheEntry

func (h codeIntelBloomAccessHeap) Len() int { return len(h) }

func (h codeIntelBloomAccessHeap) Less(i, j int) bool {
	if h[i].lastAccess.Equal(h[j].lastAccess) {
		return h[i].key < h[j].key
	}
	return h[i].lastAccess.Before(h[j].lastAccess)
}

func (h codeIntelBloomAccessHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIndex = i
	h[j].heapIndex = j
}

func (h *codeIntelBloomAccessHeap) Push(x any) {
	entry := x.(*codeIntelBloomCacheEntry)
	entry.heapIndex = len(*h)
	*h = append(*h, entry)
}

func (h *codeIntelBloomAccessHeap) Pop() any {
	old := *h
	n := len(old)
	entry := old[n-1]
	old[n-1] = nil
	entry.heapIndex = -1
	*h = old[:n-1]
	return entry
}

// CodeIntelService provides code intelligence powered by canopy.
type CodeIntelService struct {
	db        database.CodeIntelStore
	repoSvc   *RepoService
	browseSvc *BrowseService

	mu           sync.RWMutex
	indexes      map[string]*codeIntelCacheEntry // cache: "owner/repo@commitHash" -> index
	indexAccess  codeIntelIndexAccessHeap
	symbolBlooms map[string]*codeIntelBloomCacheEntry // cache: "repoID@commitHash" -> bloom filter
	bloomAccess  codeIntelBloomAccessHeap

	cacheMaxItems int
	cacheTTL      time.Duration
}

func NewCodeIntelService(db database.CodeIntelStore, repoSvc *RepoService, browseSvc *BrowseService) *CodeIntelService {
	return &CodeIntelService{
		db:            db,
		repoSvc:       repoSvc,
		browseSvc:     browseSvc,
		indexes:       make(map[string]*codeIntelCacheEntry),
		symbolBlooms:  make(map[string]*codeIntelBloomCacheEntry),
		cacheMaxItems: defaultCodeIntelCacheMaxItems,
		cacheTTL:      defaultCodeIntelCacheTTL,
	}
}

// BuildIndex returns a semantic index for a repository at a ref.
// It checks in-memory cache and persisted index first, then builds directly
// from the object store if needed.
func (s *CodeIntelService) BuildIndex(ctx context.Context, owner, repo, ref string) (*model.Index, error) {
	commitHash, err := s.browseSvc.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		return nil, fmt.Errorf("resolve ref: %w", err)
	}
	key := fmt.Sprintf("%s/%s@%s", owner, repo, commitHash)
	if idx, ok := s.getCachedIndex(key); ok {
		return idx, nil
	}
	repoModel, err := s.repoSvc.Get(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	if idx, ok, err := s.loadPersistedIndex(ctx, store, repoModel.ID, string(commitHash)); err == nil && ok {
		s.setCachedIndex(key, idx)
		return idx, nil
	}

	idx, err := s.buildIndexFromStore(store, commitHash, fmt.Sprintf("%s/%s", owner, repo))
	if err != nil {
		return nil, err
	}
	_ = s.persistIndex(ctx, store, repoModel.ID, string(commitHash), idx)
	s.setCachedIndex(key, idx)
	return idx, nil
}

func (s *CodeIntelService) buildIndexForCommit(ctx context.Context, repoID int64, store *gotstore.RepoStore, indexRoot string, commitHash object.Hash) (*model.Index, error) {
	commit, err := store.Objects.ReadCommit(commitHash)
	if err == nil && len(commit.Parents) == 1 {
		parentHash := commit.Parents[0]
		if parentHash != "" {
			parentIndex, ok := s.loadParentIndexForIncremental(ctx, store, repoID, indexRoot, parentHash)
			if ok {
				parentCommit, parentErr := store.Objects.ReadCommit(parentHash)
				if parentErr == nil {
					if idx, incErr := s.buildIndexIncrementalFromParent(store, commitHash, commit.TreeHash, parentCommit.TreeHash, parentIndex, indexRoot); incErr == nil {
						return idx, nil
					}
				}
			}
		}
	}

	return s.buildIndexFromStore(store, commitHash, indexRoot)
}

func (s *CodeIntelService) loadParentIndexForIncremental(
	ctx context.Context,
	store *gotstore.RepoStore,
	repoID int64,
	cacheKey string,
	parentHash object.Hash,
) (*model.Index, bool) {
	if strings.TrimSpace(string(parentHash)) == "" {
		return nil, false
	}
	if strings.TrimSpace(cacheKey) != "" {
		key := fmt.Sprintf("%s@%s", cacheKey, parentHash)
		if idx, ok := s.getCachedIndex(key); ok {
			return idx, true
		}
	}

	idx, ok, err := s.loadPersistedIndex(ctx, store, repoID, string(parentHash))
	if err != nil || !ok {
		return nil, false
	}
	if strings.TrimSpace(cacheKey) != "" {
		s.setCachedIndex(fmt.Sprintf("%s@%s", cacheKey, parentHash), idx)
	}
	return idx, true
}

func (s *CodeIntelService) buildIndexFromStore(store *gotstore.RepoStore, commitHash object.Hash, indexRoot string) (*model.Index, error) {
	// Read file blobs directly from the object store to avoid temp-dir materialization.
	files, err := s.flattenTreeForCommit(store, commitHash)
	if err != nil {
		return nil, fmt.Errorf("flatten tree: %w", err)
	}
	if strings.TrimSpace(indexRoot) == "" {
		indexRoot = string(commitHash)
	}

	builder := newCodeIntelIndexBuilder()
	idx := &model.Index{
		Version:     repoIndexSchemaVersion,
		Root:        fmt.Sprintf("%s@%s", indexRoot, commitHash),
		GeneratedAt: time.Now().UTC(),
		Files:       make([]model.FileSummary, 0, len(files)),
	}

	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	for _, fe := range files {
		// Skip data format files above threshold to avoid OOM from large ASTs.
		if langEntry := grammars.DetectLanguage(fe.Path); langEntry != nil {
			if entity.ShouldSkipExtraction(langEntry.Name, codeintelBlobSize(store, fe.BlobHash), false) {
				continue
			}
		}
		summary, parseErr, parsed := s.parseCodeIntelFileSummary(store, builder, fe.Path, fe.BlobHash)
		if !parsed {
			continue
		}
		if parseErr != nil {
			idx.Errors = append(idx.Errors, *parseErr)
			continue
		}
		idx.Files = append(idx.Files, summary)
	}
	return idx, nil
}

func (s *CodeIntelService) buildIndexIncrementalFromParent(
	store *gotstore.RepoStore,
	commitHash object.Hash,
	commitTreeHash object.Hash,
	parentTreeHash object.Hash,
	parentIndex *model.Index,
	indexRoot string,
) (*model.Index, error) {
	if parentIndex == nil {
		return nil, fmt.Errorf("missing parent index")
	}

	changedPaths, commitFilesByPath, err := changedCodeIntelFilesBetweenTrees(store.Objects, parentTreeHash, commitTreeHash)
	if err != nil {
		return nil, fmt.Errorf("diff trees: %w", err)
	}

	if strings.TrimSpace(indexRoot) == "" {
		indexRoot = string(commitHash)
	}
	idx := &model.Index{
		Version:     repoIndexSchemaVersion,
		Root:        fmt.Sprintf("%s@%s", indexRoot, commitHash),
		GeneratedAt: time.Now().UTC(),
		Files:       make([]model.FileSummary, 0, len(commitFilesByPath)),
	}

	parentFilesByPath := codeIntelFileSummariesByPath(parentIndex)
	parentErrorsByPath := codeIntelParseErrorsByPath(parentIndex)
	changedSummaries := make(map[string]model.FileSummary, len(changedPaths))
	changedErrorsByPath := make(map[string][]model.ParseError)
	builder := newCodeIntelIndexBuilder()

	changed := make([]string, 0, len(changedPaths))
	for path := range changedPaths {
		changed = append(changed, path)
	}
	sort.Strings(changed)
	for _, path := range changed {
		fe, exists := commitFilesByPath[path]
		if !exists {
			// File removed from commit tree.
			continue
		}
		summary, parseErr, parsed := s.parseCodeIntelFileSummary(store, builder, path, fe.BlobHash)
		if !parsed {
			continue
		}
		if parseErr != nil {
			changedErrorsByPath[path] = append(changedErrorsByPath[path], *parseErr)
			continue
		}
		changedSummaries[path] = summary
	}

	paths := make([]string, 0, len(commitFilesByPath))
	for path := range commitFilesByPath {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if _, changed := changedPaths[path]; changed {
			if summary, ok := changedSummaries[path]; ok {
				idx.Files = append(idx.Files, summary)
			}
			if parseErrs, ok := changedErrorsByPath[path]; ok {
				idx.Errors = append(idx.Errors, parseErrs...)
			}
			continue
		}

		if summary, ok := parentFilesByPath[path]; ok {
			idx.Files = append(idx.Files, summary)
		}
		if parseErrs, ok := parentErrorsByPath[path]; ok {
			idx.Errors = append(idx.Errors, parseErrs...)
		}
	}

	sort.Slice(idx.Errors, func(i, j int) bool {
		if idx.Errors[i].Path == idx.Errors[j].Path {
			return idx.Errors[i].Error < idx.Errors[j].Error
		}
		return idx.Errors[i].Path < idx.Errors[j].Path
	})
	return idx, nil
}

func (s *CodeIntelService) parseCodeIntelFileSummary(
	store *gotstore.RepoStore,
	builder *index.Builder,
	path string,
	blobHash string,
) (model.FileSummary, *model.ParseError, bool) {
	parser, ok := builder.ParserForPath(path)
	if !ok {
		return model.FileSummary{}, nil, false
	}
	blob, err := store.Objects.ReadBlob(object.Hash(blobHash))
	if err != nil {
		return model.FileSummary{}, &model.ParseError{
			Path:  path,
			Error: fmt.Sprintf("read blob: %v", err),
		}, true
	}
	summary, err := parser.Parse(path, blob.Data)
	if err != nil {
		return model.FileSummary{}, &model.ParseError{
			Path:  path,
			Error: err.Error(),
		}, true
	}

	summary.Path = path
	summary.Language = parser.Language()
	summary.SizeBytes = int64(len(blob.Data))
	for i := range summary.Symbols {
		summary.Symbols[i].File = path
	}
	for i := range summary.References {
		summary.References[i].File = path
	}
	return summary, nil, true
}

func changedCodeIntelFilesBetweenTrees(store *object.Store, parentTreeHash, commitTreeHash object.Hash) (map[string]struct{}, map[string]FileEntry, error) {
	parentFiles, err := flattenTree(store, parentTreeHash, "")
	if err != nil {
		return nil, nil, err
	}
	commitFiles, err := flattenTree(store, commitTreeHash, "")
	if err != nil {
		return nil, nil, err
	}

	parentFilesByPath := fileEntriesByPath(parentFiles)
	commitFilesByPath := fileEntriesByPath(commitFiles)
	changedPaths := make(map[string]struct{})

	for path, commitFile := range commitFilesByPath {
		parentFile, ok := parentFilesByPath[path]
		if !ok || parentFile.BlobHash != commitFile.BlobHash {
			changedPaths[path] = struct{}{}
		}
	}
	for path := range parentFilesByPath {
		if _, ok := commitFilesByPath[path]; !ok {
			changedPaths[path] = struct{}{}
		}
	}

	return changedPaths, commitFilesByPath, nil
}

func codeIntelFileSummariesByPath(idx *model.Index) map[string]model.FileSummary {
	if idx == nil {
		return nil
	}
	byPath := make(map[string]model.FileSummary, len(idx.Files))
	for i := range idx.Files {
		file := idx.Files[i]
		byPath[file.Path] = file
	}
	return byPath
}

func codeIntelParseErrorsByPath(idx *model.Index) map[string][]model.ParseError {
	if idx == nil || len(idx.Errors) == 0 {
		return nil
	}
	byPath := make(map[string][]model.ParseError, len(idx.Errors))
	for i := range idx.Errors {
		parseErr := idx.Errors[i]
		byPath[parseErr.Path] = append(byPath[parseErr.Path], parseErr)
	}
	return byPath
}

func (s *CodeIntelService) flattenTreeForCommit(store *gotstore.RepoStore, commitHash object.Hash) ([]FileEntry, error) {
	commit, err := store.Objects.ReadCommit(commitHash)
	if err != nil {
		return nil, fmt.Errorf("read commit: %w", err)
	}
	return flattenTree(store.Objects, commit.TreeHash, "")
}

func (s *CodeIntelService) getCachedIndex(key string) (*model.Index, bool) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.indexes[key]
	if !ok {
		return nil, false
	}
	if s.cacheTTL > 0 && now.Sub(entry.lastAccess) > s.cacheTTL {
		s.removeIndexEntryLocked(entry)
		return nil, false
	}
	entry.lastAccess = now
	if !s.fixIndexEntryAccessLocked(entry) {
		s.rebuildIndexAccessHeapLocked()
		_ = s.fixIndexEntryAccessLocked(entry)
	}
	return entry.index, true
}

func (s *CodeIntelService) setCachedIndex(key string, idx *model.Index) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.indexes == nil {
		s.indexes = make(map[string]*codeIntelCacheEntry)
	}
	if entry, ok := s.indexes[key]; ok {
		entry.index = idx
		entry.lastAccess = now
		if !s.fixIndexEntryAccessLocked(entry) {
			s.rebuildIndexAccessHeapLocked()
			_ = s.fixIndexEntryAccessLocked(entry)
		}
	} else {
		entry := &codeIntelCacheEntry{
			key:        key,
			index:      idx,
			lastAccess: now,
			heapIndex:  -1,
		}
		s.indexes[key] = entry
		heap.Push(&s.indexAccess, entry)
	}
	if s.cacheMaxItems <= 0 {
		return
	}
	for len(s.indexes) > s.cacheMaxItems {
		s.evictOldestIndexEntryLocked()
	}
}

func (s *CodeIntelService) fixIndexEntryAccessLocked(entry *codeIntelCacheEntry) bool {
	if entry == nil {
		return false
	}
	idx := entry.heapIndex
	if idx < 0 || idx >= len(s.indexAccess) || s.indexAccess[idx] != entry {
		return false
	}
	heap.Fix(&s.indexAccess, idx)
	return true
}

func (s *CodeIntelService) removeIndexEntryLocked(entry *codeIntelCacheEntry) {
	if entry == nil {
		return
	}

	if current, ok := s.indexes[entry.key]; ok && current == entry {
		delete(s.indexes, entry.key)
	}

	idx := entry.heapIndex
	if idx >= 0 && idx < len(s.indexAccess) && s.indexAccess[idx] == entry {
		heap.Remove(&s.indexAccess, idx)
		return
	}
	for i := range s.indexAccess {
		if s.indexAccess[i] == entry {
			heap.Remove(&s.indexAccess, i)
			return
		}
	}
	entry.heapIndex = -1
}

func (s *CodeIntelService) rebuildIndexAccessHeapLocked() {
	rebuilt := make(codeIntelIndexAccessHeap, 0, len(s.indexes))
	for key, entry := range s.indexes {
		if entry == nil {
			delete(s.indexes, key)
			continue
		}
		entry.key = key
		entry.heapIndex = len(rebuilt)
		rebuilt = append(rebuilt, entry)
	}
	heap.Init(&rebuilt)
	s.indexAccess = rebuilt
}

func (s *CodeIntelService) evictOldestIndexEntryLocked() {
	for len(s.indexAccess) > 0 {
		entry := heap.Pop(&s.indexAccess).(*codeIntelCacheEntry)
		current, ok := s.indexes[entry.key]
		if !ok || current != entry {
			continue
		}
		delete(s.indexes, entry.key)
		return
	}

	for _, entry := range s.indexes {
		s.removeIndexEntryLocked(entry)
		return
	}
}
