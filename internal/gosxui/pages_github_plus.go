package gosxui

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

// ── Global Search (/search) ──────────────────────────────────────────────────

func (u *UI) pageSearch(ctx *server.Context) gosx.Node {
	r := ctx.Request
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	scope := nonEmpty(strings.TrimSpace(r.URL.Query().Get("scope")), "all")
	ql := strings.ToLower(q)

	type codeHit struct {
		Owner     string
		Repo      string
		Ref       string
		File      string
		Language  string
		Kind      string
		Name      string
		Signature string
		StartLine int
		Score     float32
	}

	var matchedRepos []models.Repository
	var allPublicRepos []models.Repository
	var matchedCode []codeHit
	var matchedPRs []struct {
		Owner string
		Repo  string
		PR    models.PullRequest
	}
	var matchedIssues []struct {
		Owner string
		Repo  string
		Issue models.Issue
	}
	var matchedGrammars []*service.GrammarRegistration

	const (
		maxSearchPRIssueRepos = 15
		maxSearchCodeRepos    = 8
	)
	var searchBounded bool

	if u.deps.DB != nil {
		if repos, err := u.deps.DB.ListPublicRepositoriesPage(r.Context(), "stars", 100, 0); err == nil {
			allPublicRepos = repos
			for i, repo := range repos {
				if ql == "" || strings.Contains(strings.ToLower(repo.OwnerName+"/"+repo.Name), ql) || strings.Contains(strings.ToLower(repo.Description), ql) {
					matchedRepos = append(matchedRepos, repo)
				}
				if i >= maxSearchPRIssueRepos {
					if ql != "" && (scope == "all" || scope == "prs" || scope == "issues") {
						searchBounded = true
					}
					continue
				}
				if ql != "" && (scope == "all" || scope == "prs") && u.deps.PRSvc != nil {
					if prs, err := u.deps.PRSvc.List(r.Context(), repo.ID, "", 1, 25); err == nil {
						for _, pr := range prs {
							if strings.Contains(strings.ToLower(pr.Title), ql) || strings.Contains(strings.ToLower(pr.Body), ql) {
								matchedPRs = append(matchedPRs, struct {
									Owner string
									Repo  string
									PR    models.PullRequest
								}{repo.OwnerName, repo.Name, pr})
							}
						}
					}
				}
				if ql != "" && (scope == "all" || scope == "issues") && u.deps.IssueSvc != nil {
					if issues, err := u.deps.IssueSvc.List(r.Context(), repo.ID, "", 1, 25); err == nil {
						for _, iss := range issues {
							if strings.Contains(strings.ToLower(iss.Title), ql) || strings.Contains(strings.ToLower(iss.Body), ql) {
								matchedIssues = append(matchedIssues, struct {
									Owner string
									Repo  string
									Issue models.Issue
								}{repo.OwnerName, repo.Name, iss})
							}
						}
					}
				}
			}
		}
	}

	// Cross-repository symbol + semantic code search (bounded concurrency + timeout).
	if ql != "" && (scope == "all" || scope == "code") && u.deps.CodeIntelSvc != nil && len(allPublicRepos) > 0 {
		searchRepos := allPublicRepos
		if len(searchRepos) > maxSearchCodeRepos {
			searchRepos = searchRepos[:maxSearchCodeRepos]
			searchBounded = true
		}
		searchCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		var (
			wg   sync.WaitGroup
			mu   sync.Mutex
			seen = make(map[string]int)
			sem  = make(chan struct{}, 4)
		)
		addHit := func(hit codeHit) {
			key := fmt.Sprintf("%s/%s:%s:%s:%d", hit.Owner, hit.Repo, hit.File, hit.Name, hit.StartLine)
			mu.Lock()
			if idx, ok := seen[key]; ok {
				if hit.Score > matchedCode[idx].Score {
					matchedCode[idx].Score = hit.Score
				}
				if matchedCode[idx].Language == "" && hit.Language != "" {
					matchedCode[idx].Language = hit.Language
				}
			} else {
				seen[key] = len(matchedCode)
				matchedCode = append(matchedCode, hit)
			}
			mu.Unlock()
		}

		// Fast path: persisted symbol/entity search across public repos.
		symQuery := q
		if !strings.ContainsAny(q, " :*?") {
			symQuery = "*" + q + "*"
		}
		for _, repo := range searchRepos {
			wg.Add(1)
			go func(rp models.Repository) {
				defer wg.Done()
				ref := nonEmpty(rp.DefaultBranch, "main")
				if syms, err := u.deps.CodeIntelSvc.SearchSymbols(searchCtx, rp.OwnerName, rp.Name, ref, symQuery); err == nil {
					for i, s := range syms {
						if i >= 6 {
							break
						}
						score := float32(0.85)
						if strings.EqualFold(s.Name, q) {
							score = 1.0
						} else if strings.Contains(strings.ToLower(s.Name), ql) {
							score = 0.92
						}
						addHit(codeHit{
							Owner:     rp.OwnerName,
							Repo:      rp.Name,
							Ref:       ref,
							File:      s.File,
							Kind:      s.Kind,
							Name:      s.Name,
							Signature: s.Signature,
							StartLine: s.StartLine,
							Score:     score,
						})
					}
				}
			}(repo)
		}

		// Semantic + hybrid search across public repos (respecting hosted quota policy).
		allowSemantic := true
		if u.deps.AllowSemanticSearch != nil {
			allowSemantic = u.deps.AllowSemanticSearch(ctx.Request)
		}
		if allowSemantic {
			for _, repo := range searchRepos {
				wg.Add(1)
				go func(rp models.Repository) {
					defer wg.Done()
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-searchCtx.Done():
						return
					}
					ref := nonEmpty(rp.DefaultBranch, "main")
					hits, err := u.deps.CodeIntelSvc.SemanticSearch(searchCtx, rp.OwnerName, rp.Name, ref, q, service.SemanticSearchOptions{Top: 4})
					if err != nil || len(hits) == 0 {
						return
					}
					for _, h := range hits {
						addHit(codeHit{
							Owner:     rp.OwnerName,
							Repo:      rp.Name,
							Ref:       ref,
							File:      h.File,
							Language:  h.Language,
							Kind:      h.Kind,
							Name:      h.Name,
							Signature: h.Signature,
							StartLine: h.StartLine,
							Score:     h.Score,
						})
					}
				}(repo)
			}
		}
		wg.Wait()
		sort.Slice(matchedCode, func(i, j int) bool {
			return matchedCode[i].Score > matchedCode[j].Score
		})
		if len(matchedCode) > 25 {
			matchedCode = matchedCode[:25]
		}
	}

	if u.deps.GrammarRegistry != nil && (scope == "all" || scope == "grammars") {
		for _, g := range u.deps.GrammarRegistry.ListAllRegistrations() {
			if g == nil {
				continue
			}
			if u.deps.CanReadRepo != nil {
				if _, ok := u.deps.CanReadRepo(r, g.Owner, g.Repo); !ok {
					continue
				}
			}
			if ql == "" || strings.Contains(strings.ToLower(g.Name), ql) || strings.Contains(strings.ToLower(strings.Join(g.FileExtensions, " ")), ql) || strings.Contains(strings.ToLower(g.Owner+"/"+g.Repo), ql) {
				matchedGrammars = append(matchedGrammars, g)
				if len(matchedGrammars) >= 40 {
					break
				}
			}
		}
	}

	scopeBtn := func(id, label string, count int) gosx.Node {
		cls := "btn btn-sm"
		if scope == id {
			cls = "btn btn-sm btn-primary"
		}
		href := "/search?scope=" + id
		if q != "" {
			href += "&q=" + url.QueryEscape(q)
		}
		return gosx.El("a", gosx.Attrs(gosx.Attr("href", href), gosx.Attr("class", cls)), gosx.Text(fmt.Sprintf("%s (%d)", label, count)))
	}

	var sections []gosx.Node
	if (scope == "all" || scope == "code") && len(matchedCode) > 0 {
		var rows []gosx.Node
		for _, hit := range matchedCode {
			lineSuffix := ""
			if hit.StartLine > 0 {
				lineSuffix = fmt.Sprintf("#L%d", hit.StartLine)
			}
			href := fmt.Sprintf("/%s/%s/code/%s?ref=%s%s", hit.Owner, hit.Repo, hit.File, url.QueryEscape(hit.Ref), lineSuffix)
			displayName := nonEmpty(hit.Name, path.Base(hit.File))
			loc := fmt.Sprintf("%s/%s · %s", hit.Owner, hit.Repo, hit.File)
			if hit.StartLine > 0 {
				loc += fmt.Sprintf(":%d", hit.StartLine)
			}
			var sigNode gosx.Node = gosx.Text("")
			if strings.TrimSpace(hit.Signature) != "" {
				sig := strings.TrimSpace(hit.Signature)
				if len(sig) > 120 {
					sig = sig[:117] + "..."
				}
				sigNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.76rem;color:var(--fg-secondary);margin-top:0.2rem;overflow:hidden;text-overflow:ellipsis;white-space:nowrap")), gosx.Text(sig))
			}
			rows = append(rows, gosx.El("tr",
				gosx.El("td",
					gosx.El("a", gosx.Attrs(gosx.Attr("href", href), gosx.Attr("class", "mono"), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(displayName)),
					sigNode,
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.75rem;color:var(--muted-fg);margin-top:0.2rem")), gosx.Text(loc)),
				),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(nonEmpty(hit.Kind, "symbol")))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(nonEmpty(hit.Language, "code")))),
			))
		}
		sections = append(sections, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Code & Symbols (%d)", len(matchedCode)))),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success")), gosx.Text("Semantic + Keyword")),
			),
			gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...))),
		))
	}

	if (scope == "all" || scope == "repos") && len(matchedRepos) > 0 {
		var rows []gosx.Node
		for _, repo := range matchedRepos {
			rows = append(rows, gosx.El("tr",
				gosx.El("td",
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+repo.OwnerName+"/"+repo.Name), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(repo.OwnerName+"/"+repo.Name)),
					gosx.El("div", gosx.Attrs(gosx.Attr("style", "font-size:0.8rem;color:var(--muted-fg);margin-top:0.2rem")), gosx.Text(nonEmpty(repo.Description, "Git & Graft repository."))),
				),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(fmt.Sprintf("★ %d", repo.StarCount)))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(nonEmpty(repo.DefaultBranch, "main")))),
			))
		}
		sections = append(sections, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Repositories (%d)", len(matchedRepos))))),
			gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...))),
		))
	}

	if (scope == "all" || scope == "prs") && len(matchedPRs) > 0 {
		var rows []gosx.Node
		for _, item := range matchedPRs {
			rows = append(rows, gosx.El("tr",
				gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("/%s/%s/pulls/%d", item.Owner, item.Repo, item.PR.Number)), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(fmt.Sprintf("%s/%s #%d · %s", item.Owner, item.Repo, item.PR.Number, item.PR.Title)))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success")), gosx.Text(item.PR.State))),
			))
		}
		sections = append(sections, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Pull Requests (%d)", len(matchedPRs))))),
			gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...))),
		))
	}

	if (scope == "all" || scope == "issues") && len(matchedIssues) > 0 {
		var rows []gosx.Node
		for _, item := range matchedIssues {
			rows = append(rows, gosx.El("tr",
				gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("/%s/%s/issues/%d", item.Owner, item.Repo, item.Issue.Number)), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(fmt.Sprintf("%s/%s #%d · %s", item.Owner, item.Repo, item.Issue.Number, item.Issue.Title)))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(item.Issue.State))),
			))
		}
		sections = append(sections, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Issues (%d)", len(matchedIssues))))),
			gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...))),
		))
	}

	if (scope == "all" || scope == "grammars") && len(matchedGrammars) > 0 {
		var rows []gosx.Node
		for _, g := range matchedGrammars {
			rows = append(rows, gosx.El("tr",
				gosx.El("td", gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(g.Name))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(strings.Join(g.FileExtensions, ", ")))),
				gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+g.Owner+"/"+g.Repo), gosx.Attr("class", "badge badge-bespoke")), gosx.Text(g.Owner+"/"+g.Repo))),
			))
		}
		sections = append(sections, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Grammars & Languages (%d)", len(matchedGrammars)))),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/languages"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Open Playground")),
			),
			gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...))),
		))
	}

	if searchBounded {
		sections = append(sections, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded"), gosx.Attr("style", "font-size:0.84rem;color:var(--muted-fg)")),
			gosx.Text(fmt.Sprintf("Showing results from the top %d public repositories (top %d for live code search). Open a specific repository for exhaustive code, PR, or issue search.", maxSearchPRIssueRepos, maxSearchCodeRepos)),
		))
	}

	if len(sections) == 0 {
		sections = append(sections, gsxEmptyState("No matches found", "Try searching for a function name, concept, repository, issue, pull request, or bespoke language extension.", "Explore Repositories", "/explore"))
	}

	totalCount := len(matchedCode) + len(matchedRepos) + len(matchedPRs) + len(matchedIssues) + len(matchedGrammars)
	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section stack")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.85rem;font-size:1.45rem")), gosx.Text("Global Search")),
			gosx.El("form", gosx.Attrs(gosx.Attr("method", "GET"), gosx.Attr("action", "/search"), gosx.Attr("class", "row")),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "scope"), gosx.Attr("value", scope))),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "search"), gosx.Attr("name", "q"), gosx.Attr("value", q), gosx.Attr("placeholder", "Search code, symbols, repositories, PRs, issues, or grammars..."), gosx.Attr("class", "input"), gosx.Attr("style", "flex:1;min-width:240px"))),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Search")),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-top:0.85rem")),
				scopeBtn("all", "All", totalCount),
				scopeBtn("code", "Code & Symbols", len(matchedCode)),
				scopeBtn("repos", "Repositories", len(matchedRepos)),
				scopeBtn("prs", "Pull Requests", len(matchedPRs)),
				scopeBtn("issues", "Issues", len(matchedIssues)),
				scopeBtn("grammars", "Grammars", len(matchedGrammars)),
			),
		),
		gosx.Fragment(sections...),
	)
	return u.renderPage(ctx, pageOpts{Title: "Search · " + nonEmpty(q, "All")}, body)
}

