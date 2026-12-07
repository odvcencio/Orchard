package gosxui

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

// ── Pull Requests (List, New, Detail + PR Semantic Intelligence + Arbiter Gate) ──

func (u *UI) pageRepoPulls(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	state := nonEmpty(strings.TrimSpace(ctx.Request.URL.Query().Get("state")), "open")
	prs, _ := u.deps.PRSvc.List(ctx.Request.Context(), repo.ID, state, 1, 50)
	base := "/" + owner + "/" + repoName

	var rows []gosx.Node
	for _, pr := range prs {
		badgeCls := "badge badge-success"
		if pr.State == "merged" {
			badgeCls = "badge badge-primary"
		} else if pr.State == "closed" {
			badgeCls = "badge badge-danger"
		}
		rows = append(rows, gosx.El("tr",
			gosx.El("td",
				gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("%s/pulls/%d", base, pr.Number)), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(fmt.Sprintf("#%d  %s", pr.Number, pr.Title))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.74rem;color:var(--muted-fg);margin-top:0.2rem")), gosx.Text(pr.SourceBranch+" -> "+pr.TargetBranch)),
			),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", badgeCls)), gosx.Text(pr.State))),
			gosx.El("td", gosx.Text(relativeTime(pr.CreatedAt))),
		))
	}

	body := gosx.Fragment(
		u.renderRepoBanner(ctx.Request, repo, "pulls"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Pull Requests (%d)", len(prs)))),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/pulls?state=open"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Open")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/pulls?state=closed"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Closed")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/pulls?state=merged"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Merged")),
					),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/pulls/new"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("+ New Pull Request")),
				),
				func() gosx.Node {
					if len(rows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")), gsxEmptyState("No "+state+" pull requests", "Open a pull request to inspect entity diffs, blast radius, and duplicate warnings.", "New Pull Request", base+"/pulls/new"))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...)))
				}(),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Pull Requests · " + owner + "/" + repoName}, body)
}

func (u *UI) pageRepoNewPull(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	base := "/" + owner + "/" + repoName
	body := gosx.Fragment(
		u.renderRepoBanner(ctx.Request, repo, "pulls"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container-narrow spacer-top")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded"), gosx.Attr("style", "padding:1.75rem")),
				gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0 0 1rem;font-size:1.3rem")), gosx.Text("Open Pull Request")),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner, repoName)), gosx.Attr("data-redirect", base+"/pulls")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:1rem"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Source Branch")),
							gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "source_branch"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "feat/my-change"), gosx.Attr("class", "input mono"))),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Target Branch")),
							gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "target_branch"), gosx.Attr("required", "true"), gosx.Attr("value", nonEmpty(repo.DefaultBranch, "main")), gosx.Attr("class", "input mono"))),
						),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Title")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "title"), gosx.Attr("required", "true"), gosx.Attr("class", "input"))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Description (Markdown)")),
						gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "body"), gosx.Attr("class", "textarea"), gosx.Attr("rows", "5"))),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Create Pull Request")),
				),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "New Pull Request · " + owner + "/" + repoName}, body)
}

