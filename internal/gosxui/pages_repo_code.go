package gosxui

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

func (u *UI) resolveReadableRepo(ctx *server.Context, owner, repoName string) (*models.Repository, gosx.Node, bool) {
	if u.deps.CanReadRepo == nil {
		return nil, u.renderNotFound(ctx, "Repository not found"), false
	}
	repo, ok := u.deps.CanReadRepo(ctx.Request, owner, repoName)
	if !ok || repo == nil {
		return nil, u.renderNotFound(ctx, "Repository "+owner+"/"+repoName+" was not found or requires authentication."), false
	}
	return repo, gosx.Text(""), true
}

// ── Repository Root & Code Browser ───────────────────────────────────────────

func (u *UI) pageRepoCode(ctx *server.Context, owner, repoName, filePath string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = nonEmpty(repo.DefaultBranch, "main")
	}
	filePath = strings.Trim(filePath, "/")

	branches, _ := u.deps.BrowseSvc.ListBranches(r.Context(), owner, repoName)
	if len(branches) == 0 {
		branches = []string{ref}
	}

	// Determine whether filePath is a directory or a file blob.
	var (
		isBlob  bool
		blob    *service.BlobContent
		dirPath = filePath
		entries []service.TreeEntry
		treeErr error
	)
	if filePath != "" {
		if b, err := u.deps.BrowseSvc.GetBlob(r.Context(), owner, repoName, ref, filePath); err == nil && b != nil {
			isBlob = true
			blob = b
			dirPath = path.Dir(filePath)
			if dirPath == "." {
				dirPath = ""
			}
		}
	}
	entries, treeErr = u.deps.BrowseSvc.ListTree(r.Context(), owner, repoName, ref, dirPath)
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Name < entries[j].Name
	})

	base := "/" + owner + "/" + repoName
	canWrite := u.deps.CanWriteRepo != nil && u.deps.CanWriteRepo(r, owner, repoName)

	// Branch switcher bar
	var branchOpts []gosx.Node
	for _, b := range branches {
		branchOpts = append(branchOpts, optionNode(b, b, b == ref))
	}

	// File tree sidebar
	var treeNodes []gosx.Node
	if dirPath != "" {
		parent := path.Dir(dirPath)
		parentHref := base + "?ref=" + ref
		if parent != "." && parent != "" {
			parentHref = base + "/code/" + parent + "?ref=" + ref
		}
		treeNodes = append(treeNodes, gosx.El("li", gosx.Attrs(gosx.Attr("class", "tree-item")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", parentHref)), gosx.Text(".. (up)")),
		))
	}
	for _, e := range entries {
		full := e.Name
		if dirPath != "" {
			full = dirPath + "/" + e.Name
		}
		href := base + "/code/" + full + "?ref=" + ref
		ico := iconFile()
		if e.IsDir {
			ico = iconFolder()
		}
		cls := ""
		if full == filePath {
			cls = "active"
		}
		treeNodes = append(treeNodes, gosx.El("li", gosx.Attrs(gosx.Attr("class", "tree-item"), gosx.Attr("data-tree-entry", strings.ToLower(e.Name))),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", href), gosx.Attr("class", cls)),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "tree-name")), ico, gosx.Text(e.Name)),
			),
		))
	}

	// Clickable path breadcrumbs (repo / dir / file)
	var breadcrumbBar gosx.Node
	if filePath != "" {
		crumbs := []gosx.Node{
			gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"?ref="+ref), gosx.Attr("class", "mono")), gosx.Text(repoName)),
		}
		segs := strings.Split(filePath, "/")
		acc := ""
		for i, seg := range segs {
			if acc == "" {
				acc = seg
			} else {
				acc += "/" + seg
			}
			crumbs = append(crumbs, gosx.El("span", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg)")), gosx.Text("/")))
			if i == len(segs)-1 {
				crumbs = append(crumbs, gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(seg)))
			} else {
				crumbs = append(crumbs, gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/code/"+acc+"?ref="+ref), gosx.Attr("class", "mono")), gosx.Text(seg)))
			}
		}
		breadcrumbBar = gosx.El("nav", gosx.Attrs(gosx.Attr("class", "path-breadcrumbs"), gosx.Attr("aria-label", "Path breadcrumb")), gosx.Fragment(crumbs...))
	}

	var mainContent gosx.Node
	var rightSidebar gosx.Node
	var hasRightSidebar bool

	if treeErr != nil && len(entries) == 0 && !isBlob {
		origin := strings.TrimRight(u.deps.BaseURL, "/")
		if origin == "" {
			origin = "http://" + r.Host
		}
		gitCloneURL := origin + "/git/" + owner + "/" + repoName + ".git"
		graftCloneURL := origin + "/graft/" + owner + "/" + repoName
		gitCmd := fmt.Sprintf("git init\ngit remote add origin %s\ngit add .\ngit commit -m \"initial commit\"\ngit push -u origin main", gitCloneURL)
		graftCmd := fmt.Sprintf("graft init\ngraft remote add origin %s\ngraft add .\ngraft commit -m \"initial commit\"\ngraft push origin main --with-index", graftCloneURL)
		mainContent = gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded stack")),
			gosx.El("div",
				gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.4rem")), gosx.Text("Quick Setup — Push Your First Commit")),
				gosx.El("p", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg);margin:0;font-size:0.88rem")), gosx.Text("This repository is empty. Push with standard Git or Graft — Orchard automatically indexes entities, call graphs, and custom grammars on every push.")),
			),
			gosx.El("div",
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "margin-bottom:0.4rem")),
					gosx.El("strong", gosx.Attrs(gosx.Attr("style", "font-size:0.84rem")), gosx.Text("Push with Standard Git (HTTPS)")),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-copy", gitCmd)), gosx.Text("Copy")),
				),
				gosx.El("pre", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0;background:var(--code-bg);padding:1rem;border-radius:8px;border:1px solid var(--border);overflow-x:auto;font-size:0.8rem")),
					gosx.Text(gitCmd),
				),
			),
			gosx.El("div",
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "margin-bottom:0.4rem")),
					gosx.El("strong", gosx.Attrs(gosx.Attr("style", "font-size:0.84rem")), gosx.Text("Push with Graft CLI (Entity-Native + Live Relay)")),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-copy", graftCmd)), gosx.Text("Copy")),
				),
				gosx.El("pre", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0;background:var(--code-bg);padding:1rem;border-radius:8px;border:1px solid var(--border);overflow-x:auto;font-size:0.8rem")),
					gosx.Text(graftCmd),
				),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("style", "font-size:0.82rem;color:var(--muted-fg)")),
				gosx.Text("Mirroring to GitHub? Configure automatic Push Mirrors in "),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/settings"), gosx.Attr("style", "color:var(--primary);font-weight:500")), gosx.Text("Repository Settings")),
				gosx.Text(" so every push to Orchard syncs out to GitHub automatically."),
			),
		)
	} else if isBlob && blob != nil {
		// Server-side dynamic bespoke syntax highlighting + entity extraction!
		var hl service.HighlightResult
		if u.deps.HighlightSvc != nil {
			hl = u.deps.HighlightSvc.HighlightInRepo(r.Context(), owner, repoName, ref, filePath, blob.Data)
		}
		langLabel := nonEmpty(hl.Language, "plain text")
		var sourceBadge gosx.Node
		switch hl.GrammarSource {
		case "repo-bespoke":
			sourceBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text("Repo Bespoke Grammar"))
		case "global-bespoke":
			sourceBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text("Dynamic Bespoke Grammar"))
		default:
			if hl.Language != "" {
				sourceBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text("Built-in grammar"))
			}
		}

		isMarkdown := strings.HasSuffix(strings.ToLower(filePath), ".md") || strings.HasSuffix(strings.ToLower(filePath), ".markdown")
		var viewerBody gosx.Node
		if isMarkdown && r.URL.Query().Get("view") != "source" {
			viewerBody = gosx.El("div", gosx.Attrs(gosx.Attr("style", "padding:1.5rem 1.75rem;background:var(--card)")),
				u.renderMarkdownHTML(r.Context(), owner, repoName, ref, string(blob.Data)),
			)
		} else {
			viewerBody = gosx.El("div", gosx.Attrs(gosx.Attr("class", "code-scroll")),
				renderCodeTable(blob.Data, hl.Highlights),
			)
		}

		var editBtn gosx.Node
		if canWrite {
			editBtn = gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/edit/"+filePath+"?ref="+ref), gosx.Attr("class", "btn btn-sm btn-primary")), gosx.Text("Edit"))
		} else {
			editBtn = gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/edit/"+filePath+"?ref="+ref), gosx.Attr("class", "btn btn-sm")), gosx.Text("Open in Editor"))
		}

		mainContent = gosx.Fragment(
			breadcrumbBar,
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "code-frame"), gosx.Attr("data-code-viewer", "1")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "code-toolbar")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(filePath)),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(langLabel)),
						sourceBadge,
						gosx.El("span", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg)")), gosx.Text(fmt.Sprintf("%d bytes", len(blob.Data)))),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						func() gosx.Node {
							if !isMarkdown {
								return gosx.Text("")
							}
							if r.URL.Query().Get("view") == "source" {
								return gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/code/"+filePath+"?ref="+ref), gosx.Attr("class", "btn btn-sm")), gosx.Text("Rendered"))
							}
							return gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/code/"+filePath+"?ref="+ref+"&view=source"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Source"))
						}(),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/blame/"+filePath+"?ref="+ref), gosx.Attr("class", "btn btn-sm")), gosx.Text("Entity Blame")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/raw/"+ref+"/"+filePath), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-gosx-no-nav", "true")), gosx.Text("Raw")),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-copy", string(blob.Data))), gosx.Text("Copy")),
						editBtn,
					),
				),
				viewerBody,
			),
		)

		// Entity Outline sidebar!
		if len(hl.Entities) > 0 {
			var outlineItems []gosx.Node
			for _, ent := range hl.Entities {
				kindCls := "entity-badge entity-" + strings.ToLower(ent.Kind)
				outlineItems = append(outlineItems, gosx.El("li", gosx.Attrs(gosx.Attr("class", "tree-item")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("#L%d", ent.StartLine))),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "tree-name")),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", kindCls)), gosx.Text(shortEntityKind(ent.Kind))),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.78rem")), gosx.Text(ent.Name)),
						),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.72rem;color:var(--muted-fg)")), gosx.Text(fmt.Sprintf("L%d", ent.StartLine))),
					),
				))
			}
			rightSidebar = gosx.El("aside", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Entity Outline (%d)", len(hl.Entities)))),
				),
				gosx.El("ul", gosx.Attrs(gosx.Attr("class", "tree-list"), gosx.Attr("style", "max-height:620px;overflow-y:auto")), gosx.Fragment(outlineItems...)),
			)
			hasRightSidebar = true
		}
	} else {
		// Directory listing + latest commit strip + rendered README
		var commitStrip gosx.Node
		if latest, err := u.deps.BrowseSvc.ListCommits(r.Context(), owner, repoName, ref, 1, 0); err == nil && len(latest) > 0 {
			c := latest[0]
			firstLine := strings.Split(strings.TrimSpace(c.Message), "\n")[0]
			commitStrip = gosx.El("div", gosx.Attrs(gosx.Attr("class", "commit-strip")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "min-width:0")),
					gosx.El("strong", gosx.Attrs(gosx.Attr("style", "font-size:0.82rem;white-space:nowrap")), gosx.Text(c.Author)),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/commits/"+c.Hash), gosx.Attr("style", "font-size:0.82rem;color:var(--fg-secondary);overflow:hidden;text-overflow:ellipsis;white-space:nowrap")), gosx.Text(nonEmpty(firstLine, "(no message)"))),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "flex-shrink:0")),
					renderCommitSigBadge(c),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/commits/"+c.Hash), gosx.Attr("class", "badge mono")), gosx.Text(shortHash(c.Hash))),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/commits?ref="+ref), gosx.Attr("style", "font-size:0.78rem;color:var(--primary);font-weight:500")), gosx.Text("History")),
				),
			)
		}

		var rows []gosx.Node
		for _, e := range entries {
			full := e.Name
			if dirPath != "" {
				full = dirPath + "/" + e.Name
			}
			ico := iconFile()
			kind := "File"
			if e.IsDir {
				ico = iconFolder()
				kind = "Directory"
			}
			rows = append(rows, gosx.El("tr",
				gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/code/"+full+"?ref="+ref), gosx.Attr("class", "tree-name"), gosx.Attr("style", "font-weight:500;color:var(--primary)")), ico, gosx.Text(e.Name))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(kind))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "color:var(--muted-fg);font-size:0.76rem")), gosx.Text(shortHash(nonEmpty(e.BlobHash, e.SubtreeHash))))),
			))
		}

		// Try to render README.md in current directory.
		var readmeCard gosx.Node
		for _, candidate := range []string{"README.md", "readme.md", "README.markdown"} {
			rp := candidate
			if dirPath != "" {
				rp = dirPath + "/" + candidate
			}
			if rb, err := u.deps.BrowseSvc.GetBlob(r.Context(), owner, repoName, ref, rp); err == nil && rb != nil && len(rb.Data) > 0 {
				readmeCard = gosx.El("div", gosx.Attrs(gosx.Attr("class", "card spacer-top")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title mono")), gosx.Text(candidate)),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text("Markdown")),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "padding:1.5rem 1.75rem")),
						u.renderMarkdownHTML(r.Context(), owner, repoName, ref, string(rb.Data)),
					),
				)
				break
			}
		}

		mainContent = gosx.Fragment(
			breadcrumbBar,
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title mono")), gosx.Text("/"+dirPath)),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(fmt.Sprintf("%d items", len(entries)))),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/new/"+dirPath+"?ref="+ref), gosx.Attr("class", "btn btn-sm btn-primary")), gosx.Text("+ New File")),
					),
				),
				commitStrip,
				gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
					gosx.El("tbody", gosx.Fragment(rows...)),
				),
			),
			readmeCard,
		)
	}

	// Code Intelligence Drawer (Semantic Search + Context Packer + Structural AST Grep)
	codeIntelDrawer := gosx.El("div", gosx.Attrs(gosx.Attr("id", "code-intelligence"), gosx.Attr("class", "card spacer-top")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Code Intelligence")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text("Semantic · Context · AST Grep")),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-primary"), gosx.Attr("data-tab-group", "intel"), gosx.Attr("data-tab-target", "semantic")), gosx.Text("Hybrid Semantic")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-tab-group", "intel"), gosx.Attr("data-tab-target", "context")), gosx.Text("Context Pack")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-tab-group", "intel"), gosx.Attr("data-tab-target", "grep")), gosx.Text("Structural AST Grep")),
			),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")),
			// Semantic tab
			gosx.El("div", gosx.Attrs(gosx.Attr("data-tab-panel", "intel"), gosx.Attr("data-tab-id", "semantic")),
				gosx.El("form", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("data-orchard-form", "semantic-search"), gosx.Attr("data-owner", owner), gosx.Attr("data-repo", repoName), gosx.Attr("data-ref", ref)),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "search"), gosx.Attr("name", "q"), gosx.Attr("placeholder", "Ask in natural language or symbol names (e.g., token refresh validation)..."), gosx.Attr("class", "input"), gosx.Attr("style", "flex:1;min-width:240px"))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Search")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("id", "codeintel-results"), gosx.Attr("class", "spacer-top"))),
			),
			// Context Pack tab
			gosx.El("div", gosx.Attrs(gosx.Attr("data-tab-panel", "intel"), gosx.Attr("data-tab-id", "context"), gosx.Attr("style", "display:none")),
				gosx.El("form", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("data-orchard-form", "context-pack"), gosx.Attr("data-owner", owner), gosx.Attr("data-repo", repoName), gosx.Attr("data-ref", ref)),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "query"), gosx.Attr("placeholder", "Describe your task or focal functions to pack an exact token budget..."), gosx.Attr("class", "input"), gosx.Attr("style", "flex:1;min-width:240px"))),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("name", "budget"), gosx.Attr("value", "4000"), gosx.Attr("min", "500"), gosx.Attr("max", "64000"), gosx.Attr("class", "input"), gosx.Attr("style", "width:110px"))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Pack Context")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("id", "context-pack-output"), gosx.Attr("class", "spacer-top"))),
			),
			// Structural AST Grep tab
			gosx.El("div", gosx.Attrs(gosx.Attr("data-tab-panel", "intel"), gosx.Attr("data-tab-id", "grep"), gosx.Attr("style", "display:none")),
				gosx.El("form", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("data-orchard-form", "structural-grep"), gosx.Attr("data-owner", owner), gosx.Attr("data-repo", repoName), gosx.Attr("data-ref", ref)),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "pattern"), gosx.Attr("placeholder", "AST pattern (e.g., func $NAME($ARGS) error)"), gosx.Attr("class", "input mono"), gosx.Attr("style", "flex:1;min-width:220px"))),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "language"), gosx.Attr("placeholder", "go"), gosx.Attr("class", "input"), gosx.Attr("style", "width:110px"))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("AST Search")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("id", "grep-results"), gosx.Attr("class", "spacer-top"))),
			),
		),
	)

	gridCls := "workbench-grid"
	var gridChildren []gosx.Node
	sidebar := gosx.El("aside", gosx.Attrs(gosx.Attr("class", "stack")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("form", gosx.Attrs(gosx.Attr("method", "GET"), gosx.Attr("action", r.URL.Path), gosx.Attr("class", "row")),
				gosx.El("select", gosx.Attrs(gosx.Attr("name", "ref"), gosx.Attr("class", "select"), gosx.Attr("style", "flex:1")), gosx.Fragment(branchOpts...)),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Go")),
			),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Files")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/branches"), gosx.Attr("style", "font-size:0.76rem;color:var(--primary)")), gosx.Text("Branches")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/compare"), gosx.Attr("style", "font-size:0.76rem;color:var(--primary)")), gosx.Text("Compare")),
				),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("style", "padding:0.45rem 0.5rem 0.15rem")),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "search"), gosx.Attr("placeholder", "Filter files..."), gosx.Attr("class", "input tree-filter-input"), gosx.Attr("data-tree-filter", "1"), gosx.Attr("aria-label", "Filter files"))),
			),
			gosx.El("ul", gosx.Attrs(gosx.Attr("class", "tree-list")), gosx.Fragment(treeNodes...)),
		),
	)
	if hasRightSidebar {
		gridCls = "workbench-grid-3"
		gridChildren = []gosx.Node{sidebar, gosx.El("div", mainContent, codeIntelDrawer), rightSidebar}
	} else {
		gridChildren = []gosx.Node{sidebar, gosx.El("div", mainContent, codeIntelDrawer)}
	}

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "code"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", gridCls)), gosx.Fragment(gridChildren...)),
		),
	)
	title := owner + "/" + repoName
	if filePath != "" {
		title = filePath + " · " + title
	}
	return u.renderPage(ctx, pageOpts{Title: title}, body)
}

