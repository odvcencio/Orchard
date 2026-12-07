package service

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
	"weak"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/apperr"
	"m31labs.dev/canopy/pkg/model"
	"m31labs.dev/canopy/pkg/vectorindex"
	"m31labs.dev/canopy/pkg/xref"
)

const (
	DefaultSemanticSearchTop = vectorindex.DefaultTop
	MaxSemanticSearchTop     = 100
	DefaultContextBudget     = 4000
	MaxContextBudget         = 32000

	semanticCacheCapacity  = 8
	semanticCacheMaxBytes  = 128 << 20 // 128 MiB estimated source/vector footprint cap
	semanticBuildMaxActive = 2
	contextSemanticTop     = 64
)

type SemanticSearchOptions struct {
	Top      int
	Hybrid   *bool // nil enables hybrid search.
	Language string
	File     string // Repository-relative file or directory.
	Kind     string
}

type ContextPackRequest struct {
	Query        string   `json:"query"`
	FocusSymbols []string `json:"focus_symbols"`
	BudgetTokens int      `json:"budget_tokens"`
	Semantic     *bool    `json:"semantic"` // nil enables semantic ranking.
}

type ContextPackItem struct {
	xref.Definition
	Body    string   `json:"body,omitempty"`
	Score   float64  `json:"score"`
	Reasons []string `json:"reasons"`
}

type ContextPackResponse struct {
	Commit       string            `json:"commit"`
	Items        []ContextPackItem `json:"items"`
	BudgetTokens int               `json:"budget_tokens"`
	BudgetUsed   int               `json:"budget_used"`
	OmittedCount int               `json:"omitted_count"`
}

type semanticCacheKey struct {
	service     weak.Pointer[CodeIntelService]
	owner, repo string
	commit      object.Hash
}

type semanticCacheEntry struct {
	index    *vectorindex.Index
	estBytes int64
	lastUsed uint64
}

type semanticInflight struct {
	done chan struct{}
	idx  *vectorindex.Index
	err  error
}

type semanticIndexCache struct {
	mu         sync.Mutex
	clock      uint64
	totalBytes int64
	entries    map[semanticCacheKey]semanticCacheEntry
	inflight   map[semanticCacheKey]*semanticInflight
}

var (
	hostedSemanticIndexes = semanticIndexCache{
		entries:  make(map[semanticCacheKey]semanticCacheEntry),
		inflight: make(map[semanticCacheKey]*semanticInflight),
	}
	// Bound temporary source materialization across concurrent cold requests.
	semanticBuildSlot = make(chan struct{}, semanticBuildMaxActive)
)

func (c *semanticIndexCache) get(key semanticCacheKey) *vectorindex.Index {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil
	}
	c.clock++
	entry.lastUsed = c.clock
	c.entries[key] = entry
	return entry.index
}

func (c *semanticIndexCache) put(key semanticCacheKey, index *vectorindex.Index, estBytes int64) {
	if estBytes < 1024 {
		estBytes = 1024
	}
	// Do not evict the entire cache for a single entry that exceeds the total budget.
	if estBytes > semanticCacheMaxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev, exists := c.entries[key]; exists {
		c.totalBytes -= prev.estBytes
	}
	// Evict least-recently-used entries until both count and byte budgets are satisfied.
	for len(c.entries) > 0 && (len(c.entries) >= semanticCacheCapacity || c.totalBytes+estBytes > semanticCacheMaxBytes) {
		var oldestKey semanticCacheKey
		oldestUse := c.clock + 1
		for candidate, entry := range c.entries {
			if candidate == key {
				continue
			}
			if entry.lastUsed < oldestUse {
				oldestKey, oldestUse = candidate, entry.lastUsed
			}
		}
		if oldestUse == c.clock+1 {
			break
		}
		c.totalBytes -= c.entries[oldestKey].estBytes
		delete(c.entries, oldestKey)
	}
	c.clock++
	c.entries[key] = semanticCacheEntry{index: index, estBytes: estBytes, lastUsed: c.clock}
	c.totalBytes += estBytes
}

// SemanticSearch searches committed source using TurboQuant and, by default,
// BM25 with reciprocal rank fusion.
func (s *CodeIntelService) SemanticSearch(ctx context.Context, owner, repo, ref, query string, opts SemanticSearchOptions) ([]vectorindex.SearchHit, error) {
	if strings.TrimSpace(query) == "" {
		return nil, apperr.New(apperr.BadRequest, "query is required", nil)
	}
	if opts.Top < 0 || opts.Top > MaxSemanticSearchTop {
		return nil, apperr.New(apperr.BadRequest, "top must be between 1 and 100 when specified", nil)
	}
	commit, err := s.browseSvc.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		return nil, err
	}
	vectors, err := s.semanticIndex(ctx, owner, repo, commit)
	if err != nil {
		return nil, err
	}
	options := vectorindex.SearchOptions{
		Top: opts.Top, Language: opts.Language, Path: opts.File, Kind: opts.Kind,
	}
	if opts.Hybrid != nil && !*opts.Hybrid {
		return vectors.Search(ctx, query, options)
	}
	return vectors.HybridSearch(ctx, query, vectorindex.HybridSearchOptions(options))
}