func (u *UI) pageRepoPullDetail(ctx *server.Context, owner, repoName string, number int) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	pr, err := u.deps.PRSvc.Get(r.Context(), repo.ID, number)
	if err != nil || pr == nil {
		return u.renderNotFound(ctx, fmt.Sprintf("Pull Request #%d not found", number))
	}

	reqCtx := r.Context()
	var (
		diffResp    *service.DiffResponse
		intelReport *service.PRIntelligenceReport
		previewResp *service.MergePreviewResponse
		comments    []models.PRComment
		reviews     []models.PRReview
		checks      []models.PRCheckRun
		gateAllowed bool
		gateReasons []string
		blobPaths   []string
	)
	var wg sync.WaitGroup
	wg.Add(7)
	go func() { defer wg.Done(); diffResp, _ = u.deps.PRSvc.Diff(reqCtx, owner, repoName, pr) }()
	go func() {
		defer wg.Done()
		intelReport, _ = u.deps.PRSvc.AnalyzePRIntelligence(reqCtx, owner, repoName, number)
	}()
	go func() { defer wg.Done(); previewResp, _ = u.deps.PRSvc.MergePreview(reqCtx, owner, repoName, pr) }()
	go func() { defer wg.Done(); comments, _ = u.deps.PRSvc.ListComments(reqCtx, pr.ID, 1, 50) }()
	go func() { defer wg.Done(); reviews, _ = u.deps.PRSvc.ListReviews(reqCtx, pr.ID, 1, 50) }()
	go func() { defer wg.Done(); checks, _ = u.deps.PRSvc.ListPRCheckRuns(reqCtx, pr.ID) }()
	go func() {
		defer wg.Done()
		if u.deps.EvaluateMergeGate != nil {
			gateAllowed, gateReasons, _ = u.deps.EvaluateMergeGate(reqCtx, repo, pr)
		}
		blobPaths = u.changedBlobPaths(reqCtx, owner, repoName, pr.TargetBranch, pr.SourceBranch, nil)
	}()
	wg.Wait()
	base := "/" + owner + "/" + repoName

	// Render PR Semantic Intelligence panel (Zero-Waterfall SSR!)
	intelPanel := renderPRIntelligencePanel(intelReport)

	// Render 3-way Diff Workbench (Entity Diff + Unified Line Diff + Split Line Diff)
	var diffFiles []service.FileDiffResponse
	if diffResp != nil {
		diffFiles = diffResp.Files
	}
	if len(diffFiles) > 0 {
		seen := make(map[string]struct{}, len(blobPaths)+len(diffFiles))
		for _, p := range blobPaths {
			seen[p] = struct{}{}
		}
		for _, f := range diffFiles {
			if _, ok := seen[f.Path]; !ok && f.Path != "" {
				blobPaths = append(blobPaths, f.Path)
				seen[f.Path] = struct{}{}
			}
		}
	}
	lineDiffs := u.buildFileLineDiffs(reqCtx, owner, repoName, pr.TargetBranch, pr.SourceBranch, blobPaths)
	diffWorkbench := renderDiffModesWidget("pr-diff-mode", diffFiles, lineDiffs)

	// Semver badge
	var semverBadge gosx.Node
	var semverRec *service.SemverRecommendation
	if diffResp != nil && diffResp.Semver != nil && diffResp.Semver.Bump != "" {
		semverRec = diffResp.Semver
	} else if u.deps.DiffSvc != nil {
		semverRec, _ = u.deps.DiffSvc.RecommendSemver(r.Context(), owner, repoName, pr.TargetBranch, pr.SourceBranch)
	}
	if semverRec != nil && semverRec.Bump != "" && semverRec.Bump != "none" {
		cls := "badge badge-primary"
		if semverRec.Bump == "major" {
			cls = "badge badge-danger"
		} else if semverRec.Bump == "minor" {
			cls = "badge badge-warning"
		}
		semverBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", cls)), gosx.Text("Semver: "+strings.ToUpper(semverRec.Bump)))
	}

	// Checks summary card
	var checksCard gosx.Node
	if len(checks) > 0 {
		var cRows []gosx.Node
		for _, chk := range checks {
			cCls := "badge"
			switch strings.ToLower(nonEmpty(chk.Conclusion, chk.Status)) {
			case "success", "passed":
				cCls = "badge badge-success"
			case "failure", "failed":
				cCls = "badge badge-danger"
			case "in_progress", "queued":
				cCls = "badge badge-warning"
			}
			cRows = append(cRows, gosx.El("tr",
				gosx.El("td", gosx.El("strong", gosx.Text(chk.Name))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", cCls)), gosx.Text(nonEmpty(chk.Conclusion, chk.Status)))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.76rem;color:var(--muted-fg)")), gosx.Text(nonEmpty(shortHash(chk.HeadCommit), relativeTime(chk.UpdatedAt))))),
			))
		}
		checksCard = gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h3", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("CI Status Checks (%d)", len(checks))))),
			gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(cRows...))),
		)
	}

	// Merge Preview Panel
	var mergePreviewNode gosx.Node
	if previewResp != nil {
		statusBadge := gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success")), gosx.Text("Clean Structural 3-Way Merge · 0 Conflicts"))
		if previewResp.HasConflicts {
			statusBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-danger")), gosx.Text(fmt.Sprintf("%d Entity Merge Conflicts Detected", previewResp.ConflictCount)))
		}
		mergePreviewNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded stack")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
				gosx.El("h3", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text("Live 3-Way Entity Merge Preview")),
				statusBadge,
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "metrics-strip"), gosx.Attr("style", "margin-top:0.25rem")),
				gsxMetricTile("Total Entities", fmt.Sprintf("%d", previewResp.Stats.TotalEntities), "AST nodes evaluated"),
				gsxMetricTile("Modified", fmt.Sprintf("%d", previewResp.Stats.OursModified+previewResp.Stats.TheirsModified+previewResp.Stats.BothModified), "Cleanly merged"),
				gsxMetricTile("Added / Deleted", fmt.Sprintf("+%d / -%d", previewResp.Stats.Added, previewResp.Stats.Deleted), "Structural delta"),
				gsxMetricTile("Conflicts", fmt.Sprintf("%d", previewResp.Stats.Conflicts), "Entity-level"),
			),
		)
	} else {
		mergePreviewNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")), gosx.Text("Merge preview unavailable for this pull request state."))
	}

	// Reviews & comments
	var timelineItems []gosx.Node
	for _, rev := range reviews {
		timelineItems = append(timelineItems, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
				gosx.El("strong", gosx.Text("Review · "+strings.ToUpper(rev.State))),
				gosx.El("span", gosx.Attrs(gosx.Attr("style", "font-size:0.78rem;color:var(--muted-fg)")), gosx.Text(relativeTime(rev.CreatedAt))),
			),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.4rem 0 0;font-size:0.86rem")), gosx.Text(nonEmpty(rev.Body, "(no review comment)"))),
		))
	}
	for _, c := range comments {
		loc := nonEmpty(c.FilePath, "General comment")
		if c.FilePath != "" && c.LineNumber != nil && *c.LineNumber > 0 {
			loc = fmt.Sprintf("%s:%d", c.FilePath, *c.LineNumber)
		}
		timelineItems = append(timelineItems, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.78rem;color:var(--muted-fg)")), gosx.Text(loc)),
				gosx.El("span", gosx.Attrs(gosx.Attr("style", "font-size:0.78rem;color:var(--muted-fg)")), gosx.Text(relativeTime(c.CreatedAt))),
			),
			u.renderMarkdownHTML(r.Context(), owner, repoName, pr.SourceBranch, c.Body),
		))
	}

	var gateNode gosx.Node
	if pr.State == "open" {
		gateBadge := gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success")), gosx.Text("Merge Gate: Ready"))
		if !gateAllowed && len(gateReasons) > 0 {
			gateBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-warning")), gosx.Text("Gate Blocked: "+strings.Join(gateReasons, "; ")))
		}
		gateNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
				gateBadge,
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/reviews", owner, repoName, number)), gosx.Attr("data-redirect", "reload")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "state"), gosx.Attr("value", "approved"))),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Approve")),
					),
					gosx.El("form", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/merge", owner, repoName, number)), gosx.Attr("data-redirect", "reload")),
						gosx.El("select", gosx.Attrs(gosx.Attr("name", "merge_method"), gosx.Attr("class", "select"), gosx.Attr("style", "width:auto;height:30px;padding:0 0.5rem;font-size:0.78rem")),
							optionNode("merge", "Structural Merge", true),
							optionNode("squash", "Squash & Merge", false),
							optionNode("rebase", "Rebase & Merge", false),
						),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Merge PR")),
					),
					gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "PATCH"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner, repoName, number)), gosx.Attr("data-redirect", "reload")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "state"), gosx.Attr("value", "closed"))),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-sm btn-danger")), gosx.Text("Close")),
					),
				),
			),
		)
	} else if pr.State == "closed" {
		gateNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded row-between")),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-danger")), gosx.Text("Pull Request Closed")),
			gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "PATCH"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner, repoName, number)), gosx.Attr("data-redirect", "reload")),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "state"), gosx.Attr("value", "open"))),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Reopen Pull Request")),
			),
		)
	}

	stateBadgeCls := "badge badge-success"
	if pr.State == "merged" {
		stateBadgeCls = "badge badge-primary"
	} else if pr.State == "closed" {
		stateBadgeCls = "badge badge-danger"
	}

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "pulls"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			// PR Header
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
					gosx.El("div",
						gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.35rem")), gosx.Text(fmt.Sprintf("#%d  %s", pr.Number, pr.Title))),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-top:0.5rem")),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", stateBadgeCls)), gosx.Text(strings.ToUpper(pr.State))),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text(pr.SourceBranch+" -> "+pr.TargetBranch)),
							semverBadge,
						),
					),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/compare?base="+pr.TargetBranch+"&head="+pr.SourceBranch), gosx.Attr("class", "btn btn-sm")), gosx.Text("Full Compare")),
				),
				func() gosx.Node {
					if strings.TrimSpace(pr.Body) == "" {
						return gosx.Text("")
					}
					return gosx.El("div", gosx.Attrs(gosx.Attr("style", "margin-top:1rem;padding-top:1rem;border-top:1px solid var(--border)")),
						u.renderMarkdownHTML(r.Context(), owner, repoName, pr.SourceBranch, pr.Body),
					)
				}(),
			),

			// GitHub++ 3-Tab PR Workbench Bar
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "sub-tabs")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-primary"), gosx.Attr("data-tab-group", "pr-workbench"), gosx.Attr("data-tab-target", "conversation"), gosx.Attr("data-url-param", "tab")), gosx.Text(fmt.Sprintf("Conversation (%d)", len(reviews)+len(comments)))),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-tab-group", "pr-workbench"), gosx.Attr("data-tab-target", "files"), gosx.Attr("data-url-param", "tab")), gosx.Text(fmt.Sprintf("Files Changed (%d)", max(len(diffFiles), len(lineDiffs))))),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-tab-group", "pr-workbench"), gosx.Attr("data-tab-target", "preview"), gosx.Attr("data-url-param", "tab")), gosx.Text("3-Way Merge Preview")),
			),

			// Tab 1: Conversation + Merge Gate + Checks + Semantic Intelligence + Inline Comment
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack"), gosx.Attr("data-tab-panel", "pr-workbench"), gosx.Attr("data-tab-id", "conversation")),
				gateNode,
				checksCard,
				intelPanel,
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack")), gosx.Fragment(timelineItems...)),
				gosx.El("div", gosx.Attrs(gosx.Attr("id", "pr-inline-comment-card"), gosx.Attr("class", "card card-padded")),
					gosx.El("h3", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.75rem;font-size:0.95rem")), gosx.Text("Add Review or Inline File Comment")),
					gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/comments", owner, repoName, number)), gosx.Attr("data-redirect", "reload")),
						gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.75rem"))),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
								gosx.El("label", gosx.Text("File Path (optional for inline review)")),
								gosx.El("input", gosx.Attrs(gosx.Attr("id", "pr-comment-file"), gosx.Attr("type", "text"), gosx.Attr("name", "file_path"), gosx.Attr("placeholder", "pkg/auth/session.go"), gosx.Attr("class", "input mono"))),
							),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
								gosx.El("label", gosx.Text("Line Number (optional)")),
								gosx.El("input", gosx.Attrs(gosx.Attr("id", "pr-comment-line"), gosx.Attr("type", "number"), gosx.Attr("name", "line_number:int"), gosx.Attr("min", "1"), gosx.Attr("placeholder", "42"), gosx.Attr("class", "input mono"))),
							),
						),
						gosx.El("textarea", gosx.Attrs(gosx.Attr("id", "pr-comment-body"), gosx.Attr("name", "body"), gosx.Attr("required", "true"), gosx.Attr("rows", "3"), gosx.Attr("placeholder", "Leave a structural review comment (Markdown supported)..."), gosx.Attr("class", "textarea"))),
						gosx.El("div", gosx.Attrs(gosx.Attr("style", "margin-top:0.65rem")),
							gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Post Comment")),
						),
					),
				),
			),

			// Tab 2: Files Changed (Entity Diff + Unified Line Diff + Split Diff)
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack"), gosx.Attr("data-tab-panel", "pr-workbench"), gosx.Attr("data-tab-id", "files"), gosx.Attr("style", "display:none")),
				diffWorkbench,
			),

			// Tab 3: Live 3-Way Structural Merge Preview
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack"), gosx.Attr("data-tab-panel", "pr-workbench"), gosx.Attr("data-tab-id", "preview"), gosx.Attr("style", "display:none")),
				mergePreviewNode,
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: fmt.Sprintf("PR #%d: %s · %s/%s", pr.Number, pr.Title, owner, repoName)}, body)
}