// ── Raw File Download (/{owner}/{repo}/raw/{ref}/{path...}) ──────────────────

func (u *UI) serveRawFile(w http.ResponseWriter, r *http.Request, owner, repoName, ref, filePath string) {
	if u.deps.CanReadRepo == nil || u.deps.BrowseSvc == nil {
		http.NotFound(w, r)
		return
	}
	if _, ok := u.deps.CanReadRepo(r, owner, repoName); !ok {
		http.NotFound(w, r)
		return
	}
	blob, err := u.deps.BrowseSvc.GetBlob(r.Context(), owner, repoName, ref, filePath)
	if err != nil || blob == nil {
		http.NotFound(w, r)
		return
	}
	ct := http.DetectContentType(blob.Data)
	if strings.HasPrefix(ct, "text/html") {
		ct = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", path.Base(filePath)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=60")
	_, _ = w.Write(blob.Data)
}

// ── Create New File (/{owner}/{repo}/new/{dir...}) ───────────────────────────

func (u *UI) pageRepoNewFile(ctx *server.Context, owner, repoName, dirPrefix string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	ref := nonEmpty(strings.TrimSpace(r.URL.Query().Get("ref")), nonEmpty(repo.DefaultBranch, "main"))
	dirPrefix = strings.Trim(dirPrefix, "/")
	defaultPath := "new_file.go"
	if dirPrefix != "" {
		defaultPath = dirPrefix + "/new_file.go"
	}
	base := "/" + owner + "/" + repoName

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "code"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("h1", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Create New File")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text("branch: "+ref)),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-editor-highlight", "1"), gosx.Attr("data-owner", owner), gosx.Attr("data-repo", repoName)), gosx.Text("Preview Bespoke Highlight")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"?ref="+ref), gosx.Attr("class", "btn btn-sm")), gosx.Text("Cancel")),
					),
				),
				gosx.El("form", gosx.Attrs(
					gosx.Attr("class", "card-padded"),
					gosx.Attr("data-orchard-form", "file-commit"),
					gosx.Attr("data-action-mode", "create"),
					gosx.Attr("data-live-editor", "1"),
					gosx.Attr("data-owner", owner),
					gosx.Attr("data-repo", repoName),
					gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/commits", owner, repoName)),
					gosx.Attr("data-redirect-base", base+"/code/"),
					gosx.Attr("data-ref", ref),
				),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:1rem"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("File Path")),
							gosx.El("input", gosx.Attrs(gosx.Attr("id", "editor-path-input"), gosx.Attr("type", "text"), gosx.Attr("name", "path"), gosx.Attr("required", "true"), gosx.Attr("value", defaultPath), gosx.Attr("class", "input mono"))),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Target Branch")),
							gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "branch"), gosx.Attr("required", "true"), gosx.Attr("value", ref), gosx.Attr("class", "input mono"))),
						),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("File Content")),
							gosx.El("textarea", gosx.Attrs(gosx.Attr("id", "editor-source-input"), gosx.Attr("name", "content"), gosx.Attr("class", "textarea mono"), gosx.Attr("rows", "20"), gosx.Attr("placeholder", "Write code in any of 206+ built-in or bespoke repo grammars..."))),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Live Syntax Highlight Preview")),
							gosx.El("pre", gosx.Attrs(gosx.Attr("id", "editor-highlight-preview"), gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0;padding:0.9rem;min-height:380px;max-height:480px;overflow:auto;background:var(--code-bg);border:1px solid var(--border);border-radius:8px;font-size:0.81rem")), gosx.Text("Click 'Preview Bespoke Highlight' to test syntax highlighting.")),
						),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "message"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "Create "+defaultPath), gosx.Attr("class", "input"), gosx.Attr("style", "flex:1"))),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Commit New File")),
					),
				),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "New File · " + owner + "/" + repoName}, body)
}