// ── Structural Code Editor (/edit/[...path]) ─────────────────────────────────

func (u *UI) pageRepoEdit(ctx *server.Context, owner, repoName, filePath string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	ref := nonEmpty(strings.TrimSpace(r.URL.Query().Get("ref")), nonEmpty(repo.DefaultBranch, "main"))
	filePath = strings.Trim(filePath, "/")

	var content string
	var initialPreview string
	if blob, err := u.deps.BrowseSvc.GetBlob(r.Context(), owner, repoName, ref, filePath); err == nil && blob != nil {
		content = string(blob.Data)
		if u.deps.HighlightSvc != nil {
			hl := u.deps.HighlightSvc.HighlightInRepo(r.Context(), owner, repoName, ref, filePath, blob.Data)
			initialPreview = renderHighlightedSourceHTML(blob.Data, hl.Highlights)
		}
	}

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "code"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title mono")), gosx.Text("Editing "+filePath)),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text("branch: "+ref)),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-editor-highlight", "1"), gosx.Attr("data-owner", owner), gosx.Attr("data-repo", repoName), gosx.Attr("data-filename", filePath)), gosx.Text("Refresh Bespoke Highlight")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+owner+"/"+repoName+"/code/"+filePath+"?ref="+ref), gosx.Attr("class", "btn btn-sm")), gosx.Text("Back to File")),
					),
				),
				gosx.El("form", gosx.Attrs(
					gosx.Attr("class", "card-padded"),
					gosx.Attr("data-orchard-form", "file-commit"),
					gosx.Attr("data-action-mode", "edit"),
					gosx.Attr("data-live-editor", "1"),
					gosx.Attr("data-owner", owner),
					gosx.Attr("data-repo", repoName),
					gosx.Attr("data-endpoint", fmt.Sprintf("/api/v1/repos/%s/%s/commits", owner, repoName)),
					gosx.Attr("data-redirect-base", "/"+owner+"/"+repoName+"/code/"),
					gosx.Attr("data-ref", ref),
				),
					gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:1rem"))),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "branch"), gosx.Attr("value", ref))),
					gosx.El("input", gosx.Attrs(gosx.Attr("id", "editor-path-input"), gosx.Attr("type", "hidden"), gosx.Attr("name", "path"), gosx.Attr("value", filePath))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Source Code")),
							gosx.El("textarea", gosx.Attrs(gosx.Attr("id", "editor-source-input"), gosx.Attr("name", "content"), gosx.Attr("class", "textarea mono"), gosx.Attr("rows", "22"), gosx.Attr("style", "font-size:0.81rem")), gosx.Text(content)),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Live Syntax Highlight Preview")),
							gosx.El("pre", gosx.Attrs(gosx.Attr("id", "editor-highlight-preview"), gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0;padding:0.9rem;min-height:420px;max-height:520px;overflow:auto;background:var(--code-bg);border:1px solid var(--border);border-radius:8px;font-size:0.81rem")),
								gosx.RawHTML(initialPreview),
							),
						),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
						gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "message"), gosx.Attr("required", "true"), gosx.Attr("placeholder", "Update "+filePath), gosx.Attr("class", "input"), gosx.Attr("style", "flex:1"))),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Commit Changes")),
					),
				),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Edit " + filePath + " · " + owner + "/" + repoName}, body)
}