func (s *CodeIntelService) semanticIndex(ctx context.Context, owner, repo string, commit object.Hash) (*vectorindex.Index, error) {
	key := semanticCacheKey{service: weak.Make(s), owner: owner, repo: repo, commit: commit}
	if cached := hostedSemanticIndexes.get(key); cached != nil {
		return cached, nil
	}

	// Coalesce concurrent cold builds for the same (service, owner, repo, commit)
	// so callers do not serialize or duplicate work for the same repository commit.
	hostedSemanticIndexes.mu.Lock()
	if entry, ok := hostedSemanticIndexes.entries[key]; ok {
		hostedSemanticIndexes.clock++
		entry.lastUsed = hostedSemanticIndexes.clock
		hostedSemanticIndexes.entries[key] = entry
		hostedSemanticIndexes.mu.Unlock()
		return entry.index, nil
	}
	if call, ok := hostedSemanticIndexes.inflight[key]; ok {
		hostedSemanticIndexes.mu.Unlock()
		select {
		case <-call.done:
			return call.idx, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &semanticInflight{done: make(chan struct{})}
	hostedSemanticIndexes.inflight[key] = call
	hostedSemanticIndexes.mu.Unlock()

	defer func() {
		hostedSemanticIndexes.mu.Lock()
		delete(hostedSemanticIndexes.inflight, key)
		hostedSemanticIndexes.mu.Unlock()
		close(call.done)
	}()

	select {
	case semanticBuildSlot <- struct{}{}:
		defer func() { <-semanticBuildSlot }()
	case <-ctx.Done():
		call.err = ctx.Err()
		return nil, call.err
	}

	// Pin the Canopy index and source blobs to the same commit.
	idx, err := s.semanticStructuralIndex(ctx, owner, repo, commit)
	if err != nil {
		call.err = err
		return nil, err
	}
	store, blobs, err := s.semanticBlobs(ctx, owner, repo, commit)
	if err != nil {
		call.err = err
		return nil, err
	}
	vectors, estBytes, err := buildHostedVectorIndex(ctx, idx, store, blobs)
	if err != nil {
		call.err = err
		return nil, err
	}
	hostedSemanticIndexes.put(key, vectors, estBytes)
	call.idx = vectors
	return vectors, nil
}

func (s *CodeIntelService) semanticStructuralIndex(ctx context.Context, owner, repo string, commit object.Hash) (*model.Index, error) {
	root := owner + "/" + repo
	key := root + "@" + string(commit)
	if idx, ok := s.getCachedIndex(key); ok {
		return idx, nil
	}
	repository, err := s.repoSvc.Get(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	idx, found, err := s.loadPersistedIndex(ctx, store, repository.ID, string(commit))
	if err != nil || !found {
		idx, err = s.buildIndexForCommit(ctx, repository.ID, store, root, commit)
		if err != nil {
			return nil, err
		}
		_ = s.persistIndex(ctx, store, repository.ID, string(commit), idx)
	}
	s.setCachedIndex(key, idx)
	return idx, nil
}

func (s *CodeIntelService) semanticBlobs(ctx context.Context, owner, repo string, commit object.Hash) (*object.Store, map[string]FileEntry, error) {
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, nil, err
	}
	files, err := s.flattenTreeForCommit(store, commit)
	if err != nil {
		return nil, nil, err
	}
	return store.Objects, fileEntriesByPath(files), nil
}

func buildHostedVectorIndex(ctx context.Context, idx *model.Index, store *object.Store, blobs map[string]FileEntry) (*vectorindex.Index, int64, error) {
	// Canopy v0.19 takes a filesystem root. Materialize only indexed files
	// as regular files in a private directory.
	dir, err := os.MkdirTemp("", "orchard-semantic-*")
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(dir)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()

	var totalSourceBytes int64
	for _, file := range idx.Files {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if !fs.ValidPath(file.Path) || file.Path == "." {
			return nil, 0, fmt.Errorf("invalid indexed source path %q", file.Path)
		}
		source, err := readSemanticBlob(store, blobs, file.Path)
		if err != nil {
			return nil, 0, err
		}
		totalSourceBytes += int64(len(source))
		path := filepath.FromSlash(file.Path)
		if err := root.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, 0, err
		}
		if err := root.WriteFile(path, source, 0o600); err != nil {
			return nil, 0, err
		}
	}
	vectors, err := vectorindex.BuildFromIndex(idx, dir, vectorindex.BuildOptions{Context: ctx})
	if err != nil {
		return nil, 0, err
	}
	// Estimate memory footprint conservatively (index vectors + quantized metadata ~ 2x source bytes).
	estBytes := totalSourceBytes*2 + int64(len(idx.Files))*1024
	return vectors, estBytes, nil
}

func readSemanticBlob(store *object.Store, blobs map[string]FileEntry, path string) ([]byte, error) {
	file, ok := blobs[path]
	if !ok {
		return nil, fmt.Errorf("indexed source %q missing from commit", path)
	}
	blob, err := store.ReadBlob(object.Hash(file.BlobHash))
	if err != nil {
		return nil, fmt.Errorf("read indexed source %q: %w", path, err)
	}
	return blob.Data, nil
}

// PackContext ranks definitions around explicit or query-derived seeds and
// fills the budget with source bodies and signatures.
func (s *CodeIntelService) PackContext(ctx context.Context, owner, repo, ref string, req ContextPackRequest) (*ContextPackResponse, error) {
	query := strings.TrimSpace(req.Query)
	focus := make(map[string]bool, len(req.FocusSymbols))
	for _, name := range req.FocusSymbols {
		if name = strings.TrimSpace(name); name != "" {
			focus[name] = true
		}
	}
	if query == "" && len(focus) == 0 {
		return nil, apperr.New(apperr.BadRequest, "query or focus_symbols is required", nil)
	}
	if req.BudgetTokens < 0 {
		return nil, apperr.New(apperr.BadRequest, "budget_tokens must be positive", nil)
	}
	budget := req.BudgetTokens
	if budget == 0 {
		budget = DefaultContextBudget
	}
	budget = min(budget, MaxContextBudget)

	commit, err := s.browseSvc.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		return nil, err
	}
	idx, err := s.semanticStructuralIndex(ctx, owner, repo, commit)
	if err != nil {
		return nil, err
	}
	graph, err := xref.Build(idx)
	if err != nil {
		return nil, fmt.Errorf("build context call graph: %w", err)
	}
	var hits []vectorindex.SearchHit
	if query != "" && (req.Semantic == nil || *req.Semantic) {
		vectors, err := s.semanticIndex(ctx, owner, repo, commit)
		if err != nil {
			return nil, err
		}
		hits, err = vectors.Search(ctx, query, vectorindex.SearchOptions{Top: contextSemanticTop})
		if err != nil {
			return nil, err
		}
	}

	ranked, err := rankContextDefinitions(ctx, &graph, focus, query, hits)
	if err != nil {
		return nil, err
	}
	result := &ContextPackResponse{Commit: string(commit), Items: []ContextPackItem{}, BudgetTokens: budget}
	if len(ranked) == 0 {
		return result, nil
	}
	store, blobs, err := s.semanticBlobs(ctx, owner, repo, commit)
	if err != nil {
		return nil, err
	}
	if err := packDefinitionBodies(ctx, result, ranked, store, blobs); err != nil {
		return nil, err
	}
	return result, nil
}

