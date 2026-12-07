package service

import (
	"container/heap"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/models"
	"m31labs.dev/canopy/pkg/model"
	"m31labs.dev/canopy/pkg/query"
)

// SymbolResult is a symbol with its file path.
type SymbolResult struct {
	File      string `json:"file"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Signature string `json:"signature,omitempty"`
	Receiver  string `json:"receiver,omitempty"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// SearchSymbols finds symbols matching a selector or name pattern.
func (s *CodeIntelService) SearchSymbols(ctx context.Context, owner, repo, ref, selectorStr string) ([]SymbolResult, error) {
	selectorText := strings.TrimSpace(selectorStr)
	if selectorText == "" {
		selectorText = "*"
	}

	commitHash, err := s.browseSvc.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		return nil, fmt.Errorf("resolve ref: %w", err)
	}
	repoModel, err := s.repoSvc.Get(ctx, owner, repo)
	if err != nil {
		return nil, err
	}

	sel, selErr := query.ParseSelector(selectorText)
	if selErr != nil && selectorContainsFilterSyntax(selectorText) {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSymbolSelector, selErr)
	}

	if err := s.ensureEntityIndexForCommit(ctx, owner, repo, ref, repoModel.ID, commitHash); err == nil {
		if selErr == nil {
			results, err := s.searchSymbolsFromEntityIndexSelector(ctx, repoModel.ID, string(commitHash), sel)
			if err == nil {
				return results, nil
			}
		} else {
			if bloom, ok := s.loadCommitSymbolBloom(ctx, owner, repo, repoModel.ID, commitHash); ok &&
				bloom.supportsEntityTextSearch() &&
				!bloomMightContainPlainTextQuery(bloom, selectorText) {
				return []SymbolResult{}, nil
			}
			entries, err := s.db.SearchEntityIndexEntries(ctx, repoModel.ID, string(commitHash), selectorText, "", defaultSymbolSearchLimit)
			if err == nil {
				return symbolResultsFromEntityIndexEntries(entries), nil
			}
		}
	}

	if selErr != nil {
		if bloom, ok := s.loadCommitSymbolBloom(ctx, owner, repo, repoModel.ID, commitHash); ok &&
			bloom.supportsIndexContainsSearch() &&
			!bloomMightContainPlainTextQuery(bloom, selectorText) {
			return []SymbolResult{}, nil
		}
	}

	// Fallback: use semantic index in memory/object-store when DB-backed symbol rows are unavailable.
	idx, err := s.BuildIndex(ctx, owner, repo, string(commitHash))
	if err != nil {
		return nil, err
	}
	if selErr == nil {
		return searchSymbolsFromIndexWithSelector(idx, sel), nil
	}
	return searchSymbolsFromIndexWithContains(idx, selectorText), nil
}

func (s *CodeIntelService) ensureEntityIndexForCommit(ctx context.Context, owner, repo, ref string, repoID int64, commitHash object.Hash) error {
	ok, err := s.db.HasEntityIndexForCommit(ctx, repoID, string(commitHash))
	if err == nil && ok {
		return nil
	}

	idx, err := s.BuildIndex(ctx, owner, repo, string(commitHash))
	if err != nil {
		return err
	}
	return s.persistEntityIndex(ctx, repoID, string(commitHash), idx)
}

func (s *CodeIntelService) searchSymbolsFromEntityIndexSelector(ctx context.Context, repoID int64, commitHash string, sel query.Selector) ([]SymbolResult, error) {
	kind := ""
	if sel.Kind != "*" {
		kind = sel.Kind
	}

	entries, err := s.db.ListEntityIndexEntriesByCommit(ctx, repoID, commitHash, kind, 0)
	if err != nil {
		return nil, err
	}
	if !selectorNeedsSymbolMatch(sel) {
		return symbolResultsFromEntityIndexEntries(entries), nil
	}

	var results []SymbolResult
	for _, entry := range entries {
		sym := model.Symbol{
			File:      entry.FilePath,
			Kind:      entry.Kind,
			Name:      entry.Name,
			Signature: entry.Signature,
			Receiver:  entry.Receiver,
			StartLine: entry.StartLine,
			EndLine:   entry.EndLine,
		}
		if sel.Match(sym) {
			results = append(results, symbolResultFromEntityIndexEntry(entry))
		}
	}
	return results, nil
}

