package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

func (s *Server) handleSemanticSearch(w http.ResponseWriter, r *http.Request) {
	repoModel, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	if !s.checkProFeatureAccess(w, r, models.EntitlementFeatureSemanticSearch, repoModel.IsPrivate) {
		return
	}
	params := r.URL.Query()
	top, ok := parseOptionalQueryPositiveInt(w, r, "top", "top", service.DefaultSemanticSearchTop)
	if !ok {
		return
	}
	opts := service.SemanticSearchOptions{
		Top: top, Language: params.Get("lang"), File: params.Get("file"), Kind: params.Get("kind"),
	}
	if params.Has("hybrid") {
		hybrid, err := strconv.ParseBool(params.Get("hybrid"))
		if err != nil {
			jsonError(w, "invalid hybrid query parameter", http.StatusBadRequest)
			return
		}
		opts.Hybrid = &hybrid
	}
	hits, err := s.codeIntelSvc.SemanticSearch(r.Context(), r.PathValue("owner"), r.PathValue("repo"), r.PathValue("ref"), params.Get("q"), opts)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, hits)
}

func (s *Server) handleContextPack(w http.ResponseWriter, r *http.Request) {
	repoModel, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	maxBudget, allowed := s.checkProFeatureAccessWithBudget(w, r, models.EntitlementFeatureContextPacking, repoModel.IsPrivate)
	if !allowed {
		return
	}
	const maxContextBodyBytes = 64 << 10
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxContextBodyBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		jsonError(w, "context request body exceeds 64 KiB", http.StatusRequestEntityTooLarge)
		return
	}
	var req service.ContextPackRequest
	if err != nil || json.Unmarshal(body, &req) != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if maxBudget > 0 && req.BudgetTokens > maxBudget {
		req.BudgetTokens = maxBudget
	}
	result, err := s.codeIntelSvc.PackContext(r.Context(), r.PathValue("owner"), r.PathValue("repo"), r.PathValue("ref"), req)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, result)
}

func (s *Server) handleSearchSymbols(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	selector := r.URL.Query().Get("q")

	if selector == "" {
		selector = "*"
	}

	results, err := s.codeIntelSvc.SearchSymbols(r.Context(), owner, repo, ref, selector)
	if err != nil {
		if errors.Is(err, service.ErrInvalidSymbolSelector) {
			jsonError(w, "invalid symbol selector", http.StatusBadRequest)
			return
		}
		slog.Error("search symbols", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if results == nil {
		results = []service.SymbolResult{}
	}
	jsonResponse(w, http.StatusOK, results)
}

func (s *Server) handleFindReferences(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	name := r.URL.Query().Get("name")

	if name == "" {
		jsonError(w, "name query parameter is required", http.StatusBadRequest)
		return
	}

	results, err := s.codeIntelSvc.FindReferences(r.Context(), owner, repo, ref, name)
	if err != nil {
		slog.Error("find references", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	if results == nil {
		results = []service.ReferenceResult{}
	}
	jsonResponse(w, http.StatusOK, results)
}

func (s *Server) handleCallGraph(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	symbol := r.URL.Query().Get("symbol")

	if symbol == "" {
		jsonError(w, "symbol query parameter is required", http.StatusBadRequest)
		return
	}

	depth, ok := parseOptionalQueryPositiveInt(w, r, "depth", "depth", 3)
	if !ok {
		return
	}
	if depth > 16 {
		jsonError(w, "depth query parameter exceeds maximum of 16", http.StatusBadRequest)
		return
	}

	reverse := r.URL.Query().Get("reverse") == "true"

	result, err := s.codeIntelSvc.GetCallGraph(r.Context(), owner, repo, ref, symbol, depth, reverse)
	if err != nil {
		slog.Error("get call graph", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, result)
}

func (s *Server) handleImpactAnalysis(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	symbol := strings.TrimSpace(r.URL.Query().Get("symbol"))

	if symbol == "" {
		jsonError(w, "symbol query parameter is required", http.StatusBadRequest)
		return
	}

	result, err := s.codeIntelSvc.GetImpactAnalysis(r.Context(), owner, repo, ref, symbol)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, result)
}

func (s *Server) handleGrepStructural(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")

	var req service.GrepRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Pattern) == "" {
		jsonError(w, "pattern is required", http.StatusBadRequest)
		return
	}

	results, err := s.codeIntelSvc.GrepStructural(r.Context(), owner, repo, ref, req)
	if err != nil {
		slog.Error("grep structural", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleGrepDiff(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	spec := r.PathValue("spec")

	// Parse "base...head" from the spec path parameter.
	base, head, ok := strings.Cut(spec, "...")
	if !ok || base == "" || head == "" {
		jsonError(w, "spec must be in the form base...head", http.StatusBadRequest)
		return
	}

	var req service.GrepRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Pattern) == "" {
		jsonError(w, "pattern is required", http.StatusBadRequest)
		return
	}

	results, err := s.codeIntelSvc.GrepDiff(r.Context(), owner, repo, base, head, req)
	if err != nil {
		slog.Error("grep diff", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleGrepStructuralReplace(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")

	var req service.GrepReplaceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Pattern) == "" {
		jsonError(w, "pattern is required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Replacement) == "" {
		jsonError(w, "replacement is required", http.StatusBadRequest)
		return
	}

	results, err := s.codeIntelSvc.GrepStructuralReplace(r.Context(), owner, repo, ref, req)
	if err != nil {
		slog.Error("grep structural replace", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleEntityEdit(w http.ResponseWriter, r *http.Request) {
	repoModel, ok := s.authorizeRepoRequest(w, r, true)
	if !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")

	var req service.EntityEditRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Ref) == "" {
		jsonError(w, "ref is required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.File) == "" {
		jsonError(w, "file is required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.EntityKey) == "" {
		jsonError(w, "entity_key is required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Operation) == "" {
		jsonError(w, "operation is required", http.StatusBadRequest)
		return
	}

	targetBranch := strings.TrimSpace(req.Branch)
	if targetBranch == "" {
		targetBranch = strings.TrimSpace(req.Ref)
	}
	if s.prSvc != nil && repoModel != nil && targetBranch != "" {
		rule, err := s.prSvc.GetBranchProtectionRule(r.Context(), repoModel.ID, targetBranch)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			slog.Error("check branch protection for entity edit", "error", err)
			jsonError(w, "internal error", http.StatusInternalServerError)
			return
		}
		if rule != nil && rule.Enabled && (rule.RequireApprovals || rule.RequireStatusChecks ||
			rule.RequireEntityOwnerApproval || rule.RequireLintPass ||
			rule.RequireNoNewDeadCode || rule.RequireSignedCommits) {
			jsonError(w, "direct entity edits are blocked on protected branch "+targetBranch+"; open a pull request", http.StatusForbidden)
			return
		}
	}

	result, err := s.codeIntelSvc.EntityEdit(r.Context(), owner, repo, req)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, result)
}
