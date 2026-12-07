package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/orchard/internal/service"
)

type grammarListEntry struct {
	Name       string   `json:"name"`
	Extensions []string `json:"extensions"`
}

// GET /api/v1/grammars
func (s *Server) handleListGrammars(w http.ResponseWriter, r *http.Request) {
	all := grammars.AllLanguages()
	builtins := make([]grammarListEntry, 0, len(all))
	for _, entry := range all {
		builtins = append(builtins, grammarListEntry{
			Name:       entry.Name,
			Extensions: append([]string(nil), entry.Extensions...),
		})
	}
	sort.Slice(builtins, func(i, j int) bool {
		return builtins[i].Name < builtins[j].Name
	})

	var dynamic []*service.GrammarRegistration
	if s.grammarRegistry != nil {
		dynamic = s.grammarRegistry.ListAllRegistrations()
	}
	if dynamic == nil {
		dynamic = []*service.GrammarRegistration{}
	}

	jsonResponse(w, http.StatusOK, map[string]any{
		"builtin_count": len(builtins),
		"dynamic_count": len(dynamic),
		"dynamic":       dynamic,
		"builtins":      builtins,
	})
}

// POST /api/v1/repos/{owner}/{repo}/grammar-rescan
func (s *Server) handleGrammarRescan(w http.ResponseWriter, r *http.Request) {
	repoModel, ok := s.authorizeRepoRequest(w, r, true)
	if !ok {
		return
	}
	owner := r.PathValue("owner")
	repo := r.PathValue("repo")
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = repoModel.DefaultBranch
	}
	if ref == "" {
		ref = "main"
	}
	if s.grammarRegistry == nil {
		jsonResponse(w, http.StatusOK, map[string]any{"grammars": []any{}})
		return
	}
	s.grammarRegistry.InvalidateRepo(owner, repo)
	scanCtx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	s.grammarRegistry.ScanRepo(scanCtx, owner, repo, ref)
	regs := s.grammarRegistry.GetRegistrations(owner, repo)
	if regs == nil {
		regs = []*service.GrammarRegistration{}
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"owner":    owner,
		"repo":     repo,
		"ref":      ref,
		"count":    len(regs),
		"grammars": regs,
	})
}

// POST /api/v1/grammars/preview
func (s *Server) handlePreviewGrammar(w http.ResponseWriter, r *http.Request) {
	const maxPreviewBodyBytes = 256 << 10
	r.Body = http.MaxBytesReader(w, r.Body, maxPreviewBodyBytes)

	var req struct {
		Format     string `json:"format"`
		Grammar    string `json:"grammar"`
		Highlights string `json:"highlights"`
		Source     string `json:"source"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Grammar) == "" {
		jsonError(w, "grammar is required", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	res, err := service.PreviewBespokeGrammar(ctx, req.Format, req.Grammar, req.Highlights, req.Source)
	if err != nil {
		jsonError(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	jsonResponse(w, http.StatusOK, res)
}
