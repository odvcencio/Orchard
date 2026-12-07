package gosxui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"m31labs.dev/mdpp"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

//go:embed static/orchard.css static/orchard.js
var staticAssets embed.FS

//go:embed gosxruntime/*.js
var gosxRuntimeAssets embed.FS

var (
	orchardCSSPath = "/_orchard/orchard.css"
	orchardJSPath  = "/_orchard/orchard.js"
)

func init() {
	if b, err := staticAssets.ReadFile("static/orchard.css"); err == nil {
		sum := sha256.Sum256(b)
		orchardCSSPath = "/_orchard/orchard.css?v=" + hex.EncodeToString(sum[:4])
	}
	if b, err := staticAssets.ReadFile("static/orchard.js"); err == nil {
		sum := sha256.Sum256(b)
		orchardJSPath = "/_orchard/orchard.js?v=" + hex.EncodeToString(sum[:4])
	}
}

// UI holds the compiled GoSX application and its in-process Orchard dependencies.
type UI struct {
	deps Deps
	app  *server.App
}

type pageOpts struct {
	Title       string
	Description string
	ActiveNav   string
	User        *models.User
}

func (u *UI) renderPage(ctx *server.Context, opts pageOpts, body gosx.Node) gosx.Node {
	title := opts.Title
	if title == "" {
		title = "Orchard — Structural Code Hosting"
	} else if !strings.Contains(title, "Orchard") {
		title = title + " · Orchard"
	}
	desc := opts.Description
	if desc == "" {
		if u.deps.HostedMode {
			desc = "Git-compatible structural code hosting: entity-level diffs and merges, PR impact analysis, semantic and AST search, automatic GitHub mirroring, and live MCP agent coordination in one static Go binary."
		} else {
			desc = "Self-hosted structural code hosting: entity-level diffs and merges, PR impact analysis, semantic and AST search, automatic GitHub mirroring, and live MCP agent coordination."
		}
	}

	user := opts.User
	if user == nil && u.deps.CurrentUser != nil && ctx != nil && ctx.Request != nil {
		user = u.deps.CurrentUser(ctx.Request)
	}

	var unreadCount int
	if user != nil && u.deps.DB != nil && ctx != nil && ctx.Request != nil {
		if n, err := u.deps.DB.CountUnreadNotifications(ctx.Request.Context(), user.ID); err == nil {
			unreadCount = n
		}
	}

	themeBootstrap := `(function(){try{var t=localStorage.getItem('orchard_theme')||'system';var d=t==='dark'||(t==='system'&&window.matchMedia('(prefers-color-scheme: dark)').matches);document.documentElement.classList.toggle('dark',d);document.documentElement.dataset.theme=t;}catch(e){}})();`

	if ctx != nil {
		ctx.SetLanguage("en")
		ctx.SetMetadata(server.Metadata{
			Title:       server.Title{Absolute: title},
			Description: desc,
		})
		ctx.AddHead(
			gosx.El("meta", gosx.Attrs(gosx.Attr("property", "og:site_name"), gosx.Attr("content", "Orchard"))),
			gosx.El("meta", gosx.Attrs(gosx.Attr("property", "og:type"), gosx.Attr("content", "website"))),
			gosx.El("meta", gosx.Attrs(gosx.Attr("property", "og:title"), gosx.Attr("content", title))),
			gosx.El("meta", gosx.Attrs(gosx.Attr("property", "og:description"), gosx.Attr("content", desc))),
			gosx.El("meta", gosx.Attrs(gosx.Attr("name", "twitter:card"), gosx.Attr("content", "summary_large_image"))),
			gosx.El("meta", gosx.Attrs(gosx.Attr("name", "twitter:title"), gosx.Attr("content", title))),
			gosx.El("meta", gosx.Attrs(gosx.Attr("name", "twitter:description"), gosx.Attr("content", desc))),
			gosx.El("link", gosx.Attrs(gosx.Attr("rel", "stylesheet"), gosx.Attr("href", orchardCSSPath))),
			ctx.InlineScript(themeBootstrap),
		)
	}

	hostedAttr := "false"
	footerVersion := "Self-hosted structural code hosting"
	if u.deps.HostedMode {
		hostedAttr = "true"
		footerVersion = "Open-source structural code hosting"
	}

	return gosx.Fragment(
		u.renderTopbar(opts.ActiveNav, user, unreadCount),
		gosx.El("main", gosx.Attrs(gosx.Attr("class", "page-main"), gosx.Attr("data-hosted-mode", hostedAttr)), body),
		gsxFooterChrome(footerVersion, u.deps.HostedMode),
		renderCommandPaletteModal(),
		renderShortcutsModal(),
		gosx.El("div", gosx.Attrs(gosx.Attr("id", "orchard-toast-stack"), gosx.Attr("class", "toast-stack"), gosx.Attr("aria-live", "polite"))),
		gosx.El("script", gosx.Attrs(gosx.Attr("src", orchardJSPath), gosx.Attr("defer", "true"))),
	)
}