// ── Entity Blame & Cross-Move Lineage (/{owner}/{repo}/blame/{path...}) ──────

func (u *UI) pageRepoBlame(ctx *server.Context, owner, repoName, filePath string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	ref := nonEmpty(strings.TrimSpace(r.URL.Query().Get("ref")), nonEmpty(repo.DefaultBranch, "main"))
	filePath = strings.Trim(filePath, "/")
	base := "/" + owner + "/" + repoName

	blob, err := u.deps.BrowseSvc.GetBlob(r.Context(), owner, repoName, ref, filePath)
	if err != nil || blob == nil {
		return u.renderNotFound(ctx, "File "+filePath+" not found on "+ref)
	}

	var hl service.HighlightResult
	if u.deps.HighlightSvc != nil {
		hl = u.deps.HighlightSvc.HighlightInRepo(r.Context(), owner, repoName, ref, filePath, blob.Data)
	}
	linesHTML := splitHighlightedLines(blob.Data, hl.Highlights)
	rawLines := splitRawLines(blob.Data)
	if len(linesHTML) != len(rawLines) {
		linesHTML = escapeLines(rawLines)
	}

	var entities []service.EntityInfo
	if u.deps.DiffSvc != nil {
		if el, err := u.deps.DiffSvc.ExtractEntities(r.Context(), owner, repoName, ref, filePath); err == nil && el != nil {
			entities = el.Entities
		}
	}

	// Filter out interstitial fillers before concurrent blame/lineage resolution.
	var realEntities []service.EntityInfo
	for _, ent := range entities {
		if strings.EqualFold(ent.Kind, "interstitial") || strings.HasPrefix(strings.ToLower(ent.Key), "between:") {
			continue
		}
		realEntities = append(realEntities, ent)
	}

	type blameBundle struct {
		blame   *service.EntityBlameInfo
		history []service.EntityHistoryHit
	}
	bundles := make([]blameBundle, len(realEntities))
	if u.deps.DiffSvc != nil && len(realEntities) > 0 {
		workers := min(len(realEntities), 6)
		jobs := make(chan int, len(realEntities))
		for i := range realEntities {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for i := range jobs {
					ent := realEntities[i]
					bl, _ := u.deps.DiffSvc.EntityBlame(r.Context(), owner, repoName, ref, filePath, ent.Key, 30)
					hist, _ := u.deps.DiffSvc.EntityHistory(r.Context(), owner, repoName, ref, "", ent.Name, ent.BodyHash, 8, 0)
					bundles[i] = blameBundle{blame: bl, history: hist}
				}
			}()
		}
		wg.Wait()
	}

	var blameRows []gosx.Node
	for i, ent := range realEntities {
		blame := bundles[i].blame
		history := bundles[i].history
		start := max(1, ent.StartLine)
		end := min(len(linesHTML), max(start, ent.EndLine))
		var snippet strings.Builder
		snippet.WriteString(`<table class="code-table"><tbody>`)
		for ln := start; ln <= end && ln <= len(linesHTML); ln++ {
			fmt.Fprintf(&snippet, `<tr><td class="code-ln">%d</td><td class="code-src">%s</td></tr>`, ln, linesHTML[ln-1])
		}
		snippet.WriteString(`</tbody></table>`)

		authorText := "Unknown author"
		msgText := "Indexed at " + ref
		hashNode := gosx.Text("")
		timeText := ""
		if blame != nil {
			authorText = nonEmpty(blame.Author, authorText)
			msgText = strings.Split(strings.TrimSpace(blame.Message), "\n")[0]
			if blame.CommitHash != "" {
				hashNode = gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/commits/"+blame.CommitHash), gosx.Attr("class", "badge mono")), gosx.Text(shortHash(blame.CommitHash)))
			}
			if blame.Timestamp > 0 {
				timeText = relativeTime(time.Unix(blame.Timestamp, 0))
			}
		}

		var moveBadge gosx.Node
		if len(history) > 1 {
			moveBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke"), gosx.Attr("style", "margin-top:0.35rem")), gosx.Text(fmt.Sprintf("Lineage: %d revisions", len(history))))
		}

		blameRows = append(blameRows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "blame-row")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "blame-meta")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "entity-badge entity-"+strings.ToLower(ent.Kind))), gosx.Text(shortEntityKind(ent.Kind))),
					gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.8rem")), gosx.Text(ent.Name)),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("style", "margin-top:0.35rem;font-weight:500")), gosx.Text(authorText)),
				gosx.El("div", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg);margin-top:0.15rem")), gosx.Text(msgText)),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-top:0.4rem")),
					hashNode,
					gosx.El("span", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg);font-size:0.72rem")), gosx.Text(timeText)),
				),
				moveBadge,
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "blame-code")), gosx.RawHTML(snippet.String())),
		))
	}

	if len(blameRows) == 0 {
		blameRows = append(blameRows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg);margin:0 0 0.75rem")), gosx.Text("No AST entities extracted for this file; showing syntax-highlighted source.")),
			renderCodeTable(blob.Data, hl.Highlights),
		))
	}

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "code"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("h1", gosx.Attrs(gosx.Attr("class", "card-title mono")), gosx.Text("Entity Blame · "+filePath)),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text("AST + Cross-Move Lineage")),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/code/"+filePath+"?ref="+ref), gosx.Attr("class", "btn btn-sm")), gosx.Text("Source View")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/raw/"+ref+"/"+filePath), gosx.Attr("class", "btn btn-sm")), gosx.Text("Raw")),
					),
				),
				gosx.Fragment(blameRows...),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Entity Blame · " + filePath + " · " + owner + "/" + repoName}, body)
}