// ── Commits, Commit Detail, Compare, Releases, Tags, Forks, Stargazers ───────

func (u *UI) pageRepoCommits(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	ref := nonEmpty(strings.TrimSpace(ctx.Request.URL.Query().Get("ref")), nonEmpty(repo.DefaultBranch, "main"))
	commits, _ := u.deps.BrowseSvc.ListCommits(ctx.Request.Context(), owner, repoName, ref, 50, 0)
	base := "/" + owner + "/" + repoName

	var rows []gosx.Node
	for _, c := range commits {
		firstLine := strings.Split(strings.TrimSpace(c.Message), "\n")[0]
		rows = append(rows, gosx.El("tr",
			gosx.El("td",
				gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/commits/"+c.Hash), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(nonEmpty(firstLine, "(no message)"))),
			),
			gosx.El("td", gosx.Text(c.Author)),
			gosx.El("td", renderCommitSigBadge(c)),
			gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/commits/"+c.Hash), gosx.Attr("class", "badge mono")), gosx.Text(shortHash(c.Hash)))),
		))
	}
	body := gosx.Fragment(
		u.renderRepoBanner(ctx.Request, repo, "commits"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Commits on %s (%d)", ref, len(commits)))),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/compare"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Compare Refs")),
				),
				func() gosx.Node {
					if len(rows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")), gsxEmptyState("No commits yet", "Push commits via Graft or Git to populate history.", "Back to Code", base))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...)))
				}(),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Commits · " + owner + "/" + repoName}, body)
}

func (u *UI) pageRepoCommitDetail(ctx *server.Context, owner, repoName, hash string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	commit, err := u.deps.BrowseSvc.GetCommit(ctx.Request.Context(), owner, repoName, hash)
	if err != nil || commit == nil {
		return u.renderNotFound(ctx, "Commit "+hash+" not found")
	}
	var diffNode gosx.Node
	if len(commit.Parents) > 0 && u.deps.DiffSvc != nil {
		var entityFiles []service.FileDiffResponse
		if d, err := u.deps.DiffSvc.DiffRefs(ctx.Request.Context(), owner, repoName, commit.Parents[0], commit.Hash); err == nil && d != nil {
			entityFiles = d.Files
		}
		paths := u.changedBlobPaths(ctx.Request.Context(), owner, repoName, commit.Parents[0], commit.Hash, entityFiles)
		lineDiffs := u.buildFileLineDiffs(ctx.Request.Context(), owner, repoName, commit.Parents[0], commit.Hash, paths)
		if len(entityFiles) > 0 || len(lineDiffs) > 0 {
			diffNode = renderDiffModesWidget("commit-diff", entityFiles, lineDiffs)
		}
	}
	var sigDetail gosx.Node
	if commit.Verified {
		desc := "Cryptographically verified"
		if commit.QuantumResistant {
			desc = "Post-Quantum Verified via NIST FIPS 204 Hybrid Ed25519 + ML-DSA-65"
		}
		if commit.Signer != "" {
			desc += " · Signer: @" + commit.Signer
		}
		sigDetail = gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-top:0.65rem")),
			renderCommitSigBadge(*commit),
			gosx.El("span", gosx.Attrs(gosx.Attr("style", "font-size:0.8rem;color:var(--muted-fg)")), gosx.Text(desc)),
		)
	}
	body := gosx.Fragment(
		u.renderRepoBanner(ctx.Request, repo, "commits"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
					gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.25rem")), gosx.Text(strings.Split(strings.TrimSpace(commit.Message), "\n")[0])),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text(commit.Hash)),
				),
				gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.5rem 0 0;color:var(--muted-fg);font-size:0.86rem")), gosx.Text("Author: "+commit.Author)),
				sigDetail,
			),
			diffNode,
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Commit " + shortHash(hash) + " · " + owner + "/" + repoName}, body)
}

func (u *UI) pageRepoCompare(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	baseRef := strings.TrimSpace(ctx.Request.URL.Query().Get("base"))
	headRef := strings.TrimSpace(ctx.Request.URL.Query().Get("head"))
	if baseRef == "" {
		baseRef = nonEmpty(repo.DefaultBranch, "main")
	}
	var diffNode gosx.Node
	if baseRef != "" && headRef != "" && u.deps.DiffSvc != nil {
		if d, err := u.deps.DiffSvc.DiffRefs(ctx.Request.Context(), owner, repoName, baseRef, headRef); err == nil && d != nil {
			paths := u.changedBlobPaths(ctx.Request.Context(), owner, repoName, baseRef, headRef, d.Files)
			lineDiffs := u.buildFileLineDiffs(ctx.Request.Context(), owner, repoName, baseRef, headRef, paths)
			diffNode = renderDiffModesWidget("compare-diff", d.Files, lineDiffs)
		} else if err != nil {
			diffNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "alert alert-error")), gosx.Text(err.Error()))
		}
	}
	body := gosx.Fragment(
		u.renderRepoBanner(ctx.Request, repo, "code"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.75rem;font-size:1.1rem")), gosx.Text("Compare Structural Entity Diff")),
				gosx.El("form", gosx.Attrs(gosx.Attr("method", "GET"), gosx.Attr("class", "row")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "base"), gosx.Attr("value", baseRef), gosx.Attr("placeholder", "base ref"), gosx.Attr("class", "input mono"), gosx.Attr("style", "width:220px"))),
					gosx.El("span", gosx.Text("..")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "head"), gosx.Attr("value", headRef), gosx.Attr("placeholder", "head ref"), gosx.Attr("class", "input mono"), gosx.Attr("style", "width:220px"))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Compare")),
				),
			),
			diffNode,
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Compare · " + owner + "/" + repoName}, body)
}