func (u *UI) renderTopbar(activeNav string, user *models.User, unread int) gosx.Node {
	navLink := func(href, label, id string) gosx.Node {
		cls := ""
		if activeNav == id {
			cls = "active"
		}
		return gosx.El("a", gosx.Attrs(gosx.Attr("href", href), gosx.Attr("class", cls)), gosx.Text(label))
	}

	var authControls gosx.Node
	var mobileAuthControls gosx.Node
	if user != nil {
		notifLabel := "Inbox"
		if unread > 0 {
			notifLabel = fmt.Sprintf("Inbox (%d)", unread)
		}
		authControls = gosx.Fragment(
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/new"), gosx.Attr("class", "btn btn-sm hide-mobile")), gosx.Text("+ New")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/notifications"), gosx.Attr("class", "btn btn-ghost btn-sm hide-tablet")), gosx.Text(notifLabel)),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/dashboard"), gosx.Attr("class", "btn btn-ghost btn-sm")), gosx.Text("@"+user.Username)),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/settings"), gosx.Attr("class", "btn btn-ghost btn-sm hide-mobile")), gosx.Text("Settings")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-ghost btn-sm hide-tablet"), gosx.Attr("data-action", "logout")), gosx.Text("Sign out")),
		)
		mobileAuthControls = gosx.Fragment(
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/dashboard"), gosx.Attr("class", "mobile-drawer-link")), gosx.Text("Dashboard (@"+user.Username+")")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/new"), gosx.Attr("class", "mobile-drawer-link")), gosx.Text("+ New Repository")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/notifications"), gosx.Attr("class", "mobile-drawer-link")), gosx.Text(notifLabel)),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/settings"), gosx.Attr("class", "mobile-drawer-link")), gosx.Text("Account & Security Settings")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-danger"), gosx.Attr("style", "width:100%;margin-top:0.35rem"), gosx.Attr("data-action", "logout")), gosx.Text("Sign out")),
		)
	} else {
		authControls = gosx.Fragment(
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/login"), gosx.Attr("class", "btn btn-ghost btn-sm")), gosx.Text("Sign in")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/signup"), gosx.Attr("class", "btn btn-primary btn-sm hide-xs")), gosx.Text("Get Started")),
		)
		mobileAuthControls = gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-top:0.4rem")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/login"), gosx.Attr("class", "btn"), gosx.Attr("style", "flex:1")), gosx.Text("Sign in")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/signup"), gosx.Attr("class", "btn btn-primary"), gosx.Attr("style", "flex:1")), gosx.Text("Get Started")),
		)
	}

	return gosx.Fragment(
		gosx.El("header", gosx.Attrs(gosx.Attr("class", "topbar")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "container topbar-inner")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-ghost btn-sm btn-icon mobile-nav-toggle"), gosx.Attr("data-action", "toggle-mobile-nav"), gosx.Attr("aria-label", "Toggle navigation menu"), gosx.Attr("aria-expanded", "false"), gosx.Attr("aria-controls", "orchard-mobile-drawer")),
						iconMenu(),
					),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"), gosx.Attr("class", "brand-link")),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "brand-mark")), gosx.Text("O")),
						gosx.Text("Orchard"),
					),
					gosx.El("nav", gosx.Attrs(gosx.Attr("class", "topbar-nav"), gosx.Attr("aria-label", "Primary")),
						navLink("/explore", "Explore", "explore"),
						navLink("/search", "Search", "search"),
						navLink("/docs", "Docs", "docs"),
						navLink("/docs/languages", "Grammars", "grammars"),
						func() gosx.Node {
							if u.deps.HostedMode {
								return navLink("/pricing", "Pricing", "pricing")
							}
							return gosx.Text("")
						}(),
					),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "topbar-actions")),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "cmd-trigger"), gosx.Attr("data-action", "open-cmd"), gosx.Attr("aria-label", "Quick jump")),
						gosx.Text("Jump..."),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "kbd hide-tablet")), gosx.Text("Ctrl K")),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-ghost btn-sm btn-icon hide-tablet"), gosx.Attr("data-action", "toggle-shortcuts"), gosx.Attr("title", "Keyboard shortcuts (?)"), gosx.Attr("aria-label", "Keyboard shortcuts")),
						iconKeys(),
					),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-ghost btn-sm"), gosx.Attr("data-action", "toggle-theme"), gosx.Attr("aria-label", "Toggle color theme")),
						iconTheme(),
						gosx.El("span", gosx.Attrs(gosx.Attr("data-theme-label", "1"), gosx.Attr("class", "hide-xs")), gosx.Text("Theme")),
					),
					authControls,
				),
			),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("id", "orchard-mobile-drawer"), gosx.Attr("class", "mobile-drawer"), gosx.Attr("aria-hidden", "true")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "container mobile-drawer-inner")),
				gosx.El("nav", gosx.Attrs(gosx.Attr("class", "mobile-drawer-nav"), gosx.Attr("aria-label", "Mobile navigation")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/explore"), gosx.Attr("class", "mobile-drawer-link")), gosx.Text("Explore Repositories")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/search"), gosx.Attr("class", "mobile-drawer-link")), gosx.Text("Global Search")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs"), gosx.Attr("class", "mobile-drawer-link")), gosx.Text("Documentation")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/languages"), gosx.Attr("class", "mobile-drawer-link")), gosx.Text("Grammar Playground")),
					func() gosx.Node {
						if u.deps.HostedMode {
							return gosx.El("a", gosx.Attrs(gosx.Attr("href", "/pricing"), gosx.Attr("class", "mobile-drawer-link")), gosx.Text("Pricing"))
						}
						return gosx.Text("")
					}(),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "mobile-drawer-sep"))),
				mobileAuthControls,
			),
		),
	)
}