// ── Branches Management (/{owner}/{repo}/branches) ───────────────────────────

func (u *UI) pageRepoBranches(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	branches, _ := u.deps.BrowseSvc.ListBranches(r.Context(), owner, repoName)
	sort.Strings(branches)
	defaultBranch := nonEmpty(repo.DefaultBranch, "main")
	base := "/" + owner + "/" + repoName
	canWrite := u.deps.CanWriteRepo != nil && u.deps.CanWriteRepo(r, owner, repoName)

	heads := make([]*service.CommitInfo, len(branches))
	if len(branches) > 0 {
		workers := min(len(branches), 6)
		jobs := make(chan int, len(branches))
		for i := range branches {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for i := range jobs {
					if commits, err := u.deps.BrowseSvc.ListCommits(r.Context(), owner, repoName, branches[i], 1, 0); err == nil && len(commits) > 0 {
						c := commits[0]
						heads[i] = &c
					}
				}
			}()
		}
		wg.Wait()
	}

	var rows []gosx.Node
	for i, b := range branches {
		headInfo := heads[i]
		var defaultBadge gosx.Node
		if b == defaultBranch {
			defaultBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text("default"))
		}
		var sigBadge gosx.Node
		headMsg := ""
		headHash := ""
		if headInfo != nil {
			headMsg = strings.Split(strings.TrimSpace(headInfo.Message), "\n")[0]
			headHash = headInfo.Hash
			sigBadge = renderCommitSigBadge(*headInfo)
		}
		rows = append(rows, gosx.El("tr",
			gosx.El("td",
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"?ref="+b), gosx.Attr("class", "mono"), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(b)),
					defaultBadge,
				),
			),
			gosx.El("td",
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					func() gosx.Node {
						if headHash == "" {
							return gosx.Text("—")
						}
						return gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/commits/"+headHash), gosx.Attr("class", "badge mono")), gosx.Text(shortHash(headHash)))
					}(),
					sigBadge,
					gosx.El("span", gosx.Attrs(gosx.Attr("style", "font-size:0.82rem;color:var(--muted-fg)")), gosx.Text(headMsg)),
				),
			),
			gosx.El("td",
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("%s/compare?base=%s&head=%s", base, defaultBranch, b)), gosx.Attr("class", "btn btn-sm")), gosx.Text("Compare")),
					func() gosx.Node {
						if b == defaultBranch {
							return gosx.Text("")
						}
						return gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/pulls/new"), gosx.Attr("class", "btn btn-sm btn-primary")), gosx.Text("Open PR"))
					}(),
				),
			),
		))
	}

	var createForm gosx.Node
	if canWrite {
		createForm = gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("h3", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.75rem;font-size:0.98rem")), gosx.Text("Create New Branch")),
			gosx.El("form", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/branches", owner, repoName)), gosx.Attr("data-redirect", "reload")),
				gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;width:100%"))),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "name"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "feat/new-branch"), gosx.Attr("class", "input mono"), gosx.Attr("style", "flex:1;min-width:180px"))),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "source_ref"), gosx.Attr("required", "true"), gosx.Attr("value", defaultBranch), gosx.Attr("placeholder", "source ref"), gosx.Attr("class", "input mono"), gosx.Attr("style", "width:180px"))),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Create Branch")),
			),
		)
	}

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "code"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			createForm,
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h1", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Branches (%d)", len(branches)))),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/settings#branch-protection"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Branch Protection Rules")),
				),
				func() gosx.Node {
					if len(rows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")), gosx.Text("No branches yet."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
						gosx.El("thead", gosx.El("tr", gosx.El("th", gosx.Text("Branch")), gosx.El("th", gosx.Text("Latest Commit")), gosx.El("th", gosx.Text("Actions")))),
						gosx.El("tbody", gosx.Fragment(rows...)),
					)
				}(),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Branches · " + owner + "/" + repoName}, body)
}