func (u *UI) pageRepoReleases(ctx *server.Context, owner, repoName string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	r := ctx.Request
	releasesAllowed := true
	if u.deps.RepoReleasesEnabled != nil {
		releasesAllowed = u.deps.RepoReleasesEnabled(r, repo)
	}
	var releases []service.Release
	if releasesAllowed && u.deps.ReleaseSvc != nil {
		releases, _ = u.deps.ReleaseSvc.List(r.Context(), repo)
	}
	tags, _ := u.deps.BrowseSvc.ListTags(r.Context(), owner, repoName)

	var releaseCards []gosx.Node
	for _, rel := range releases {
		var assetRows []gosx.Node
		for _, a := range rel.Assets {
			assetRows = append(assetRows, gosx.El("tr",
				gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", fmt.Sprintf("/api/v1/repos/%s/%s/release-assets/%d", owner, repoName, a.ID)), gosx.Attr("class", "mono"), gosx.Attr("style", "color:var(--primary);font-weight:600"), gosx.Attr("data-gosx-no-nav", "true")), gosx.Text(a.Name))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(formatBytes(a.Size)))),
				gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:0.74rem;color:var(--muted-fg)")), gosx.Text("sha256:"+shortHash(a.SHA256)))),
			))
		}
		releaseCards = append(releaseCards, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "font-size:1.05rem")), gosx.Text(rel.Name)),
					func() gosx.Node {
						if rel.Hash == "" {
							return gosx.Text("")
						}
						return gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text(shortHash(rel.Hash)))
					}(),
				),
				gosx.El("span", gosx.Attrs(gosx.Attr("style", "font-size:0.8rem;color:var(--muted-fg)")), gosx.Text(nonEmpty(rel.Tagger, "Release"))),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded stack")),
				func() gosx.Node {
					if strings.TrimSpace(rel.Message) == "" {
						return gosx.Text("")
					}
					return u.renderMarkdownHTML(r.Context(), owner, repoName, nonEmpty(repo.DefaultBranch, "main"), rel.Message)
				}(),
				func() gosx.Node {
					if len(assetRows) == 0 {
						return gosx.Text("")
					}
					return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Assets (%d)", len(assetRows))))),
						gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(assetRows...))),
					)
				}(),
			),
		))
	}

	var tagRows []gosx.Node
	for _, t := range tags {
		tagRows = append(tagRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(t.Name))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge mono")), gosx.Text(shortHash(t.Hash)))),
			gosx.El("td", gosx.Text(t.Message)),
		))
	}

	body := gosx.Fragment(
		u.renderRepoBanner(r, repo, "releases"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top stack")),
			func() gosx.Node {
				if len(releaseCards) > 0 {
					return gosx.Fragment(releaseCards...)
				}
				return gosx.Text("")
			}(),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
					gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("All Tags (%d)", len(tags)))),
				),
				func() gosx.Node {
					if len(tagRows) == 0 && len(releaseCards) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")), gsxEmptyState("No tags or releases yet", "Push a signed Git or Graft tag (graft tag -s v1.0.0) to publish a release.", "Back to Code", "/"+owner+"/"+repoName))
					}
					if len(tagRows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg)")), gosx.Text("All tags are listed as releases above."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(tagRows...)))
				}(),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Releases · " + owner + "/" + repoName}, body)
}