func renderCommandPaletteModal() gosx.Node {
	return gosx.El("div", gosx.Attrs(gosx.Attr("id", "orchard-cmd-backdrop"), gosx.Attr("class", "cmd-backdrop"), gosx.Attr("role", "dialog"), gosx.Attr("aria-modal", "true"), gosx.Attr("aria-label", "Command Palette")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "cmd-modal")),
			gosx.El("input", gosx.Attrs(gosx.Attr("id", "orchard-cmd-input"), gosx.Attr("class", "cmd-input"), gosx.Attr("type", "search"), gosx.Attr("placeholder", "Jump to page, repo section, search Orchard, or toggle theme... (↑↓ Enter)"), gosx.Attr("autocomplete", "off"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("id", "orchard-cmd-list"), gosx.Attr("class", "cmd-list"))),
		),
	)
}

func renderShortcutsModal() gosx.Node {
	row := func(keys, desc string) gosx.Node {
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "shortcut-row")),
			gosx.El("span", gosx.Text(desc)),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "kbd")), gosx.Text(keys)),
		)
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("id", "orchard-shortcuts-backdrop"), gosx.Attr("class", "cmd-backdrop"), gosx.Attr("role", "dialog"), gosx.Attr("aria-modal", "true"), gosx.Attr("aria-label", "Keyboard Shortcuts")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "cmd-modal")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("strong", gosx.Text("Keyboard Shortcuts")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "kbd")), gosx.Text("Esc to close")),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded stack"), gosx.Attr("style", "gap:0.45rem")),
				row("Ctrl K / ⌘ K", "Open Command Palette"),
				row("/", "Global Search"),
				row("?", "Toggle Keyboard Shortcuts"),
				row("g c", "Repository: Code"),
				row("g p", "Repository: Pull Requests"),
				row("g i", "Repository: Issues"),
				row("g a", "Repository: Agents Live Relay"),
				row("g g", "Repository: 3D Call Graph"),
				row("g b", "Repository: Branches"),
				row("g s", "Repository: Settings"),
				row("Ctrl S / ⌘ S", "Commit in Code Editor"),
			),
		),
	)
}

