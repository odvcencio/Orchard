package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/odvcencio/orchard/internal/service"
)

// EntityImpact holds impact data for a single changed entity.
type EntityImpact struct {
	Key           string                       `json:"key"`
	Name          string                       `json:"name"`
	File          string                       `json:"file"`
	ChangeType    string                       `json:"change_type"`
	CallerCount   int                          `json:"caller_count"`
	DirectCallers []service.ImpactDirectCaller `json:"direct_callers,omitempty"`
}

// PRImpactResponse holds aggregated impact data for a pull request.
type PRImpactResponse struct {
	Entities        []EntityImpact `json:"entities"`
	TotalCallers    int            `json:"total_callers"`
	HighImpactCount int            `json:"high_impact_count"` // entities with >= 5 callers
}

func (s *Server) handlePRImpact(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")
	number, ok := parsePathPositiveInt(w, r, "number", "pull request number")
	if !ok {
		return
	}

	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}

	pr, err := s.prSvc.Get(r.Context(), repo.ID, number)
	if err != nil {
		jsonError(w, "pull request not found", http.StatusNotFound)
		return
	}

	// Get the diff to know which entities changed.
	diffResult, err := s.prSvc.Diff(r.Context(), owner, repoName, pr)
	if err != nil {
		slog.Error("pr impact diff", "error", err, "pr_id", pr.ID)
		jsonError(w, "failed to compute diff", http.StatusInternalServerError)
		return
	}

	// For each modified or removed entity, run impact analysis against the target branch.
	// Use the target branch ref since we want to know who calls the entities that are changing.
	ref := pr.TargetBranch

	// Collect work items.
	type workItem struct {
		key        string
		entityName string
		filePath   string
		changeType string
	}
	var items []workItem
	for _, file := range diffResult.Files {
		for _, change := range file.Changes {
			if change.Type == "added" {
				continue
			}
			entityName := ""
			if change.Before != nil {
				entityName = change.Before.Name
			} else if change.After != nil {
				entityName = change.After.Name
			}
			if entityName == "" {
				continue
			}
			items = append(items, workItem{
				key:        change.Key,
				entityName: entityName,
				filePath:   file.Path,
				changeType: change.Type,
			})
		}
	}

	// Run impact analysis with bounded concurrency and timeout.
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	const maxConcurrency = 5
	sem := make(chan struct{}, maxConcurrency)
	var mu sync.Mutex
	var entities []EntityImpact
	totalCallers := 0
	highImpact := 0

	var wg sync.WaitGroup
	for _, item := range items {
		wg.Add(1)
		go func(it workItem) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			impact, err := s.codeIntelSvc.GetImpactAnalysis(ctx, owner, repoName, ref, it.entityName)
			if err != nil || impact == nil {
				return
			}
			callerCount := len(impact.DirectCallers)
			if callerCount == 0 {
				return
			}

			mu.Lock()
			totalCallers += callerCount
			if callerCount >= 5 {
				highImpact++
			}
			entities = append(entities, EntityImpact{
				Key:           it.key,
				Name:          it.entityName,
				File:          it.filePath,
				ChangeType:    it.changeType,
				CallerCount:   callerCount,
				DirectCallers: impact.DirectCallers,
			})
			mu.Unlock()
		}(item)
	}
	wg.Wait()

	if entities == nil {
		entities = []EntityImpact{}
	}

	jsonResponse(w, http.StatusOK, PRImpactResponse{
		Entities:        entities,
		TotalCallers:    totalCallers,
		HighImpactCount: highImpact,
	})
}