func renderPRIntelligencePanel(report *service.PRIntelligenceReport) gosx.Node {
	if report == nil {
		return gosx.Text("")
	}
	var highlights []gosx.Node
	for _, h := range report.Highlights {
		highlights = append(highlights, gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(h)))
	}

	var rows []gosx.Node
	for _, ch := range report.Changes {
		target := ch.After
		if target == nil {
			target = ch.Before
		}
		name, filePath := "entity", ""
		if target != nil {
			name = nonEmpty(target.Name, target.Key)
			filePath = target.Path
		}

		var badges []gosx.Node
		badges = append(badges, gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(strings.ToUpper(ch.Type))))
		if ch.MoveAndEdit {
			badges = append(badges, gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text("Moved + Edited")))
		}
		if ch.SignatureChanged {
			badges = append(badges, gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-danger")), gosx.Text("Signature Changed")))
		}
		if ch.BlastRadius != nil && ch.BlastRadius.CallerCount > 0 {
			rCls := "badge badge-warning"
			if strings.EqualFold(ch.BlastRadius.Risk, "high") {
				rCls = "badge badge-danger"
			}
			callerWord := "callers"
			if ch.BlastRadius.CallerCount == 1 {
				callerWord = "caller"
			}
			badges = append(badges, gosx.El("span", gosx.Attrs(gosx.Attr("class", rCls)), gosx.Text(fmt.Sprintf("Blast Radius: %d %s (%s)", ch.BlastRadius.CallerCount, callerWord, ch.BlastRadius.Risk))))
		}
		for _, dup := range ch.Duplicates {
			badges = append(badges, gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-warning")), gosx.Text(fmt.Sprintf("Possible Duplicate: %s:%d (%.0f%%)", dup.Name, dup.StartLine, dup.Similarity*100))))
		}

		var sigDiffNode gosx.Node
		if ch.SignatureChanged && ch.Before != nil && ch.After != nil && (ch.Before.Signature != "" || ch.After.Signature != "") {
			sigDiffNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "sig-diff-box mono")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "sig-diff-del")), gosx.Text("- "+ch.Before.Signature)),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "sig-diff-add")), gosx.Text("+ "+ch.After.Signature)),
			)
		}

		rows = append(rows, gosx.El("tr",
			gosx.El("td",
				gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(name)),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.74rem;color:var(--muted-fg)")), gosx.Text(filePath)),
				sigDiffNode,
			),
			gosx.El("td", gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")), gosx.Fragment(badges...))),
		))
	}

	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card"), gosx.Attr("style", "border-color:var(--primary)")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("PR Semantic Intelligence")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text("Impact & Symbol Analysis")),
			),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.76rem;color:var(--muted-fg)")), gosx.Text(fmt.Sprintf("%d analyzed entities", len(report.Changes)))),
		),
		func() gosx.Node {
			if len(highlights) == 0 {
				return gosx.Text("")
			}
			return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded row"), gosx.Attr("style", "border-bottom:1px solid var(--border)")), gosx.Fragment(highlights...))
		}(),
		func() gosx.Node {
			if len(rows) == 0 {
				return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "font-size:0.86rem;color:var(--muted-fg)")), gosx.Text("No high-risk blast radius, signature breaks, or semantic duplicates detected."))
			}
			return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...)))
		}(),
	)
}