// renderRepoBanner renders the shared repository header, clone/graft copy button,
// dynamic bespoke grammar status badge, and tabbed workbench navigation.
func (u *UI) renderRepoBanner(r *http.Request, repo *models.Repository, activeTab string) gosx.Node {
	owner := repo.OwnerName
	name := repo.Name
	base := "/" + owner + "/" + name
	defaultBranch := repo.DefaultBranch
	if defaultBranch == "" {
		defaultBranch = "main"
	}

	starCount := repo.StarCount
	starred := false
	var openPRs, openIssues, activeAgents int
	reqCtx := r.Context()
	signedInUser := u.currentUser(r)

	var wg sync.WaitGroup
	if u.deps.DB != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c, err := u.deps.DB.CountRepoStars(reqCtx, repo.ID); err == nil {
				starCount = c
			}
			if signedInUser != nil {
				if ok, err := u.deps.DB.IsRepoStarred(reqCtx, repo.ID, signedInUser.ID); err == nil {
					starred = ok
				}
			}
		}()
	}
	if u.deps.PRSvc != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if prs, err := u.deps.PRSvc.List(reqCtx, repo.ID, "open", 1, 50); err == nil {
				openPRs = len(prs)
			}
		}()
	}
	if u.deps.IssueSvc != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if issues, err := u.deps.IssueSvc.List(reqCtx, repo.ID, "open", 1, 50); err == nil {
				openIssues = len(issues)
			}
		}()
	}
	if u.deps.RepoSvc != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if cs, err := u.deps.RepoSvc.GetRepoCoordStatus(reqCtx, owner, name); err == nil && cs != nil {
				activeAgents = len(cs.AgentFeeds)
			}
		}()
	}
	wg.Wait()

	var grammarBadge gosx.Node
	if u.deps.GrammarRegistry != nil {
		regs := u.deps.GrammarRegistry.GetRegistrations(owner, name)
		var validNames []string
		for _, reg := range regs {
			if reg != nil && reg.Valid {
				validNames = append(validNames, reg.Name+" ("+strings.Join(reg.FileExtensions, ",")+")")
			}
		}
		if len(validNames) > 0 {
			grammarBadge = gosx.El("a", gosx.Attrs(
				gosx.Attr("href", base+"/settings#grammars"),
				gosx.Attr("class", "badge badge-bespoke"),
				gosx.Attr("title", "Dynamic bespoke tree-sitter grammar discovered in repository"),
			), gosx.Text("Bespoke Grammar: "+strings.Join(validNames, " · ")))
		}
	}

	visBadge := gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text("Public"))
	if repo.IsPrivate {
		visBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-warning")), gosx.Text("Private"))
	}

	baseOrigin := strings.TrimRight(u.deps.BaseURL, "/")
	if baseOrigin == "" {
		baseOrigin = "http://" + r.Host
	}
	cloneURL := baseOrigin + "/graft/" + owner + "/" + name
	gitCloneURL := baseOrigin + "/git/" + owner + "/" + name + ".git"

	tab := func(href, label, id string, count int) gosx.Node {
		cls := "repo-tab"
		if activeTab == id {
			cls += " active"
		}
		children := []gosx.Node{gosx.Text(label)}
		if count > 0 {
			children = append(children, gosx.El("span", gosx.Attrs(gosx.Attr("class", "tab-count")), gosx.Text(fmt.Sprintf("%d", count))))
		}
		return gosx.El("a", gosx.Attrs(gosx.Attr("href", href), gosx.Attr("class", cls)), gosx.Fragment(children...))
	}

	starLabel := fmt.Sprintf("Star (%d)", starCount)
	if starred {
		starLabel = fmt.Sprintf("Starred (%d)", starCount)
	}

	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "repo-banner"), gosx.Attr("data-repo-base", base), gosx.Attr("data-repo-slug", owner+"/"+name)),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "container")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "repo-header-row")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "repo-breadcrumb")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+owner)), gosx.Text(owner)),
						gosx.El("span", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg)")), gosx.Text("/")),
						gosx.El("a", gosx.Attrs(gosx.Attr("href", base)), gosx.Text(name)),
					),
					visBadge,
					grammarBadge,
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("a", gosx.Attrs(
						gosx.Attr("href", base+"#code-intelligence"),
						gosx.Attr("class", "btn btn-sm btn-ghost"),
						gosx.Attr("title", "Semantic search, AST grep, and context packing"),
					), gosx.Text("Search Code")),
					gosx.El("button", gosx.Attrs(
						gosx.Attr("type", "button"),
						gosx.Attr("class", "btn btn-sm"),
						gosx.Attr("data-copy", "git clone "+gitCloneURL),
						gosx.Attr("title", "Copy standard Git HTTPS clone command"),
					), gosx.Text("Copy git clone")),
					gosx.El("button", gosx.Attrs(
						gosx.Attr("type", "button"),
						gosx.Attr("class", "btn btn-sm btn-ghost"),
						gosx.Attr("data-copy", "graft clone "+cloneURL),
						gosx.Attr("title", "Copy Graft clone command"),
					), gosx.Text("Graft")),
					gosx.El("button", gosx.Attrs(
						gosx.Attr("type", "button"),
						gosx.Attr("class", "btn btn-sm"),
						gosx.Attr("data-star-repo", owner+"/"+name),
						gosx.Attr("data-starred", fmt.Sprintf("%v", starred)),
					), gosx.Text(starLabel)),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", base+"/forks"), gosx.Attr("class", "btn btn-sm")), gosx.Text("Forks")),
				),
			),
			func() gosx.Node {
				if strings.TrimSpace(repo.Description) == "" {
					return gosx.Text("")
				}
				return gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.85rem;font-size:0.88rem;color:var(--muted-fg)")), gosx.Text(repo.Description))
			}(),
			gosx.El("nav", gosx.Attrs(gosx.Attr("class", "repo-tabs"), gosx.Attr("aria-label", "Repository sections")),
				tab(base, "Code", "code", 0),
				tab(base+"/pulls", "Pull Requests", "pulls", openPRs),
				tab(base+"/issues", "Issues", "issues", openIssues),
				tab(base+"/agents", "Agents", "agents", activeAgents),
				tab(base+"/graph/"+defaultBranch, "3D Call Graph", "graph", 0),
				tab(base+"/commits", "Commits", "commits", 0),
				tab(base+"/actions", "Actions", "actions", 0),
				tab(base+"/releases", "Releases", "releases", 0),
				tab(base+"/settings", "Settings", "settings", 0),
			),
		),
	)
}

