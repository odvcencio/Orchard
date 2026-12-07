package service

import (
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"m31labs.dev/canopy/pkg/vectorindex"
)

func TestSemanticSearchUsesCommittedBodies(t *testing.T) {
	ctx, pr, store, _ := setupPRMergeTestService(t)
	svc := NewCodeIntelService(pr.db, pr.repoSvc, NewBrowseService(pr.repoSvc))

	const filterFile = "math/alpha.go"
	original := map[string]string{
		filterFile:  "package math\nfunc Evaluate() string { return \"ultraviolet aurora refraction\" }\n",
		"math/b.go": "package math\nfunc Evaluate() string { return \"bicycle wheel spokes\" }\n",
	}
	first := writeCodeIntelIncrementalCommit(t, store, original, nil, "first", 1702100000)
	updated := cloneCodeIntelIncrementalFiles(original)
	updated[filterFile] = strings.ReplaceAll(updated[filterFile], "ultraviolet aurora refraction", "bicycle wheel spokes")
	second := writeCodeIntelIncrementalCommit(t, store, updated, []object.Hash{first}, "second", 1702100001)
	for name, commit := range map[string]object.Hash{"heads/main": first, "heads/" + string(first): second} {
		if err := store.Refs.Set(name, commit); err != nil {
			t.Fatal(err)
		}
	}

	pure := false
	opts := SemanticSearchOptions{Top: 1, Hybrid: &pure, Language: "go", File: filterFile, Kind: "function_definition"}
	const query = "ultraviolet aurora refraction"
	firstHits, err := svc.SemanticSearch(ctx, "alice", "repo", "main", query, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(firstHits) != 1 || firstHits[0].File != filterFile || firstHits[0].Name != "Evaluate" {
		t.Fatalf("unexpected filtered hits: %+v", firstHits)
	}
	firstVectors, err := svc.semanticIndex(ctx, "alice", "repo", first)
	if err != nil {
		t.Fatal(err)
	}
	cachedVectors, err := svc.semanticIndex(ctx, "alice", "repo", first)
	if err != nil || cachedVectors != firstVectors {
		t.Fatalf("same commit did not reuse the vector index: %v", err)
	}

	if err := store.Refs.Set("heads/main", second); err != nil {
		t.Fatal(err)
	}
	nextHits, err := svc.SemanticSearch(ctx, "alice", "repo", "main", query, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(nextHits) != 1 || nextHits[0].Score >= firstHits[0].Score {
		t.Fatalf("body-only search did not reflect the branch update: first=%+v second=%+v", firstHits, nextHits)
	}

	opts.Hybrid = nil
	opts.File = "math"
	hybrid, err := svc.SemanticSearch(ctx, "alice", "repo", "main", "Evaluate", opts)
	if err != nil || len(hybrid) != 1 || hybrid[0].Name != "Evaluate" {
		t.Fatalf("default hybrid hits: %+v, %v", hybrid, err)
	}
	opts.Language = "rust"
	hits, err := svc.SemanticSearch(ctx, "alice", "repo", "main", "Evaluate", opts)
	if err != nil || len(hits) != 0 {
		t.Fatalf("language filter: %+v, %v", hits, err)
	}
}

func TestSemanticIndexCacheEvictsLeastRecentlyUsed(t *testing.T) {
	cache := semanticIndexCache{entries: make(map[semanticCacheKey]semanticCacheEntry)}
	for i := range semanticCacheCapacity {
		cache.put(semanticCacheKey{commit: object.Hash(string(rune('a' + i)))}, new(vectorindex.Index), 4096)
	}
	key := semanticCacheKey{commit: "a"}
	if cache.get(key) == nil {
		t.Fatal("missing first index")
	}
	cache.put(semanticCacheKey{commit: "new"}, new(vectorindex.Index), 4096)
	if len(cache.entries) != semanticCacheCapacity || cache.get(key) == nil || cache.get(semanticCacheKey{commit: "b"}) != nil {
		t.Fatal("cache did not retain the recently accessed index and evict the oldest")
	}
}

func TestSemanticIndexCacheEnforcesByteBudget(t *testing.T) {
	cache := semanticIndexCache{entries: make(map[semanticCacheKey]semanticCacheEntry)}
	half := int64(semanticCacheMaxBytes/2) + 1
	cache.put(semanticCacheKey{commit: "c1"}, new(vectorindex.Index), half)
	cache.put(semanticCacheKey{commit: "c2"}, new(vectorindex.Index), half)
	if cache.get(semanticCacheKey{commit: "c1"}) != nil {
		t.Fatal("expected byte-budget eviction of oldest entry c1")
	}
	if cache.get(semanticCacheKey{commit: "c2"}) == nil {
		t.Fatal("expected newer entry c2 to remain cached")
	}
}

func TestContextPackUsesPageRankAndFallsBackToSignatures(t *testing.T) {
	ctx, pr, store, _ := setupPRMergeTestService(t)
	svc := NewCodeIntelService(pr.db, pr.repoSvc, NewBrowseService(pr.repoSvc))
	commit := writeMainCommit(t, store, `package main

func ProcessOrder() int {
	return discountAmount()
}

func discountAmount() int {
	return 42
}

func unrelated() bool {
	return false
}
`, nil, "context fixture", 1702200000)

	req := ContextPackRequest{FocusSymbols: []string{"main.go#ProcessOrder"}}
	pack, err := svc.PackContext(ctx, "alice", "repo", string(commit), req)
	if err != nil {
		t.Fatal(err)
	}
	if pack.Commit != string(commit) || pack.BudgetTokens != DefaultContextBudget || len(pack.Items) != 2 || pack.OmittedCount != 0 {
		t.Fatalf("unexpected pack: %+v", pack)
	}
	focus, related := pack.Items[0], pack.Items[1]
	if focus.Name != "ProcessOrder" || focus.Body != "func ProcessOrder() int {\n\treturn discountAmount()\n}" || !slices.Contains(focus.Reasons, "focus_symbol") {
		t.Fatalf("unexpected focus: %+v", focus)
	}
	if related.Name != "discountAmount" || related.Body != "" || related.Signature == "" || !slices.Contains(related.Reasons, "personalized_pagerank") {
		t.Fatalf("unexpected call-graph context: %+v", related)
	}
	if pack.BudgetUsed != contextItemCost(focus)+contextItemCost(related) {
		t.Fatalf("unexpected accounting: %+v", pack)
	}

	focus.Body = ""
	req.BudgetTokens = contextItemCost(focus)
	tight, err := svc.PackContext(ctx, "alice", "repo", string(commit), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(tight.Items) != 1 || tight.Items[0].Name != focus.Name || tight.Items[0].Body != "" ||
		tight.BudgetUsed != req.BudgetTokens || tight.OmittedCount != 1 {
		t.Fatalf("unexpected budget fallback: %+v", tight)
	}

	req.BudgetTokens = MaxContextBudget + 1
	large, err := svc.PackContext(ctx, "alice", "repo", string(commit), req)
	if err != nil || large.BudgetTokens != MaxContextBudget {
		t.Fatalf("budget cap: %+v, %v", large, err)
	}

	req = ContextPackRequest{Query: "ProcessOrder"}
	withSemantic, err := svc.PackContext(ctx, "alice", "repo", string(commit), req)
	if err != nil || len(withSemantic.Items) == 0 || !slices.Contains(withSemantic.Items[0].Reasons, "semantic_similarity") {
		t.Fatalf("default semantic ranking: %+v, %v", withSemantic, err)
	}
	disable := false
	req.Semantic = &disable
	withoutSemantic, err := svc.PackContext(ctx, "alice", "repo", string(commit), req)
	if err != nil || len(withoutSemantic.Items) == 0 || slices.Contains(withoutSemantic.Items[0].Reasons, "semantic_similarity") {
		t.Fatalf("disabled semantic ranking: %+v, %v", withoutSemantic, err)
	}
}