func (u *UI) pageRepoForksOrStars(ctx *server.Context, owner, repoName, mode string) gosx.Node {
	repo, errNode, ok := u.resolveReadableRepo(ctx, owner, repoName)
	if !ok {
		return errNode
	}
	var rows []gosx.Node
	if mode == "forks" && u.deps.DB != nil {
		forks, _ := u.deps.DB.ListRepositoryForksPage(ctx.Request.Context(), repo.ID, 50, 0)
		for _, f := range forks {
			if f.IsPrivate {
				if u.deps.CanReadRepo == nil {
					continue
				}
				if _, canRead := u.deps.CanReadRepo(ctx.Request, f.OwnerName, f.Name); !canRead {
					continue
				}
			}
			rows = append(rows, gosx.El("tr", gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+f.OwnerName+"/"+f.Name), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text(f.OwnerName+"/"+f.Name)))))
		}
	} else if u.deps.DB != nil {
		stars, _ := u.deps.DB.ListRepoStargazersPage(ctx.Request.Context(), repo.ID, 50, 0)
		for _, usr := range stars {
			rows = append(rows, gosx.El("tr", gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+usr.Username), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text("@"+usr.Username)))))
		}
	}
	title := "Forks"
	if mode == "stargazers" {
		title = "Stargazers"
	}
	body := gosx.Fragment(
		u.renderRepoBanner(ctx.Request, repo, "code"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container spacer-top")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(title))),
				func() gosx.Node {
					if len(rows) == 0 {
						return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")), gosx.Text("No "+strings.ToLower(title)+" yet."))
					}
					return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")), gosx.El("tbody", gosx.Fragment(rows...)))
				}(),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: title + " · " + owner + "/" + repoName}, body)
}