type contextSymbolLocation struct {
	file, name, kind string
	start, end       int
}

type rankedContextDefinition struct {
	item    ContextPackItem
	primary bool
}

func rankContextDefinitions(ctx context.Context, graph *xref.Graph, focus map[string]bool, query string, hits []vectorindex.SearchHit) ([]rankedContextDefinition, error) {
	const minSimilarity = 0.15
	similarities := make(map[contextSymbolLocation]float64, len(hits))
	for _, hit := range hits {
		if hit.Score >= minSimilarity {
			key := contextSymbolLocation{hit.File, hit.Name, hit.Kind, hit.StartLine, hit.EndLine}
			similarities[key] = max(similarities[key], float64(hit.Score))
		}
	}
	queryTerms := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
	seeds := make([]float64, len(graph.Definitions))
	candidates := make([]rankedContextDefinition, len(graph.Definitions))
	for i, def := range graph.Definitions {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		candidate := &candidates[i]
		candidate.item.Definition = def
		lexical := contextNameMatch(def.Name, queryTerms)
		similarity := similarities[contextSymbolLocation{def.File, def.Name, def.Kind, def.StartLine, def.EndLine}]
		isFocus := focus[def.ID] || focus[def.Name] || focus[def.File+"#"+def.Name]
		seeds[i] = max(lexical, similarity)
		if isFocus {
			candidate.item.Reasons = append(candidate.item.Reasons, "focus_symbol")
			candidate.item.Score += 2
			seeds[i] = 1
		}
		candidate.primary = seeds[i] > 0
		if lexical > 0 {
			candidate.item.Reasons = append(candidate.item.Reasons, "query_match")
			candidate.item.Score += lexical * 0.5
		}
		if similarity > 0 {
			candidate.item.Reasons = append(candidate.item.Reasons, "semantic_similarity")
			candidate.item.Score += similarity * 0.35
		}
	}
	ranks, err := contextPageRank(ctx, graph, seeds)
	if err != nil {
		return nil, err
	}
	var ranked []rankedContextDefinition
	for i, candidate := range candidates {
		if ranks[i] > 0 {
			candidate.item.Reasons = append(candidate.item.Reasons, "personalized_pagerank")
			candidate.item.Score += ranks[i]
		}
		if candidate.item.Score > 0 {
			ranked = append(ranked, candidate)
		}
	}
	slices.SortStableFunc(ranked, func(a, b rankedContextDefinition) int {
		return cmp.Compare(b.item.Score, a.item.Score)
	})
	return ranked, nil
}