func (u *UI) currentUser(r *http.Request) *models.User {
	if u.deps.CurrentUser == nil || r == nil {
		return nil
	}
	return u.deps.CurrentUser(r)
}

// ── Server-Side Syntax Highlighting Renderer ─────────────────────────────────

func captureClass(capture string) string {
	switch capture {
	case "variable.builtin":
		return "tok-constant"
	}
	root := capture
	if dot := strings.IndexByte(capture, '.'); dot >= 0 {
		root = capture[:dot]
	}
	switch root {
	case "keyword", "conditional", "repeat", "include", "exception":
		return "tok-keyword"
	case "string", "character", "escape":
		return "tok-string"
	case "comment":
		return "tok-comment"
	case "function", "method", "constructor":
		return "tok-function"
	case "type":
		return "tok-type"
	case "number", "float", "boolean":
		return "tok-number"
	case "operator":
		return "tok-operator"
	case "punctuation":
		return "tok-punctuation"
	case "constant", "label", "symbol":
		return "tok-constant"
	case "namespace", "module":
		return "tok-namespace"
	case "tag":
		return "tok-tag"
	case "attribute":
		return "tok-attribute"
	case "property", "field":
		return "tok-property"
	case "variable", "parameter":
		return "tok-variable"
	default:
		return ""
	}
}