func selectorContainsFilterSyntax(raw string) bool {
	return strings.Contains(raw, "[") || strings.Contains(raw, "]")
}

func selectorNeedsSymbolMatch(sel query.Selector) bool {
	return sel.NameRE != nil ||
		sel.SignatureRE != nil ||
		sel.ReceiverRE != nil ||
		sel.FileRE != nil ||
		sel.StartMin != nil ||
		sel.StartMax != nil ||
		sel.EndMin != nil ||
		sel.EndMax != nil ||
		sel.Line != nil
}

func symbolResultsFromEntityIndexEntries(entries []models.EntityIndexEntry) []SymbolResult {
	results := make([]SymbolResult, 0, len(entries))
	for _, entry := range entries {
		results = append(results, symbolResultFromEntityIndexEntry(entry))
	}
	return results
}

func symbolResultFromEntityIndexEntry(entry models.EntityIndexEntry) SymbolResult {
	return SymbolResult{
		File:      entry.FilePath,
		Kind:      entry.Kind,
		Name:      entry.Name,
		Signature: entry.Signature,
		Receiver:  entry.Receiver,
		StartLine: entry.StartLine,
		EndLine:   entry.EndLine,
	}
}

func searchSymbolsFromIndexWithSelector(idx *model.Index, sel query.Selector) []SymbolResult {
	var results []SymbolResult
	for _, f := range idx.Files {
		for _, sym := range f.Symbols {
			if sel.Match(sym) {
				results = append(results, SymbolResult{
					File:      f.Path,
					Kind:      sym.Kind,
					Name:      sym.Name,
					Signature: sym.Signature,
					Receiver:  sym.Receiver,
					StartLine: sym.StartLine,
					EndLine:   sym.EndLine,
				})
			}
		}
	}
	return results
}

func searchSymbolsFromIndexWithContains(idx *model.Index, rawQuery string) []SymbolResult {
	needle := strings.ToLower(strings.TrimSpace(rawQuery))
	if needle == "" {
		return nil
	}
	var results []SymbolResult
	for _, f := range idx.Files {
		for _, sym := range f.Symbols {
			if strings.Contains(strings.ToLower(sym.Name), needle) ||
				strings.Contains(strings.ToLower(sym.Signature), needle) ||
				strings.Contains(strings.ToLower(sym.Receiver), needle) {
				results = append(results, SymbolResult{
					File:      f.Path,
					Kind:      sym.Kind,
					Name:      sym.Name,
					Signature: sym.Signature,
					Receiver:  sym.Receiver,
					StartLine: sym.StartLine,
					EndLine:   sym.EndLine,
				})
			}
		}
	}
	return results
}

func symbolBloomCacheKey(repoID int64, commitHash string) string {
	return fmt.Sprintf("%d@%s", repoID, strings.TrimSpace(commitHash))
}

func (s *CodeIntelService) getCommitSymbolBloom(repoID int64, commitHash string) (*symbolSearchBloomFilter, bool) {
	return s.getCachedSymbolBloom(symbolBloomCacheKey(repoID, commitHash))
}

func (s *CodeIntelService) getCachedSymbolBloom(key string) (*symbolSearchBloomFilter, bool) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.symbolBlooms[key]
	if !ok {
		return nil, false
	}
	if s.cacheTTL > 0 && now.Sub(entry.lastAccess) > s.cacheTTL {
		s.removeSymbolBloomEntryLocked(entry)
		return nil, false
	}
	entry.lastAccess = now
	if !s.fixBloomEntryAccessLocked(entry) {
		s.rebuildBloomAccessHeapLocked()
		_ = s.fixBloomEntryAccessLocked(entry)
	}
	return entry.filter, true
}

func (s *CodeIntelService) setCommitSymbolBloom(repoID int64, commitHash string, bloom *symbolSearchBloomFilter) {
	if bloom == nil {
		return
	}
	s.setCachedSymbolBloom(symbolBloomCacheKey(repoID, commitHash), bloom)
}

