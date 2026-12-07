package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/service"
)

// GET /api/v1/repos/{owner}/{repo}/tags
func (s *Server) handleListTags(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")

	tags, err := s.browseSvc.ListTags(r.Context(), owner, repo)
	if err != nil {
		slog.Error("list tags", "error", err)
		jsonError(w, "not found", http.StatusNotFound)
		return
	}
	if tags == nil {
		tags = []service.TagInfo{}
	}
	jsonResponse(w, http.StatusOK, tags)
}

// GET /api/v1/repos/{owner}/{repo}/branches
func (s *Server) handleListBranches(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")

	branches, err := s.browseSvc.ListBranches(r.Context(), owner, repo)
	if err != nil {
		slog.Error("list branches", "error", err)
		jsonError(w, "not found", http.StatusNotFound)
		return
	}
	if branches == nil {
		branches = []string{}
	}
	jsonResponse(w, http.StatusOK, branches)
}

// GET /api/v1/repos/{owner}/{repo}/tree/{ref}/{path...}
func (s *Server) handleListTree(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	dirPath := r.PathValue("path")

	entries, err := s.browseSvc.ListTree(r.Context(), owner, repo, ref, dirPath)
	if err != nil {
		slog.Error("list tree", "error", err)
		jsonError(w, "not found", http.StatusNotFound)
		return
	}

	// Include the head commit info for the resolved ref
	var headCommit *service.CommitInfo
	commits, commitErr := s.browseSvc.ListCommits(r.Context(), owner, repo, ref, 1, 0)
	if commitErr == nil && len(commits) > 0 {
		headCommit = &commits[0]
	}

	jsonResponse(w, http.StatusOK, struct {
		Entries    []service.TreeEntry `json:"entries"`
		HeadCommit *service.CommitInfo `json:"head_commit,omitempty"`
	}{
		Entries:    entries,
		HeadCommit: headCommit,
	})
}

// GET /api/v1/repos/{owner}/{repo}/blob/{ref}/{path...}
func (s *Server) handleGetBlob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	filePath := r.PathValue("path")

	blob, err := s.browseSvc.GetBlob(r.Context(), owner, repo, ref, filePath)
	if err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "not found") {
			slog.Error("get blob", "error", err)
		}
		jsonError(w, "not found", http.StatusNotFound)
		return
	}
	jsonResponse(w, http.StatusOK, blob)
}

// POST /api/v1/highlight
func (s *Server) handleHighlightSnippet(w http.ResponseWriter, r *http.Request) {
	if s.highlightSvc == nil {
		jsonResponse(w, http.StatusOK, service.HighlightResult{})
		return
	}

	var req struct {
		Filename string `json:"filename"`
		Source   string `json:"source"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON body", http.StatusBadRequest)
		return
	}

	result := s.highlightSvc.Highlight(req.Filename, []byte(req.Source))
	jsonResponse(w, http.StatusOK, result)
}

// POST /api/v1/highlight/batch
func (s *Server) handleHighlightBatch(w http.ResponseWriter, r *http.Request) {
	if s.highlightSvc == nil {
		jsonResponse(w, http.StatusOK, []service.HighlightResult{})
		return
	}

	var req struct {
		Items []struct {
			Filename string `json:"filename"`
			Source   string `json:"source"`
		} `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON body", http.StatusBadRequest)
		return
	}

	const maxBatchSize = 20
	if len(req.Items) > maxBatchSize {
		jsonError(w, "batch size exceeds limit of 20", http.StatusBadRequest)
		return
	}

	results := make([]service.HighlightResult, len(req.Items))
	for i, item := range req.Items {
		results[i] = s.highlightSvc.Highlight(item.Filename, []byte(item.Source))
	}
	jsonResponse(w, http.StatusOK, results)
}

// GET /api/v1/repos/{owner}/{repo}/commits/{ref}
func (s *Server) handleListCommits(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")

	page, perPage := parsePagination(r, 30, 200)
	if n, ok := parseOptionalQueryPositiveInt(w, r, "limit", "limit", perPage); !ok {
		return
	} else {
		perPage = n
	}
	offset := (page - 1) * perPage

	commits, err := s.browseSvc.ListCommits(r.Context(), owner, repo, ref, perPage, offset)
	if err != nil {
		slog.Error("list commits", "error", err)
		jsonError(w, "not found", http.StatusNotFound)
		return
	}
	if commits == nil {
		commits = []service.CommitInfo{}
	}
	jsonResponse(w, http.StatusOK, commits)
}

// GET /api/v1/repos/{owner}/{repo}/commit/{hash}
func (s *Server) handleGetCommit(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	hash := r.PathValue("hash")

	commit, err := s.browseSvc.GetCommit(r.Context(), owner, repo, hash)
	if err != nil {
		slog.Error("get commit", "error", err)
		jsonError(w, "not found", http.StatusNotFound)
		return
	}
	jsonResponse(w, http.StatusOK, commit)
}