// renderHighlightedSourceHTML converts raw source bytes + gotreesitter HighlightRanges
// into safe syntax-highlighted HTML with zero client JS highlighter overhead.
func renderHighlightedSourceHTML(src []byte, ranges []service.HighlightRange) string {
	if len(src) == 0 {
		return ""
	}
	if len(ranges) == 0 {
		return html.EscapeString(string(src))
	}
	sorted := make([]service.HighlightRange, len(ranges))
	copy(sorted, ranges)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].StartByte != sorted[j].StartByte {
			return sorted[i].StartByte < sorted[j].StartByte
		}
		return sorted[i].EndByte > sorted[j].EndByte
	})

	var b strings.Builder
	b.Grow(len(src) * 2)
	pos := uint32(0)
	limit := uint32(len(src))
	for _, r := range sorted {
		if r.StartByte < pos || r.EndByte <= r.StartByte || r.EndByte > limit {
			continue
		}
		if r.StartByte > pos {
			b.WriteString(html.EscapeString(string(src[pos:r.StartByte])))
		}
		cls := captureClass(r.Capture)
		chunk := html.EscapeString(string(src[r.StartByte:r.EndByte]))
		if cls != "" {
			b.WriteString(`<span class="`)
			b.WriteString(cls)
			b.WriteString(`">`)
			b.WriteString(chunk)
			b.WriteString(`</span>`)
		} else {
			b.WriteString(chunk)
		}
		pos = r.EndByte
	}
	if pos < limit {
		b.WriteString(html.EscapeString(string(src[pos:])))
	}
	return b.String()
}

// renderCodeTable renders a full line-numbered, syntax-highlighted code viewer table.
func renderCodeTable(src []byte, ranges []service.HighlightRange) gosx.Node {
	// Split highlights cleanly per line by walking bytes and closing/reopening spans on '\n'.
	highlighted := renderHighlightedSourceHTML(src, ranges)
	// Ensure spans never cross table rows by highlighting line-by-line from byte ranges.
	lines := splitHighlightedLines(src, ranges)
	if len(lines) == 0 && highlighted != "" {
		lines = strings.Split(highlighted, "\n")
	}

	var rows strings.Builder
	rows.WriteString(`<table class="code-table"><tbody>`)
	for i, lineHTML := range lines {
		ln := i + 1
		fmt.Fprintf(&rows, `<tr id="L%d"><td class="code-ln"><a href="#L%d">%d</a></td><td class="code-src">%s</td></tr>`, ln, ln, ln, lineHTML)
	}
	rows.WriteString(`</tbody></table>`)
	return gosx.RawHTML(rows.String())
}