// ── Workflow Run Detail & Terminal Log Viewer (/actions/runs/{runId}) ────────

func (u *UI) pageRepoActionRunDetail(ctx *server.Context, owner, repoName string, runID int64) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	detail, err := u.deps.PRSvc.GetWorkflowRunDetail(r.Context(), repo.ID, runID)
	if err != nil || detail == nil {
		return u.renderNotFound(ctx, fmt.Sprintf("Workflow run #%d not found", runID))
	}
	base := "/" + owner + "/" + repoName
	statusCls := "badge"
	switch strings.ToLower(nonEmpty(detail.Conclusion, detail.Status)) {
	case "success", "passed", "completed":
		statusCls = "badge badge-success"
	case "failure", "failed", "error":
		statusCls = "badge badge-danger"
	case "queued", "in_progress", "running":
		statusCls = "badge badge-warning"
	}

	var artRows []gosx.Node
	for _, a := range detail.Artifacts {
		artRows = append(artRows, gosx.El("tr",
			gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("/api/v1/repos/%s/%s/actions/runs/%d/artifacts/%d", owner, repoName, detail.ID, a.ID)), gosx.Attr("class", "mono"), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text(a.Name))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(formatBytes(a.Size)))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.74rem;color:var(--muted-fg)")), gosx.Text(shortHash(a.SHA256)))),
		))
	}

	logContent := detail.LogText
	if strings.TrimSpace(logContent) == "" {
		logContent = "[orchard-runner] Run queued or no log output streamed yet."
	}

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "actions"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
					gosx.El("div",
						gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.3rem")), gosx.Text(fmt.Sprintf("%s · Run #%d", detail.WorkflowName, detail.RunNumber))),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-top:0.5rem")),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", statusCls)), gosx.Text(strings.ToUpper(nonEmpty(detail.Conclusion, detail.Status)))),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text("ref: "+nonEmpty(detail.Ref, "main"))),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text("trigger: "+nonEmpty(detail.Trigger, "push"))),
							gosx.El("span", gosx.Attrs(gosx.Attr("style", "font-size:0.8rem;color:var(--muted-fg)")), gosx.Text(relativeTime(detail.CreatedAt))),
						),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/actions/runs/%d/rerun", owner, repoName, detail.ID)), gosx.Attr("data-redirect", base+"/actions")),
							gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Re-run Workflow")),
						),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/actions"), gosx.Attr("class", "btn btn-sm")), gosx.Text("All Runs")),
					),
				),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Execution Log")),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-copy", logContent)), gosx.Text("Copy Log")),
				),
				gosx.El("pre", gosx.Attrs(gosx.Attr("class", "log-viewer")), gosx.Text(logContent)),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Build Artifacts (%d)", len(detail.Artifacts)))),
				),
				func() gosx.Node {
					if len(artRows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg);font-size:0.86rem")), gosx.Text("No artifacts uploaded for this run."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
						gosx.El("thead", gosx.El("tr", gosx.El("th", gosx.Text("Artifact")), gosx.El("th", gosx.Text("Size")), gosx.El("th", gosx.Text("SHA-256")))),
						gosx.El("tbody", gosx.Fragment(artRows...)),
					)
				}(),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: fmt.Sprintf("Run #%d · %s/%s", detail.RunNumber, owner, repoName)}, body)
}