// GET /api/v1/repos/{owner}/{repo}/grammar-status
func (s *Server) handleGrammarStatus(w http.ResponseWriter, r *http.Request) {
	repoModel, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	regs := s.grammarRegistry.GetRegistrations(owner, repo)
	if len(regs) == 0 {
		ref := repoModel.DefaultBranch
		if ref == "" {
			ref = "main"
		}
		scanCtx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		s.grammarRegistry.ScanRepo(scanCtx, owner, repo, ref)
		regs = s.grammarRegistry.GetRegistrations(owner, repo)
	}
	if len(regs) == 0 {
		jsonResponse(w, http.StatusNotFound, map[string]any{
			"status":   "no_grammar",
			"grammars": []any{},
		})
		return
	}
	primary := s.grammarRegistry.GetRegistration(owner, repo)
	jsonResponse(w, http.StatusOK, map[string]any{
		"owner":                primary.Owner,
		"repo":                 primary.Repo,
		"name":                 primary.Name,
		"file_extensions":      primary.FileExtensions,
		"aliases":              primary.Aliases,
		"valid":                primary.Valid,
		"error":                primary.Error,
		"source_path":          primary.SourcePath,
		"source_kind":          primary.SourceKind,
		"highlight_path":       primary.HighlightPath,
		"auto_generated_query": primary.AutoGeneratedQuery,
		"repo_scoped_only":     primary.RepoScopedOnly,
		"extends":              primary.Extends,
		"warnings":             primary.Warnings,
		"content_hash":         primary.ContentHash,
		"grammars":             regs,
	})
}

// GET /api/v1/repos/{owner}/{repo}/entities/{ref}/{path...}
func (s *Server) handleListEntities(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	filePath := r.PathValue("path")

	entities, err := s.diffSvc.ExtractEntities(r.Context(), owner, repo, ref, filePath)
	if err != nil {
		slog.Error("extract entities", "error", err)
		jsonError(w, "not found", http.StatusNotFound)
		return
	}
	jsonResponse(w, http.StatusOK, entities)
}

// GET /api/v1/repos/{owner}/{repo}/entity-history/{ref}?stable_id=...&name=...&body_hash=...
func (s *Server) handleEntityHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	stableID := strings.TrimSpace(r.URL.Query().Get("stable_id"))
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	bodyHash := strings.TrimSpace(r.URL.Query().Get("body_hash"))

	page, perPage := parsePagination(r, 50, 200)
	if n, ok := parseOptionalQueryPositiveInt(w, r, "limit", "limit", perPage); !ok {
		return
	} else {
		perPage = n
	}
	offset := (page - 1) * perPage
	hits, err := s.diffSvc.EntityHistory(r.Context(), owner, repo, ref, stableID, name, bodyHash, perPage, offset)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	if hits == nil {
		hits = []service.EntityHistoryHit{}
	}
	jsonResponse(w, http.StatusOK, hits)
}

// GET /api/v1/repos/{owner}/{repo}/entity-log/{ref}?key=...&path=...&limit=...
func (s *Server) handleEntityLog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	limit, ok := parseOptionalQueryPositiveInt(w, r, "limit", "limit", 50)
	if !ok {
		return
	}
	if limit > 500 {
		limit = 500
	}
	if key == "" {
		jsonError(w, "key query is required", http.StatusBadRequest)
		return
	}

	hits, err := s.diffSvc.EntityLog(r.Context(), owner, repo, ref, path, key, limit)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, hits)
}

// GET /api/v1/repos/{owner}/{repo}/entity-blame/{ref}?key=...&path=...&limit=...
func (s *Server) handleEntityBlame(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := r.PathValue("ref")
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	limit, ok := parseOptionalQueryPositiveInt(w, r, "limit", "limit", 200)
	if !ok {
		return
	}
	if limit > 2000 {
		limit = 2000
	}
	if key == "" {
		jsonError(w, "key query is required", http.StatusBadRequest)
		return
	}

	blame, err := s.diffSvc.EntityBlame(r.Context(), owner, repo, ref, path, key, limit)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, blame)
}

// GET /api/v1/repos/{owner}/{repo}/diff/{spec}
// spec is "base...head" where base and head are refs or commit hashes
func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	spec := r.PathValue("spec")

	parts := strings.SplitN(spec, "...", 2)
	if len(parts) != 2 {
		jsonError(w, "diff spec must be base...head", http.StatusBadRequest)
		return
	}

	result, err := s.diffSvc.DiffRefs(r.Context(), owner, repo, parts[0], parts[1])
	if err != nil {
		slog.Error("diff refs", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, result)
}

// GET /api/v1/repos/{owner}/{repo}/semver/{spec}
// spec is "base...head" where base and head are refs or commit hashes.
func (s *Server) handleSemver(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeRepoRequest(w, r, false); !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	spec := r.PathValue("spec")

	parts := strings.SplitN(spec, "...", 2)
	if len(parts) != 2 {
		jsonError(w, "semver spec must be base...head", http.StatusBadRequest)
		return
	}

	result, err := s.diffSvc.RecommendSemver(r.Context(), owner, repo, parts[0], parts[1])
	if err != nil {
		slog.Error("recommend semver", "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, result)
}