// ── Agents Coordination Dashboard (/agents) ──────────────────────────────────

func (u *UI) pageRepoAgents(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	status, _ := u.deps.RepoSvc.GetRepoCoordStatus(r.Context(), owner, repoName)
	if status == nil {
		status = &service.RepoCoordStatus{}
	}

	relayURL := strings.TrimRight(u.deps.BaseURL, "/")
	if relayURL == "" {
		relayURL = "http://" + r.Host
	}
	connectCmd := fmt.Sprintf("graft mcp serve --watch --relay-url %s/graft/%s/%s", relayURL, owner, repoName)

	var feedRows []gosx.Node
	for _, f := range status.AgentFeeds {
		ts := ""
		if f.Timestamp != nil {
			ts = relativeTime(*f.Timestamp)
		}
		feedRows = append(feedRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(f.AgentID))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text(f.Ref))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.78rem")), gosx.Text(shortHash(f.TipCommit)))),
			gosx.El("td", gosx.Text(nonEmpty(f.Message, "(active feed)"))),
			gosx.El("td", gosx.Text(ts)),
		))
	}

	var queueRows []gosx.Node
	for _, q := range status.IntegrationQueue {
		ts := ""
		if q.UpdatedAt != nil {
			ts = relativeTime(*q.UpdatedAt)
		}
		queueRows = append(queueRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(q.Target))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text(q.Ref))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(shortHash(q.TipCommit)))),
			gosx.El("td", gosx.Text(ts)),
		))
	}

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "agents"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack"), gosx.Attr("data-coord-sse", fmt.Sprintf("/api/v1/repos/%s/%s/events", owner, repoName))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "pulse-dot"))),
						gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.2rem")), gosx.Text("Live Multi-Agent Coordination")),
						gosx.El("span", gosx.Attrs(gosx.Attr("id", "coord-sse-status"), gosx.Attr("class", "badge badge-success")), gosx.Text("SSE Relay Connected")),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-primary"), gosx.Attr("data-copy", connectCmd)), gosx.Text("Copy graft mcp serve")),
				),
				gosx.El("pre", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0.85rem 0 0;padding:0.75rem 0.9rem;background:var(--code-bg);border:1px solid var(--border);border-radius:8px;font-size:0.79rem;overflow-x:auto")),
					gosx.Text(connectCmd),
				),
			),

			gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
						gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Active Agent Feeds (%d)", len(status.AgentFeeds)))),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text("refs/coord/feeds/*")),
					),
					func() gosx.Node {
						if len(feedRows) == 0 {
							return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg);font-size:0.86rem")), gosx.Text("No active agent coordination feeds pushed yet."))
						}
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "table-scroll")),
							gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
								gosx.El("thead", gosx.El("tr", gosx.El("th", gosx.Text("Agent")), gosx.El("th", gosx.Text("Ref")), gosx.El("th", gosx.Text("Tip")), gosx.El("th", gosx.Text("Activity")), gosx.El("th", gosx.Text("Updated")))),
								gosx.El("tbody", gosx.Fragment(feedRows...)),
							),
						)
					}(),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
						gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Speculative Integration Queue (%d)", len(status.IntegrationQueue)))),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text("refs/coord/integration/*")),
					),
					func() gosx.Node {
						if len(queueRows) == 0 {
							return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg);font-size:0.86rem")), gosx.Text("Integration queue is idle."))
						}
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "table-scroll")),
							gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
								gosx.El("thead", gosx.El("tr", gosx.El("th", gosx.Text("Target")), gosx.El("th", gosx.Text("Ref")), gosx.El("th", gosx.Text("Tip")), gosx.El("th", gosx.Text("Updated")))),
								gosx.El("tbody", gosx.Fragment(queueRows...)),
							),
						)
					}(),
				),
			),

			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Live Activity Stream")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("id", "coord-live-log"), gosx.Attr("class", "card-padded"), gosx.Attr("style", "min-height:80px;max-height:240px;overflow-y:auto;font-size:0.82rem;color:var(--muted-fg)")),
					gosx.Text("Listening for real-time coord.feed_updated and coord.integration_updated events..."),
				),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Agents · " + owner + "/" + repoName}, body)
}

// ── 3D Interactive Call Graph (GoSX Scene3D WebGPU/WebGL) ────────────────────

func (u *UI) pageRepoGraph(ctx *server.Context, owner, repoName, ref string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	if ref == "" {
		ref = nonEmpty(repo.DefaultBranch, "main")
	}
	var cg *service.CallGraphResult
	if u.deps.CodeIntelSvc != nil {
		cg, _ = u.deps.CodeIntelSvc.GetCallGraph(ctx.Request.Context(), owner, repoName, ref, "*", 3, false)
	}
	sceneCfg := buildCallGraphScene(cg)
	stageMount := ctx.Engine(sceneCfg,
		gosx.El("div", gosx.Attrs(gosx.Attr("style", "padding:3rem;text-align:center;color:var(--muted-fg)")), gosx.Text("Loading interactive 3D call graph...")),
	)

	var defRows []gosx.Node
	defCount, edgeCount := 0, 0
	if cg != nil {
		defCount = len(cg.Definitions)
		edgeCount = len(cg.Edges)
		for i, d := range cg.Definitions {
			if i >= 80 {
				break
			}
			defRows = append(defRows, gosx.El("tr",
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "entity-badge entity-"+strings.ToLower(d.Kind))), gosx.Text(d.Kind))),
				gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("/%s/%s/code/%s?ref=%s#L%d", owner, repoName, d.File, ref, d.StartLine)), gosx.Attr("class", "mono"), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text(d.Name))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.76rem;color:var(--muted-fg)")), gosx.Text(fmt.Sprintf("%s:%d", d.File, d.StartLine)))),
			))
		}
	}

	body := gosx.Fragment(
		u.renderRepoBanner(ctx.Request, repo, "graph"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("h1", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Interactive 3D Call Graph ("+ref+")")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text("Interactive 3D · Drag to orbit")),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(fmt.Sprintf("%d entities", defCount))),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(fmt.Sprintf("%d call edges", edgeCount))),
					),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "graph-stage")), stageMount),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Indexed Call Graph Entities"))),
				func() gosx.Node {
					if len(defRows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg)")), gosx.Text("No indexed callable symbols on "+ref+" yet."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(defRows...)))
				}(),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "3D Call Graph · " + owner + "/" + repoName}, body)
}

// ── Issues, Actions, and Repo Settings (incl. Dynamic Bespoke Grammars!) ─────

func (u *UI) pageRepoIssues(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	state := nonEmpty(strings.TrimSpace(ctx.Request.URL.Query().Get("state")), "open")
	queryState := state
	if queryState == "all" {
		queryState = ""
	}
	q := strings.ToLower(strings.TrimSpace(ctx.Request.URL.Query().Get("q")))
	issues, _ := u.deps.IssueSvc.List(ctx.Request.Context(), repo.ID, queryState, 1, 50)
	base := "/" + owner + "/" + repoName

	var rows []gosx.Node
	for _, iss := range issues {
		if q != "" && !strings.Contains(strings.ToLower(iss.Title), q) && !strings.Contains(strings.ToLower(iss.Body), q) {
			continue
		}
		var labelNodes []gosx.Node
		for _, lbl := range iss.Labels {
			labelNodes = append(labelNodes, gosx.El("span", gosx.Attrs(gosx.Attr("class", "label-pill")), gosx.Text(lbl.Name)))
		}
		var assigneeNames []string
		for _, a := range iss.Assignees {
			assigneeNames = append(assigneeNames, "@"+a.Username)
		}
		stCls := "badge badge-success"
		if iss.State == "closed" {
			stCls = "badge badge-danger"
		}
		rows = append(rows, gosx.El("tr",
			gosx.El("td",
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("%s/issues/%d", base, iss.Number)), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(fmt.Sprintf("#%d  %s", iss.Number, iss.Title))),
					gosx.Fragment(labelNodes...),
				),
				func() gosx.Node {
					if len(assigneeNames) == 0 {
						return gosx.Text("")
					}
					return gosx.El("div", gosx.Attrs(gosx.Attr("style", "font-size:0.75rem;color:var(--muted-fg);margin-top:0.2rem")), gosx.Text("Assigned: "+strings.Join(assigneeNames, ", ")))
				}(),
			),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", stCls)), gosx.Text(iss.State))),
			gosx.El("td", gosx.Text(relativeTime(iss.CreatedAt))),
		))
	}
	body := gosx.Fragment(
		u.renderRepoBanner(ctx.Request, repo, "issues"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Issues (%d)", len(rows)))),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/issues?state=open"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Open")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/issues?state=closed"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Closed")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/issues?state=all"), gosx.Attr("class", "btn btn-sm")), gosx.Text("All")),
					),
					gosx.El("form", gosx.Attrs(gosx.Attr("method", "GET"), gosx.Attr("action", base+"/issues"), gosx.Attr("class", "row")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "state"), gosx.Attr("value", state))),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "search"), gosx.Attr("name", "q"), gosx.Attr("value", q), gosx.Attr("placeholder", "Filter issues..."), gosx.Attr("class", "input"), gosx.Attr("style", "width:190px;height:30px;padding:0 0.6rem;font-size:0.8rem"))),
					),
				),
				func() gosx.Node {
					if len(rows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg)")), gosx.Text("No "+state+" issues matching filter."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...)))
				}(),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("h3", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.75rem;font-size:0.98rem")), gosx.Text("Open New Issue")),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/issues", owner, repoName)), gosx.Attr("data-redirect", "reload")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.75rem"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Title")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "title"), gosx.Attr("required", "true"), gosx.Attr("class", "input"))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Labels (comma-separated)")),
							gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "labels:csv"), gosx.Attr("placeholder", "bug, pqc, grammar"), gosx.Attr("class", "input"))),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Assignees (comma-separated usernames)")),
							gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "assignees:csv"), gosx.Attr("placeholder", owner), gosx.Attr("class", "input"))),
						),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Description (Markdown)")),
						gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "body"), gosx.Attr("class", "textarea"), gosx.Attr("rows", "3"))),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Create Issue")),
				),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Issues · " + owner + "/" + repoName}, body)
}

func (u *UI) pageRepoIssueDetail(ctx *server.Context, owner, repoName string, number int) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	iss, err := u.deps.IssueSvc.Get(ctx.Request.Context(), repo.ID, number)
	if err != nil || iss == nil {
		return u.renderNotFound(ctx, fmt.Sprintf("Issue #%d not found", number))
	}
	comments, _ := u.deps.IssueSvc.ListComments(ctx.Request.Context(), iss.ID, 1, 50)
	var commentCards []gosx.Node
	for _, c := range comments {
		commentCards = append(commentCards, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("div", gosx.Attrs(gosx.Attr("style", "font-size:0.78rem;color:var(--muted-fg);margin-bottom:0.4rem")), gosx.Text(relativeTime(c.CreatedAt))),
			u.renderMarkdownHTML(ctx.Request.Context(), owner, repoName, nonEmpty(repo.DefaultBranch, "main"), c.Body),
		))
	}
	var labelPills []gosx.Node
	for _, l := range iss.Labels {
		labelPills = append(labelPills, gosx.El("span", gosx.Attrs(gosx.Attr("class", "label-pill")), gosx.Text(l.Name)))
	}
	nextState, nextBtnLabel, nextBtnCls := "closed", "Close Issue", "btn btn-sm btn-danger"
	if iss.State == "closed" {
		nextState, nextBtnLabel, nextBtnCls = "open", "Reopen Issue", "btn btn-sm"
	}
	body := gosx.Fragment(
		u.renderRepoBanner(ctx.Request, repo, "issues"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
					gosx.El("div",
						gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.3rem")), gosx.Text(fmt.Sprintf("#%d  %s", iss.Number, iss.Title))),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-top:0.45rem")),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(strings.ToUpper(iss.State))),
							gosx.Fragment(labelPills...),
						),
					),
					gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "PATCH"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/issues/%d", owner, repoName, number)), gosx.Attr("data-redirect", "reload")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "state"), gosx.Attr("value", nextState))),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", nextBtnCls)), gosx.Text(nextBtnLabel)),
					),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("style", "margin-top:0.85rem")),
					u.renderMarkdownHTML(ctx.Request.Context(), owner, repoName, nonEmpty(repo.DefaultBranch, "main"), iss.Body),
				),
			),
			gosx.Fragment(commentCards...),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/issues/%d/comments", owner, repoName, number)), gosx.Attr("data-redirect", "reload")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.75rem"))),
					gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "body"), gosx.Attr("required", "true"), gosx.Attr("rows", "3"), gosx.Attr("placeholder", "Comment on this issue..."), gosx.Attr("class", "textarea"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("style", "margin-top:0.65rem")),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Post Comment")),
					),
				),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: fmt.Sprintf("Issue #%d · %s/%s", number, owner, repoName)}, body)
}

func (u *UI) pageRepoActions(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	workflows, _ := u.deps.PRSvc.ListRepoWorkflows(r.Context(), repo.ID)
	runs, _ := u.deps.PRSvc.ListWorkflowRuns(r.Context(), repo.ID, 1, 30)
	base := "/" + owner + "/" + repoName
	defaultBranch := nonEmpty(repo.DefaultBranch, "main")

	var wfRows []gosx.Node
	for _, wf := range workflows {
		wfRows = append(wfRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Text(wf.Name)), gosx.El("div", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.74rem;color:var(--muted-fg)")), gosx.Text(wf.Slug))),
			gosx.El("td", gosx.Text(nonEmpty(wf.Description, "Automated CI workflow"))),
			gosx.El("td",
				gosx.El("form", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/actions/workflows/%d/dispatch", owner, repoName, wf.ID)), gosx.Attr("data-redirect", "reload")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "ref"), gosx.Attr("value", defaultBranch))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-sm btn-primary")), gosx.Text("Run Workflow")),
				),
			),
		))
	}

	var rows []gosx.Node
	for _, run := range runs {
		bCls := "badge"
		switch strings.ToLower(nonEmpty(run.Conclusion, run.Status)) {
		case "success", "passed", "completed":
			bCls = "badge badge-success"
		case "failure", "failed":
			bCls = "badge badge-danger"
		case "queued", "in_progress":
			bCls = "badge badge-warning"
		}
		rows = append(rows, gosx.El("tr",
			gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("%s/actions/runs/%d", base, run.ID)), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(fmt.Sprintf("#%d  %s", run.RunNumber, run.WorkflowName)))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", bCls)), gosx.Text(nonEmpty(run.Conclusion, run.Status)))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(run.Ref))),
			gosx.El("td", gosx.Text(relativeTime(run.CreatedAt))),
		))
	}
	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "actions"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Workflows (%d)", len(workflows)))),
				),
				func() gosx.Node {
					if len(wfRows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg);font-size:0.86rem")), gosx.Text("No workflows defined yet. Register a workflow below or push CI checks via runner token."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(wfRows...)))
				}(),
			),
			gosx.El("details", gosx.Attrs(gosx.Attr("class", "card diff-file-details")),
				gosx.El("summary", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("+ Register New CI Workflow")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "diff-chevron")), gosx.Text("▾")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")),
					gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/actions/workflows", owner, repoName)), gosx.Attr("data-redirect", "reload")),
						gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.75rem"))),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
								gosx.El("label", gosx.Text("Workflow Name")),
								gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "name"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "Build & PQC Verify"), gosx.Attr("class", "input"))),
							),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
								gosx.El("label", gosx.Text("Description")),
								gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "description"), gosx.Attr("placeholder", "Runs go test -race and graft verify --require-pqc"), gosx.Attr("class", "input"))),
							),
						),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Create Workflow")),
					),
				),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Workflow Runs (%d)", len(runs))))),
				func() gosx.Node {
					if len(rows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg)")), gosx.Text("No workflow runs recorded yet."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...)))
				}(),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Actions · " + owner + "/" + repoName}, body)
}

func (u *UI) pageRepoSettings(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	canManage := u.deps.CanManageRepo != nil && u.deps.CanManageRepo(r, owner, repoName)
	if !canManage {
		if ctx != nil {
			ctx.SetStatus(http.StatusForbidden)
		}
		return u.renderPage(ctx, pageOpts{Title: "Settings · " + owner + "/" + repoName},
			gosx.Fragment(
				u.renderRepoBanner(r, repo, "settings"),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "container-narrow section")),
					gsxEmptyState("Settings Access Restricted", "You need repository maintainer or owner permissions to view or modify webhooks, push mirrors, branch protection, and collaborators.", "Back to Repository", "/"+owner+"/"+repoName),
				),
			),
		)
	}
	defaultBranch := nonEmpty(repo.DefaultBranch, "main")

	var regs []*service.GrammarRegistration
	if u.deps.GrammarRegistry != nil {
		regs = u.deps.GrammarRegistry.GetRegistrations(owner, repoName)
	}
	var gramRows []gosx.Node
	for _, reg := range regs {
		scope := "Global + Repo"
		if reg.RepoScopedOnly {
			scope = "Repo-Scoped Override"
		}
		qMode := nonEmpty(reg.HighlightPath, "Custom")
		if reg.AutoGeneratedQuery {
			qMode = "Auto-Synthesized (grammargen)"
		}
		gramRows = append(gramRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(reg.Name))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(strings.Join(reg.FileExtensions, ", ")))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(reg.SourcePath))),
			gosx.El("td", gosx.Text(qMode)),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text(scope))),
		))
	}

	// Load Branch Protection, Protected Tags, Collaborators, Webhooks
	var bpRule *models.BranchProtectionRule
	var tagRules []models.ProtectedTagRule
	if u.deps.PRSvc != nil {
		bpRule, _ = u.deps.PRSvc.GetBranchProtectionRule(r.Context(), repo.ID, defaultBranch)
		tagRules, _ = u.deps.PRSvc.ListProtectedTagRules(r.Context(), repo.ID)
	}
	var collabRows []gosx.Node
	if u.deps.DB != nil {
		if collabs, err := u.deps.DB.ListCollaborators(r.Context(), repo.ID); err == nil {
			for _, col := range collabs {
				uname := fmt.Sprintf("user-%d", col.UserID)
				if usr, err := u.deps.DB.GetUserByID(r.Context(), col.UserID); err == nil && usr != nil {
					uname = usr.Username
				}
				collabRows = append(collabRows, gosx.El("tr",
					gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+uname), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text("@"+uname))),
					gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(col.Role))),
					gosx.El("td",
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-delete-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/collaborators/%s", owner, repoName, uname))), gosx.Text("Remove")),
					),
				))
			}
		}
	}
	var hookRows []gosx.Node
	if u.deps.WebhookSvc != nil {
		if hooks, err := u.deps.WebhookSvc.ListWebhooks(r.Context(), repo.ID); err == nil {
			for _, h := range hooks {
				hookRows = append(hookRows, gosx.El("tr",
					gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(h.URL))),
					gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(strings.Join(h.Events, ", ")))),
					gosx.El("td",
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
							gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-post-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/webhooks/%d/ping", owner, repoName, h.ID))), gosx.Text("Ping")),
							gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-delete-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/webhooks/%d", owner, repoName, h.ID))), gosx.Text("Delete")),
						),
					),
				))
			}
		}
	}
	var mirrorRows []gosx.Node
	if u.deps.PushMirrorSvc != nil {
		if mirrors, err := u.deps.PushMirrorSvc.ListMirrors(r.Context(), repo.ID); err == nil {
			for _, m := range mirrors {
				statusClass := "badge"
				switch m.LastStatus {
				case "ok":
					statusClass = "badge badge-success"
				case "error":
					statusClass = "badge badge-danger"
				}
				metaText := m.LastStatus
				if m.LastSyncAt != nil {
					metaText += " · " + relativeTime(*m.LastSyncAt)
				}
				mirrorRows = append(mirrorRows, gosx.El("tr",
					gosx.El("td",
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.82rem;word-break:break-all")), gosx.Text(m.RemoteURL)),
						func() gosx.Node {
							if m.LastError == "" {
								return gosx.Text("")
							}
							return gosx.El("div", gosx.Attrs(gosx.Attr("style", "font-size:0.75rem;color:var(--danger);margin-top:0.2rem")), gosx.Text(m.LastError))
						}(),
					),
					gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", statusClass)), gosx.Text(metaText))),
					gosx.El("td",
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
							gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-post-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/mirrors/%d/sync", owner, repoName, m.ID))), gosx.Text("Sync Now")),
							gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-delete-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/mirrors/%d", owner, repoName, m.ID))), gosx.Text("Delete")),
						),
					),
				))
			}
		}
	}
	var tagRuleRows []gosx.Node
	for _, tr := range tagRules {
		tagRuleRows = append(tagRuleRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(tr.Pattern))),
			gosx.El("td", gosx.Text(fmt.Sprintf("Allow update: %v · Allow delete: %v", tr.AllowUpdate, tr.AllowDelete))),
			gosx.El("td", gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-delete-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/protected-tags/%s", owner, repoName, tr.Pattern))), gosx.Text("Delete"))),
		))
	}

	webhookPQCFP := ""
	if u.deps.PQCFingerprint != nil {
		webhookPQCFP = u.deps.PQCFingerprint()
	}

	reqSigned := bpRule != nil && bpRule.RequireSignedCommits
	reqApprovals := bpRule != nil && bpRule.RequireApprovals
	reqChecks := bpRule != nil && bpRule.RequireStatusChecks
	reqOwners := bpRule != nil && bpRule.RequireEntityOwnerApproval

	checkInput := func(name string, checked bool, label string) gosx.Node {
		var inp gosx.Node
		if checked {
			inp = gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", name), gosx.Attr("checked", "checked")))
		} else {
			inp = gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", name)))
		}
		return gosx.El("label", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "font-weight:500;font-size:0.86rem")),
			inp,
			gosx.Text(label),
		)
	}

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "settings"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			// 1. PQC Security Posture
			gosx.El("div", gosx.Attrs(gosx.Attr("id", "security"), gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Post-Quantum Cryptography (PQC) Security Posture")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-pqc")), gosx.Text("FIPS 203 + FIPS 204 ACTIVE")),
					),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded grid-3")),
					gsxMetricTile("Transport KEM", "X25519MLKEM768", "NIST FIPS 203 Hybrid TLS 1.3"),
					gsxMetricTile("Commit & Tag Signing", "Ed25519 + ML-DSA-65", "NIST FIPS 204 Hybrid Verification"),
					gsxMetricTile("Webhook PQC Identity", shortHash(nonEmpty(webhookPQCFP, "active")), "X-Orchard-Signature-PQC header"),
				),
			),

			// 2. Dynamic Bespoke Grammars section
			gosx.El("div", gosx.Attrs(gosx.Attr("id", "grammars"), gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Dynamic Bespoke Grammars")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text(fmt.Sprintf("%d discovered", len(regs)))),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-primary"), gosx.Attr("data-grammar-rescan", owner+"/"+repoName)), gosx.Text("Rescan Grammars")),
				),
				func() gosx.Node {
					if len(gramRows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg);font-size:0.86rem")),
							gosx.Text("No bespoke grammar discovered in this repository yet. Add a grammar.json, grammar.js, tree-sitter.json, *-grammar.blob, or .orchard/grammars.json and click Rescan Grammars."),
						)
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
						gosx.El("thead", gosx.El("tr", gosx.El("th", gosx.Text("Name")), gosx.El("th", gosx.Text("Extensions")), gosx.El("th", gosx.Text("Source")), gosx.El("th", gosx.Text("Highlights")), gosx.El("th", gosx.Text("Scope")))),
						gosx.El("tbody", gosx.Fragment(gramRows...)),
					)
				}(),
			),

			// 3. Branch Protection & Protected Tags (Arbiter Policy)
			gosx.El("div", gosx.Attrs(gosx.Attr("id", "branch-protection"), gosx.Attr("class", "card card-padded stack")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text("Branch Protection & Merge Gates ("+defaultBranch+")")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text("Policy Checks")),
				),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "PUT"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/branch-protection/%s", owner, repoName, defaultBranch)), gosx.Attr("data-redirect", "reload")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.85rem"))),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "enabled:bool"), gosx.Attr("value", "true"))),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "required_approvals:int"), gosx.Attr("value", "1"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2"), gosx.Attr("style", "margin-bottom:1rem")),
						checkInput("require_signed_commits:bool", reqSigned, "Require cryptographically signed commits (PQC ML-DSA-65 or SSH)"),
						checkInput("require_approvals:bool", reqApprovals, "Require pull request review approvals before merge"),
						checkInput("require_status_checks:bool", reqChecks, "Require CI status checks to pass"),
						checkInput("require_entity_owner_approval:bool", reqOwners, "Require GRAFTOWNERS entity-level owner approval"),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Save Protection Rule")),
				),
				func() gosx.Node {
					if len(tagRuleRows) == 0 {
						return gosx.Text("")
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(tagRuleRows...)))
				}(),
			),

			// 4. Collaborators & Webhooks
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
				gosx.El("div", gosx.Attrs(gosx.Attr("id", "collaborators"), gosx.Attr("class", "card card-padded stack")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text("Collaborators")),
					func() gosx.Node {
						if len(collabRows) == 0 {
							return gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0;color:var(--muted-fg);font-size:0.84rem")), gosx.Text("No external collaborators added yet."))
						}
						return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(collabRows...)))
					}(),
					gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/collaborators", owner, repoName)), gosx.Attr("data-redirect", "reload")),
						gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.75rem"))),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
							gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "username"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "username"), gosx.Attr("class", "input"), gosx.Attr("style", "flex:1"))),
							gosx.El("select", gosx.Attrs(gosx.Attr("name", "role"), gosx.Attr("class", "select"), gosx.Attr("style", "width:110px")),
								optionNode("write", "Write", true),
								optionNode("read", "Read", false),
								optionNode("admin", "Admin", false),
							),
							gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Add")),
						),
					),
				),

				gosx.El("div", gosx.Attrs(gosx.Attr("id", "webhooks"), gosx.Attr("class", "card card-padded stack")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
						gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text("PQC-Signed Webhooks")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-pqc")), gosx.Text("ML-DSA-65")),
					),
					func() gosx.Node {
						if len(hookRows) == 0 {
							return gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0;color:var(--muted-fg);font-size:0.84rem")), gosx.Text("Every delivery includes both X-Hub-Signature-256 and detached X-Orchard-Signature-PQC."))
						}
						return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(hookRows...)))
					}(),
					gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/webhooks", owner, repoName)), gosx.Attr("data-redirect", "reload")),
						gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.75rem"))),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("input", gosx.Attrs(gosx.Attr("type", "url"), gosx.Attr("name", "url"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "https://hooks.example.com/orchard"), gosx.Attr("class", "input mono"))),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
							gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "secret"), gosx.Attr("placeholder", "HMAC secret (optional)"), gosx.Attr("class", "input"), gosx.Attr("style", "flex:1"))),
							gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "active:bool"), gosx.Attr("value", "true"))),
							gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Add Webhook")),
						),
					),
				),
			),

			// 4b. Push Mirrors (Automatic GitHub / Remote Mirroring)
			gosx.El("div", gosx.Attrs(gosx.Attr("id", "mirrors"), gosx.Attr("class", "card card-padded stack")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.05rem")), gosx.Text("Push Mirrors")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text("Auto-sync on push")),
				),
				func() gosx.Node {
					if len(mirrorRows) == 0 {
						return gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0;color:var(--muted-fg);font-size:0.84rem")), gosx.Text("Automatically mirror branches and tags to GitHub or another Git remote whenever you push to Orchard."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(mirrorRows...)))
				}(),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/mirrors", owner, repoName)), gosx.Attr("data-redirect", "reload")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.75rem"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "url"), gosx.Attr("name", "remote_url"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "https://github.com/owner/repo.git"), gosx.Attr("class", "input mono"))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "password"), gosx.Attr("name", "auth_token"), gosx.Attr("placeholder", "Personal access token (stored server-side, never shown)"), gosx.Attr("class", "input"), gosx.Attr("style", "flex:1"))),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "enabled:bool"), gosx.Attr("value", "true"))),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "sync_on_push:bool"), gosx.Attr("value", "true"))),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Add Mirror")),
					),
				),
			),

			// 5. General Repository Settings
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0 0 1rem;font-size:1.05rem")), gosx.Text("General Settings")),
				gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "json-api"), gosx.Attr("data-method", "PATCH"), gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s", owner, repoName)), gosx.Attr("data-redirect", "reload")),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.85rem"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Description")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "description"), gosx.Attr("value", repo.Description), gosx.Attr("class", "input"))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
						gosx.El("label", gosx.Text("Default Branch")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "default_branch"), gosx.Attr("value", defaultBranch), gosx.Attr("class", "input mono"))),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary btn-sm")), gosx.Text("Save Settings")),
				),
			),

			// 6. Danger Zone (Archive, Transfer, Delete)
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card danger-zone")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Danger Zone")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded stack")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
						gosx.El("div",
							gosx.El("strong", gosx.Text("Archive Repository")),
							gosx.El("div", gosx.Attrs(gosx.Attr("style", "font-size:0.82rem;color:var(--muted-fg)")), gosx.Text("Mark this repository as read-only.")),
						),
						func() gosx.Node {
							if repo.IsArchived {
								return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-delete-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/archive", owner, repoName))), gosx.Text("Unarchive"))
							}
							return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-put-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/archive", owner, repoName))), gosx.Text("Archive"))
						}(),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "padding-top:0.85rem;border-top:1px solid var(--border)")),
						gosx.El("div",
							gosx.El("strong", gosx.Text("Delete Repository")),
							gosx.El("div", gosx.Attrs(gosx.Attr("style", "font-size:0.82rem;color:var(--muted-fg)")), gosx.Text("Permanently remove this repository and all objects.")),
						),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-danger"), gosx.Attr("data-delete-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s", owner, repoName)), gosx.Attr("data-confirm", "Permanently delete "+owner+"/"+repoName+"?"), gosx.Attr("data-redirect", "/dashboard")), gosx.Text("Delete Repository")),
					),
				),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Settings · " + owner + "/" + repoName}, body)
}

func parsePositiveInt(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}