func (s *CodeIntelService) setCachedSymbolBloom(key string, bloom *symbolSearchBloomFilter) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.symbolBlooms == nil {
		s.symbolBlooms = make(map[string]*codeIntelBloomCacheEntry)
	}
	if entry, ok := s.symbolBlooms[key]; ok {
		entry.filter = bloom
		entry.lastAccess = now
		if !s.fixBloomEntryAccessLocked(entry) {
			s.rebuildBloomAccessHeapLocked()
			_ = s.fixBloomEntryAccessLocked(entry)
		}
	} else {
		entry := &codeIntelBloomCacheEntry{
			key:        key,
			filter:     bloom,
			lastAccess: now,
			heapIndex:  -1,
		}
		s.symbolBlooms[key] = entry
		heap.Push(&s.bloomAccess, entry)
	}
	if s.cacheMaxItems <= 0 {
		return
	}
	for len(s.symbolBlooms) > s.cacheMaxItems {
		s.evictOldestSymbolBloomEntryLocked()
	}
}

func (s *CodeIntelService) fixBloomEntryAccessLocked(entry *codeIntelBloomCacheEntry) bool {
	if entry == nil {
		return false
	}
	idx := entry.heapIndex
	if idx < 0 || idx >= len(s.bloomAccess) || s.bloomAccess[idx] != entry {
		return false
	}
	heap.Fix(&s.bloomAccess, idx)
	return true
}

func (s *CodeIntelService) removeSymbolBloomEntryLocked(entry *codeIntelBloomCacheEntry) {
	if entry == nil {
		return
	}

	if current, ok := s.symbolBlooms[entry.key]; ok && current == entry {
		delete(s.symbolBlooms, entry.key)
	}

	idx := entry.heapIndex
	if idx >= 0 && idx < len(s.bloomAccess) && s.bloomAccess[idx] == entry {
		heap.Remove(&s.bloomAccess, idx)
		return
	}
	for i := range s.bloomAccess {
		if s.bloomAccess[i] == entry {
			heap.Remove(&s.bloomAccess, i)
			return
		}
	}
	entry.heapIndex = -1
}

func (s *CodeIntelService) rebuildBloomAccessHeapLocked() {
	rebuilt := make(codeIntelBloomAccessHeap, 0, len(s.symbolBlooms))
	for key, entry := range s.symbolBlooms {
		if entry == nil {
			delete(s.symbolBlooms, key)
			continue
		}
		entry.key = key
		entry.heapIndex = len(rebuilt)
		rebuilt = append(rebuilt, entry)
	}
	heap.Init(&rebuilt)
	s.bloomAccess = rebuilt
}

func (s *CodeIntelService) evictOldestSymbolBloomEntryLocked() {
	for len(s.bloomAccess) > 0 {
		entry := heap.Pop(&s.bloomAccess).(*codeIntelBloomCacheEntry)
		current, ok := s.symbolBlooms[entry.key]
		if !ok || current != entry {
			continue
		}
		delete(s.symbolBlooms, entry.key)
		return
	}

	for _, entry := range s.symbolBlooms {
		s.removeSymbolBloomEntryLocked(entry)
		return
	}
}

func (s *CodeIntelService) loadCommitSymbolBloom(ctx context.Context, owner, repo string, repoID int64, commitHash object.Hash) (*symbolSearchBloomFilter, bool) {
	commit := string(commitHash)
	if bloom, ok := s.getCommitSymbolBloom(repoID, commit); ok {
		return bloom, true
	}

	cacheKey := fmt.Sprintf("%s/%s@%s", owner, repo, commitHash)
	if idx, ok := s.getCachedIndex(cacheKey); ok {
		bloom := buildSymbolSearchBloomFromIndex(idx)
		s.setCommitSymbolBloom(repoID, commit, bloom)
		return bloom, true
	}

	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, false
	}
	_, _, _ = s.loadPersistedIndex(ctx, store, repoID, commit)
	return s.getCommitSymbolBloom(repoID, commit)
}