func splitHighlightedLines(src []byte, ranges []service.HighlightRange) []string {
	if len(src) == 0 {
		return []string{""}
	}
	sorted := make([]service.HighlightRange, len(ranges))
	copy(sorted, ranges)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].StartByte != sorted[j].StartByte {
			return sorted[i].StartByte < sorted[j].StartByte
		}
		return sorted[i].EndByte > sorted[j].EndByte
	})

	// Build line start/end byte offsets.
	type lineSpan struct{ start, end uint32 }
	var spans []lineSpan
	lineStart := uint32(0)
	for i, ch := range src {
		if ch == '\n' {
			end := uint32(i)
			if end > lineStart && src[end-1] == '\r' {
				end--
			}
			spans = append(spans, lineSpan{start: lineStart, end: end})
			lineStart = uint32(i + 1)
		}
	}
	if int(lineStart) < len(src) || len(spans) == 0 {
		spans = append(spans, lineSpan{start: lineStart, end: uint32(len(src))})
	}

	out := make([]string, len(spans))
	rIdx := 0
	for li, ls := range spans {
		var b strings.Builder
		pos := ls.start
		for rIdx < len(sorted) && sorted[rIdx].EndByte <= ls.start {
			rIdx++
		}
		for j := rIdx; j < len(sorted); j++ {
			r := sorted[j]
			if r.StartByte >= ls.end {
				break
			}
			s := max(r.StartByte, pos)
			e := min(r.EndByte, ls.end)
			if e <= s {
				continue
			}
			if s > pos {
				b.WriteString(html.EscapeString(string(src[pos:s])))
			}
			cls := captureClass(r.Capture)
			chunk := html.EscapeString(string(src[s:e]))
			if cls != "" {
				b.WriteString(`<span class="`)
				b.WriteString(cls)
				b.WriteString(`">`)
				b.WriteString(chunk)
				b.WriteString(`</span>`)
			} else {
				b.WriteString(chunk)
			}
			pos = e
		}
		if pos < ls.end {
			b.WriteString(html.EscapeString(string(src[pos:ls.end])))
		}
		out[li] = b.String()
	}
	return out
}

// renderMarkdownHTML renders Markdown++ to safe HTML via pure-Go mdpp,
// highlighting fenced code blocks in-process using Orchard's dynamic bespoke grammar engine.
func (u *UI) renderMarkdownHTML(ctx context.Context, owner, repo, ref, md string) gosx.Node {
	if strings.TrimSpace(md) == "" {
		return gosx.Text("")
	}
	rendered := mdpp.RenderString(md)
	if rendered == "" {
		return gosx.El("pre", gosx.Attrs(gosx.Attr("class", "prose")), gosx.Text(md))
	}
	// Highlight any <pre><code class="language-XYZ">...</code></pre> blocks server-side via HighlightInRepo!
	if u.deps.HighlightSvc != nil {
		rendered = u.highlightRenderedCodeBlocks(ctx, owner, repo, ref, rendered)
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "prose")), gosx.RawHTML(rendered))
}

func (u *UI) highlightRenderedCodeBlocks(ctx context.Context, owner, repo, ref, htmlDoc string) string {
	const prefix = `<pre><code class="language-`
	if !strings.Contains(htmlDoc, prefix) {
		return htmlDoc
	}
	var out bytes.Buffer
	rest := htmlDoc
	for {
		idx := strings.Index(rest, prefix)
		if idx < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:idx])
		afterPrefix := rest[idx+len(prefix):]
		quoteEnd := strings.IndexByte(afterPrefix, '"')
		if quoteEnd < 0 {
			out.WriteString(rest[idx:])
			break
		}
		langName := afterPrefix[:quoteEnd]
		tagEnd := strings.Index(afterPrefix[quoteEnd:], ">")
		if tagEnd < 0 {
			out.WriteString(rest[idx:])
			break
		}
		codeStart := quoteEnd + tagEnd + 1
		closeIdx := strings.Index(afterPrefix[codeStart:], "</code></pre>")
		if closeIdx < 0 {
			out.WriteString(rest[idx:])
			break
		}
		rawCode := html.UnescapeString(afterPrefix[codeStart : codeStart+closeIdx])
		hl := u.deps.HighlightSvc.HighlightByLangInRepo(ctx, owner, repo, ref, langName, []byte(rawCode))
		out.WriteString(`<pre><code class="language-` + html.EscapeString(langName) + `">`)
		if len(hl.Highlights) > 0 {
			out.WriteString(renderHighlightedSourceHTML([]byte(rawCode), hl.Highlights))
		} else {
			out.WriteString(html.EscapeString(rawCode))
		}
		out.WriteString(`</code></pre>`)
		rest = afterPrefix[codeStart+closeIdx+len("</code></pre>"):]
	}
	return out.String()
}

func relativeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.Format("Jan 2, 2006")
	}
}

func shortHash(h string) string {
	if len(h) <= 10 {
		return h
	}
	return h[:10]
}
