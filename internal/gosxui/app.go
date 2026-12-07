package gosxui

import (
	"io/fs"
	"net/http"
	"strings"

	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

// New builds the complete pure-Go GoSX v0.62.0 web application handler for
// Orchard, serving SSR pages, compiled .gsx components, GoSX Scene3D WebGPU/WebGL
// scenes, GoSX navigation, and embedded static Graph Calm assets out of one binary.
func New(deps Deps) http.Handler {
	app := server.New()
	app.EnableGzip()
	app.EnableNavigation()

	u := &UI{
		deps: deps,
		app:  app,
	}

	// Public & Marketing pages
	app.Page("GET /{$}", u.pageHome)
	app.Page("GET /pricing", u.pagePricing)
	app.Page("GET /explore", u.pageExplore)
	app.Page("GET /search", u.pageSearch)
	app.Page("GET /login", u.pageLogin)
	app.Page("GET /signup", u.pageSignup)

	// Docs suite + Live Bespoke Grammar Playground
	app.Page("GET /docs", func(ctx *server.Context) gosx.Node { return u.pageDocs(ctx, "index") })
	app.Page("GET /docs/{section}", func(ctx *server.Context) gosx.Node {
		return u.pageDocs(ctx, ctx.Request.PathValue("section"))
	})

	// Authenticated app pages
	app.Page("GET /dashboard", u.pageDashboard)
	app.Page("GET /new", u.pageNewRepo)
	app.Page("GET /new/org", u.pageNewOrg)
	app.Page("GET /notifications", u.pageNotifications)
	app.Page("GET /settings", u.pageSettings)
	app.Page("GET /pulls", func(ctx *server.Context) gosx.Node { return u.pageGlobalInbox(ctx, "pulls") })
	app.Page("GET /issues", func(ctx *server.Context) gosx.Node { return u.pageGlobalInbox(ctx, "issues") })

	// Method-agnostic catch-all dispatcher for /{owner}, /{owner}/{repo}, and all repo sub-routes.
	// Note: GoSX registers /gosx/* and /_gosx/* on the same mux; ServeMux ranks
	// fixed prefixes strictly ahead of "/{path...}".
	app.Page("/{path...}", u.dispatchDynamicPath)

	app.SetNotFound(func(ctx *server.Context) gosx.Node {
		return u.renderNotFound(ctx, "The page you requested does not exist.")
	})

	// Serve embedded static Graph Calm assets, GoSX Scene3D/engine runtime bundles,
	// and favicon directly before the GoSX app handler so /{path...} never shadows them.
	sub, _ := fs.Sub(staticAssets, "static")
	staticFS := http.StripPrefix("/_orchard/", http.FileServer(http.FS(sub)))
	runtimeSub, _ := fs.Sub(gosxRuntimeAssets, "gosxruntime")
	built := app.Build()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/_orchard/"):
			if r.URL.Query().Get("v") != "" {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			w.Header().Set("Vary", "Accept-Encoding")
			staticFS.ServeHTTP(w, r)
			return
		case strings.HasPrefix(r.URL.Path, "/gosx/"):
			name := strings.TrimPrefix(r.URL.Path, "/gosx/")
			if name != "" && !strings.Contains(name, "/") {
				if data, err := fs.ReadFile(runtimeSub, name); err == nil {
					w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
					w.Header().Set("Cache-Control", "public, max-age=86400, immutable")
					w.Header().Set("Vary", "Accept-Encoding")
					_, _ = w.Write(data)
					return
				}
			}
			built.ServeHTTP(w, r)
			return
		case r.URL.Path == "/favicon.ico":
			http.Redirect(w, r, "/favicon.svg", http.StatusTemporaryRedirect)
			return
		case r.URL.Path == "/favicon.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0%" stop-color="#0ea5e9"/><stop offset="100%" stop-color="#14b8a6"/></linearGradient></defs><rect width="32" height="32" rx="8" fill="url(#g)"/><text x="16" y="22" text-anchor="middle" font-family="system-ui,sans-serif" font-weight="800" font-size="18" fill="#fff">O</text></svg>`))
			return
		default:
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				rawTrimmed := strings.Trim(r.URL.Path, "/")
				if segs := strings.Split(rawTrimmed, "/"); len(segs) >= 5 && segs[2] == "raw" {
					u.serveRawFile(w, r, segs[0], segs[1], segs[3], strings.Join(segs[4:], "/"))
					return
				}
			}
			built.ServeHTTP(w, r)
		}
	})
}

func (u *UI) dispatchDynamicPath(ctx *server.Context) gosx.Node {
	if ctx.Request.Method != http.MethodGet && ctx.Request.Method != http.MethodHead {
		ctx.SetStatus(http.StatusMethodNotAllowed)
		return u.renderPage(ctx, pageOpts{Title: "Method Not Allowed"},
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "container-narrow section")),
				gsxEmptyState("Method Not Allowed", "This route accepts GET requests.", "Return Home", "/"),
			),
		)
	}
	rawPath := strings.Trim(ctx.Request.URL.Path, "/")
	if rawPath == "" {
		return u.pageHome(ctx)
	}
	parts := strings.Split(rawPath, "/")

	// Organizations
	if parts[0] == "orgs" && len(parts) >= 2 {
		return u.pageOrgProfile(ctx, parts[1], len(parts) >= 3 && parts[2] == "settings")
	}

	// Single segment -> /{owner} profile
	if len(parts) == 1 {
		return u.pageOwnerProfile(ctx, parts[0])
	}

	owner := parts[0]
	repo := parts[1]

	// /{owner}/{repo} -> Code browser root
	if len(parts) == 2 {
		return u.pageRepoCode(ctx, owner, repo, "")
	}

	section := parts[2]
	rest := parts[3:]

	switch section {
	case "code":
		return u.pageRepoCode(ctx, owner, repo, strings.Join(rest, "/"))
	case "edit":
		return u.pageRepoEdit(ctx, owner, repo, strings.Join(rest, "/"))
	case "new":
		return u.pageRepoNewFile(ctx, owner, repo, strings.Join(rest, "/"))
	case "blame":
		return u.pageRepoBlame(ctx, owner, repo, strings.Join(rest, "/"))
	case "branches":
		return u.pageRepoBranches(ctx, owner, repo)
	case "pulls":
		if len(rest) == 0 {
			return u.pageRepoPulls(ctx, owner, repo)
		}
		if rest[0] == "new" {
			return u.pageRepoNewPull(ctx, owner, repo)
		}
		if num, ok := parsePositiveInt(rest[0]); ok {
			return u.pageRepoPullDetail(ctx, owner, repo, num)
		}
	case "issues":
		if len(rest) == 0 {
			return u.pageRepoIssues(ctx, owner, repo)
		}
		if num, ok := parsePositiveInt(rest[0]); ok {
			return u.pageRepoIssueDetail(ctx, owner, repo, num)
		}
	case "agents":
		return u.pageRepoAgents(ctx, owner, repo)
	case "graph":
		ref := ""
		if len(rest) > 0 {
			ref = strings.Join(rest, "/")
		}
		return u.pageRepoGraph(ctx, owner, repo, ref)
	case "commits":
		if len(rest) == 0 {
			return u.pageRepoCommits(ctx, owner, repo)
		}
		return u.pageRepoCommitDetail(ctx, owner, repo, rest[0])
	case "compare":
		return u.pageRepoCompare(ctx, owner, repo)
	case "actions":
		if len(rest) >= 2 && rest[0] == "runs" {
			if runID, ok := parsePositiveInt64(rest[1]); ok {
				return u.pageRepoActionRunDetail(ctx, owner, repo, runID)
			}
		}
		return u.pageRepoActions(ctx, owner, repo)
	case "releases", "tags":
		return u.pageRepoReleases(ctx, owner, repo)
	case "forks":
		return u.pageRepoForksOrStars(ctx, owner, repo, "forks")
	case "stargazers":
		return u.pageRepoForksOrStars(ctx, owner, repo, "stargazers")
	case "settings":
		return u.pageRepoSettings(ctx, owner, repo)
	}

	return u.renderNotFound(ctx, "Route /"+rawPath+" was not found.")
}

func (u *UI) renderNotFound(ctx *server.Context, message string) gosx.Node {
	if ctx != nil {
		ctx.SetStatus(http.StatusNotFound)
	}
	return u.renderPage(ctx, pageOpts{Title: "Not Found"},
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container-narrow section")),
			gsxEmptyState("404 — Not Found", message, "Return Home", "/"),
		),
	)
}