func contextNameMatch(name string, terms []string) float64 {
	name = strings.ToLower(name)
	for _, term := range terms {
		if term == name {
			return 1
		}
	}
	for _, term := range terms {
		if len(term) >= 3 && strings.Contains(name, term) {
			return 0.4
		}
	}
	return 0
}

func contextPageRank(ctx context.Context, graph *xref.Graph, seeds []float64) ([]float64, error) {
	const damping = 0.85
	const reverseWeight = 0.5

	rank := make([]float64, len(seeds))
	var total float64
	for _, weight := range seeds {
		total += weight
	}
	if total == 0 {
		return rank, nil
	}
	out := make([]float64, len(rank))
	for _, edge := range graph.Edges {
		weight := float64(max(1, edge.Count))
		out[edge.CallerIdx] += weight
		out[edge.CalleeIdx] += weight * reverseWeight
	}
	for i, weight := range seeds {
		seeds[i] = weight / total
		rank[i] = seeds[i]
	}
	next := make([]float64, len(rank))
	for range 24 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var dangling float64
		for i, score := range rank {
			if out[i] == 0 {
				dangling += score
			}
		}
		for i, weight := range seeds {
			next[i] = (1 - damping + damping*dangling) * weight
		}
		for _, edge := range graph.Edges {
			from, to := edge.CallerIdx, edge.CalleeIdx
			weight := float64(max(1, edge.Count))
			next[to] += damping * rank[from] * weight / out[from]
			next[from] += damping * rank[to] * weight * reverseWeight / out[to]
		}
		rank, next = next, rank
	}
	return rank, nil
}

func packDefinitionBodies(ctx context.Context, result *ContextPackResponse, ranked []rankedContextDefinition, store *object.Store, blobs map[string]FileEntry) error {
	var source []byte
	var sourcePath string
	for _, candidate := range ranked {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := candidate.item
		remaining := result.BudgetTokens - result.BudgetUsed
		cost := contextItemCost(item)
		if cost > remaining {
			continue
		}
		if candidate.primary && item.Callable {
			if sourcePath != item.File {
				var err error
				source, err = readSemanticBlob(store, blobs, item.File)
				if err != nil {
					return err
				}
				sourcePath = item.File
			}
			item.Body = string(contextSourceLines(source, item.StartLine, item.EndLine, remaining-cost))
			if fullCost := contextItemCost(item); fullCost <= remaining {
				cost = fullCost
			} else {
				item.Body = ""
			}
		}
		if item.Body == "" && item.Signature == "" {
			continue
		}
		result.Items = append(result.Items, item)
		result.BudgetUsed += cost
	}
	result.OmittedCount = len(ranked) - len(result.Items)
	return nil
}

// Charge one token per serialized UTF-8 byte, plus array framing, as a
// conservative upper bound independent of the caller's model tokenizer.
func contextItemCost(item ContextPackItem) int {
	data, _ := json.Marshal(item) // The item contains finite scores and JSON primitives.
	return len(data) + 2
}

func contextSourceLines(source []byte, start, end, maxBytes int) []byte {
	if start < 1 || end < start || maxBytes <= 0 {
		return nil
	}
	for line := 1; line < start; line++ {
		_, after, found := bytes.Cut(source, []byte{'\n'})
		if !found {
			return nil
		}
		source = after
	}
	tail := source
	size := 0
	for line := start; line <= end && len(tail) > 0; line++ {
		before, after, found := bytes.Cut(tail, []byte{'\n'})
		size += len(before)
		if size > maxBytes {
			return nil
		}
		if line == end {
			return source[:size]
		}
		if !found {
			return nil
		}
		size++
		tail = after
	}
	return nil
}