// ── Real Organizations Pages (/orgs/{org} & /orgs/{org}/settings) ────────────

func (u *UI) pageOrgProfile(ctx *server.Context, orgName string, settingsMode bool) gosx.Node {
	if u.deps.DB == nil {
		return u.renderNotFound(ctx, "Organization "+orgName+" not found")
	}
	org, err := u.deps.DB.GetOrg(ctx.Request.Context(), orgName)
	if err != nil || org == nil {
		// Fall back cleanly to user profile if no org matches.
		return u.pageOwnerProfile(ctx, orgName)
	}
	members, _ := u.deps.DB.ListOrgMembers(ctx.Request.Context(), org.ID)
	teams, _ := u.deps.DB.ListOrgTeams(ctx.Request.Context(), org.ID)
	repos, _ := u.deps.DB.ListOrgRepositories(ctx.Request.Context(), org.ID)

	var repoRows []gosx.Node
	for _, repo := range repos {
		if repo.IsPrivate {
			if _, ok := u.deps.CanReadRepo(ctx.Request, org.Name, repo.Name); !ok {
				continue
			}
		}
		repoRows = append(repoRows, gosx.El("tr",
			gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+org.Name+"/"+repo.Name), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(org.Name+"/"+repo.Name))),
			gosx.El("td", gosx.Text(nonEmpty(repo.Description, "—"))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(nonEmpty(repo.DefaultBranch, "main")))),
		))
	}

	var memberRows []gosx.Node
	for _, m := range members {
		uname := nonEmpty(m.Username, fmt.Sprintf("user-%d", m.UserID))
		memberRows = append(memberRows, gosx.El("tr",
			gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+uname), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text("@"+uname))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(m.Role))),
		))
	}

	var teamRows []gosx.Node
	for _, t := range teams {
		teamRows = append(teamRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Text(t.Name)), gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "margin-left:0.5rem;font-size:0.75rem;color:var(--muted-fg)")), gosx.Text("@"+t.Slug))),
			gosx.El("td", gosx.Text(nonEmpty(t.Description, "—"))),
		))
	}

	var mgmtSection gosx.Node
	if settingsMode {
		mgmtSection = gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("h3", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.75rem;font-size:0.98rem")), gosx.Text("Add Organization Member")),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", "/api/v1/orgs/"+org.Name+"/members"), gosx.Attr("data-redirect", "reload")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.75rem"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Username")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "username"), gosx.Attr("required", "true"), gosx.Attr("class", "input"))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Role")),
						gosx.El("select", gosx.Attrs(gosx.Attr("name", "role"), gosx.Attr("class", "select")),
							optionNode("member", "Member", true),
							optionNode("owner", "Owner", false),
						),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Add Member")),
				),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("h3", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.75rem;font-size:0.98rem")), gosx.Text("Create Team")),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", "/api/v1/orgs/"+org.Name+"/teams"), gosx.Attr("data-redirect", "reload")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.75rem"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Team Name")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "name"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "Core Infrastructure"), gosx.Attr("class", "input"))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Description")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "description"), gosx.Attr("class", "input"))),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Create Team")),
				),
			),
		)
	}

	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section stack")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
				gosx.El("div",
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.55rem")), gosx.Text(nonEmpty(org.DisplayName, org.Name))),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text("Organization")),
					),
					gosx.El("p", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0.35rem 0 0;color:var(--muted-fg);font-size:0.84rem")), gosx.Text("@"+org.Name)),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/orgs/"+org.Name), gosx.Attr("class", "btn btn-sm")), gosx.Text("Overview")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/orgs/"+org.Name+"/settings"), gosx.Attr("class", "btn btn-sm btn-primary")), gosx.Text("Org Settings")),
				),
			),
		),
		mgmtSection,
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Repositories (%d)", len(repoRows))))),
			func() gosx.Node {
				if len(repoRows) == 0 {
					return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg)")), gosx.Text("No repositories in this organization yet."))
				}
				return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(repoRows...)))
			}(),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Members (%d)", len(members))))),
				gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(memberRows...))),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Teams (%d)", len(teams))))),
				func() gosx.Node {
					if len(teamRows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg)")), gosx.Text("No teams configured yet."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(teamRows...)))
				}(),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: nonEmpty(org.DisplayName, org.Name) + " · Organization"}, body)
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func parsePositiveInt64(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0
}

// renderCommitSigBadge returns a crisp PQC (FIPS 204 ML-DSA-65) or SSH Verified badge.
func renderCommitSigBadge(c service.CommitInfo) gosx.Node {
	if !c.Verified {
		return gosx.Text("")
	}
	if c.QuantumResistant {
		title := "Post-Quantum Verified (FIPS 204 Hybrid Ed25519 + ML-DSA-65)"
		if c.Signer != "" {
			title += " · signed by @" + c.Signer
		}
		return gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-pqc"), gosx.Attr("title", title)), iconShield(), gosx.Text("PQC · ML-DSA-65"))
	}
	title := "SSH Signature Verified"
	if c.Signer != "" {
		title += " · signed by @" + c.Signer
	}
	return gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success"), gosx.Attr("title", title)), iconShield(), gosx.Text("Verified"))
}