func shortEntityKind(kind string) string {
	switch strings.ToLower(kind) {
	case "function", "func":
		return "fn"
	case "method":
		return "mth"
	case "type", "struct":
		return "typ"
	case "interface":
		return "ifc"
	default:
		if len(kind) > 3 {
			return kind[:3]
		}
		return kind
	}
}

func renderEntityDiffFiles(files []service.FileDiffResponse) gosx.Node {
	if len(files) == 0 {
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")), gosx.Text("No semantic entity changes detected."))
	}
	var cards []gosx.Node
	for _, f := range files {
		var changeNodes []gosx.Node
		// Filter out noisy interstitial/between whitespace fillers when real declarations exist.
		var displayChanges []service.EntityChangeInfo
		for _, ch := range f.Changes {
			kLower := strings.ToLower(ch.Key)
			ent := ch.After
			if ent == nil {
				ent = ch.Before
			}
			isFiller := strings.HasPrefix(kLower, "between:") ||
				strings.Contains(kLower, "interstitial") ||
				(ent != nil && strings.EqualFold(ent.Kind, "interstitial"))
			if isFiller {
				continue
			}
			displayChanges = append(displayChanges, ch)
		}
		if len(displayChanges) == 0 {
			displayChanges = f.Changes
		}
		for _, ch := range displayChanges {
			badgeCls := "badge"
			switch ch.Type {
			case "added":
				badgeCls = "badge badge-success"
			case "removed":
				badgeCls = "badge badge-danger"
			case "modified":
				badgeCls = "badge badge-warning"
			}
			ent := ch.After
			if ent == nil {
				ent = ch.Before
			}
			name := ch.Key
			kind := "entity"
			sig := ""
			if ent != nil {
				name = nonEmpty(ent.Name, ch.Key)
				kind = nonEmpty(ent.Kind, "entity")
				sig = ent.Signature
			}
			changeNodes = append(changeNodes, gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-head")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", badgeCls)), gosx.Text(strings.ToUpper(ch.Type))),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "entity-badge entity-"+strings.ToLower(kind))), gosx.Text(kind)),
					gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(name)),
					func() gosx.Node {
						if ch.Classification == "" {
							return gosx.Text("")
						}
						return gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge"), gosx.Attr("style", "margin-left:auto")), gosx.Text(ch.Classification))
					}(),
				),
				func() gosx.Node {
					if sig == "" {
						return gosx.Text("")
					}
					return gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-body mono")), gosx.Text(sig))
				}(),
			))
		}
		cards = append(cards, gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title mono")), gosx.Text(f.Path)),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(fmt.Sprintf("%d entity changes", len(displayChanges)))),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded")), gosx.Fragment(changeNodes...)),
		))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack")), gosx.Fragment(cards...))
}
