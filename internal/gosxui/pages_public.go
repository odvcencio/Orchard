package gosxui

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

const samplePlaygroundGrammarJSON = `{
  "name": "orchard_dsl",
  "file_extensions": [".odsl"],
  "extras": [{ "type": "PATTERN", "value": "\\s+" }],
  "rules": {
    "source_file": {
      "type": "REPEAT",
      "content": { "type": "SYMBOL", "name": "_stmt" }
    },
    "_stmt": {
      "type": "CHOICE",
      "members": [
        { "type": "SYMBOL", "name": "comment" },
        { "type": "SYMBOL", "name": "policy_rule" }
      ]
    },
    "comment": {
      "type": "TOKEN",
      "content": { "type": "PATTERN", "value": "//[^\\n]*" }
    },
    "policy_rule": {
      "type": "SEQ",
      "members": [
        { "type": "STRING", "value": "rule" },
        { "type": "SYMBOL", "name": "identifier" },
        { "type": "STRING", "value": "=>" },
        { "type": "CHOICE", "members": [
          { "type": "SYMBOL", "name": "string" },
          { "type": "SYMBOL", "name": "number" }
        ]}
      ]
    },
    "identifier": { "type": "PATTERN", "value": "[a-zA-Z_][a-zA-Z0-9_]*" },
    "string": { "type": "PATTERN", "value": "\"[^\"]*\"" },
    "number": { "type": "PATTERN", "value": "[0-9]+" }
  }
}`

const samplePlaygroundSource = `// Define a bespoke DSL right in your repository!
rule require_tests => "pass"
rule max_blast_radius => 12
rule allow_fast_merge => "verified"
`

func (u *UI) publicOrigin(r *http.Request) string {
	if base := strings.TrimRight(strings.TrimSpace(u.deps.BaseURL), "/"); base != "" {
		return base
	}
	if r != nil && strings.TrimSpace(r.Host) != "" {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			scheme = "https"
		}
		return scheme + "://" + strings.TrimSpace(r.Host)
	}
	if u.deps.HostedMode {
		return "https://orchard.m31labs.dev"
	}
	return "http://localhost:3000"
}

func (u *UI) pageHome(ctx *server.Context) gosx.Node {
	builtinCount := len(grammars.AllLanguages())
	dynamicCount := 0
	if u.deps.GrammarRegistry != nil {
		dynamicCount = len(u.deps.GrammarRegistry.ListAllRegistrations())
	}

	grammarHint := fmt.Sprintf("Plus %d custom languages discovered in repos", dynamicCount)
	if dynamicCount == 1 {
		grammarHint = "Plus 1 custom language discovered in repos"
	} else if dynamicCount == 0 {
		grammarHint = "Plus custom languages discovered in your repos"
	}

	heroScene := buildHeroAmbientScene()
	sceneMount := ctx.Engine(heroScene, gosx.Text(""))

	// Highlight a real Go snippet server-side for the Entity vs Line Diff showcase.
	sampleGo := `func CalculateTotal(cents int64, taxRate float64) (int64, error) {
	if taxRate < 0 {
		return 0, ErrInvalidTaxRate
	}
	return cents + int64(float64(cents)*taxRate), nil
}`
	var sampleHighlighted string
	if u.deps.HighlightSvc != nil {
		hl := u.deps.HighlightSvc.Highlight("calc.go", []byte(sampleGo))
		sampleHighlighted = renderHighlightedSourceHTML([]byte(sampleGo), hl.Highlights)
	} else {
		sampleHighlighted = sampleGo
	}

	origin := u.publicOrigin(ctx.Request)
	signedIn := u.currentUser(ctx.Request) != nil
	quickStartGit := fmt.Sprintf("git remote add orchard %s/git/you/repo.git\ngit push orchard main --tags", origin)
	var quickStartSnippet string
	if u.deps.HostedMode {
		quickStartSnippet = "# 1. Push any Git repo (mirror to GitHub in Settings)\n" +
			quickStartGit + "\n\n" +
			"# 2. Connect coding agents over MCP\n" +
			"graft push origin main --with-index\n" +
			"graft mcp serve --watch \\\n" +
			fmt.Sprintf("  --relay-url %s/graft/you/repo\n\n", origin) +
			"# 3. Or self-host the single binary in 60s\n" +
			"ORCHARD_JWT_SECRET=$(openssl rand -hex 32) \\\n" +
			"  orchard serve"
	} else {
		quickStartSnippet = "# 1. Push any Git repo (mirror to GitHub in Settings)\n" +
			quickStartGit + "\n\n" +
			"# 2. Or push with Graft + structural search index\n" +
			fmt.Sprintf("graft remote add origin %s/graft/you/repo\n", origin) +
			"graft push origin main --with-index\n\n" +
			"# 3. Connect Claude, Codex, or Cursor over MCP\n" +
			"graft mcp serve --watch \\\n" +
			fmt.Sprintf("  --relay-url %s/graft/you/repo", origin)
	}

	heroPillLabel := "Self-Hosted · Structural Code Host · Git + Graft"
	primaryCTALabel, primaryCTAHref := "Create Account", "/signup"
	secondaryCTALabel, secondaryCTAHref := "Explore Repositories", "/explore"
	subLink1Label, subLink1Href := "Documentation ->", "/docs"
	tile4Label, tile4Value, tile4Hint := "Self-Hosted Instance", "All Features Unlocked", "Unlimited private repos, semantic search, and MCP"
	ctaBadge := "Git + Graft + MCP"
	ctaTitle := "Push your first repository in 60 seconds"
	ctaBody := "Push with standard Git or Graft directly to this instance, mirror automatically to GitHub, and connect Claude, Codex, or Cursor over MCP."
	ctaButtons := gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
		gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/migrate"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Git & GitHub Mirrors")),
		gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/mcp"), gosx.Attr("class", "btn")), gosx.Text("MCP & Agents")),
		gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/cli"), gosx.Attr("class", "btn btn-ghost")), gosx.Text("CLI Reference")),
	)
	if !u.deps.HostedMode && signedIn {
		primaryCTALabel, primaryCTAHref = "Open Dashboard", "/dashboard"
		secondaryCTALabel, secondaryCTAHref = "New Repository", "/new"
	}
	if u.deps.HostedMode {
		heroPillLabel = "Git-Compatible · Structural Code Host · Single Go Binary"
		primaryCTALabel, primaryCTAHref = "Start Hosting Free", "/signup"
		secondaryCTALabel, secondaryCTAHref = "Explore Live Repos", "/explore"
		subLink1Label, subLink1Href = "Self-host in 60s ->", "/docs/self-host"
		tile4Label, tile4Value, tile4Hint = "Self-Host Ready", "1 Static Binary", "SQLite or Postgres — zero Node.js or external search DB"
		ctaBadge = "Open Source · Git + Graft + MCP"
		ctaTitle = "Start in 60 seconds — hosted or self-hosted"
		ctaBody = "Push with plain Git today, mirror automatically to GitHub, connect Claude, Codex, or Cursor over MCP, or run the entire open-source server as a single static Go binary."
		ctaButtons = gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/self-host"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Self-Host Guide")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/migrate"), gosx.Attr("class", "btn")), gosx.Text("Git & GitHub Mirrors")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/mcp"), gosx.Attr("class", "btn btn-ghost")), gosx.Text("MCP Guide")),
		)
	}

	body := gosx.Fragment(
		// ── Hero Section ───────────────────────────────────────────────────
		gosx.El("section", gosx.Attrs(gosx.Attr("class", "hero-section")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "hero-ambient-layer"), gosx.Attr("aria-hidden", "true")), sceneMount),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "hero-blobs"), gosx.Attr("aria-hidden", "true")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "hero-blob hero-blob-a"))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "hero-blob hero-blob-b"))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "hero-blob hero-blob-c"))),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "hero-bg-grid"), gosx.Attr("aria-hidden", "true"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "hero-bg-glow"), gosx.Attr("aria-hidden", "true"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "container hero-inner")),
				gsxHeroPill(heroPillLabel),
				gosx.El("h1", gosx.Attrs(gosx.Attr("class", "hero-h1")),
					gosx.Text("Code hosting that "),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "hero-gradient")), gosx.Text("understands")),
					gosx.Text(" your code"),
				),
				gosx.El("p", gosx.Attrs(gosx.Attr("class", "hero-sub")),
					gosx.Text("Review breaking signatures instead of noisy line hunks, merge functions without false conflicts, and give coding agents exact call-graph context — using standard Git or Graft, with automatic GitHub mirroring."),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "hero-cta-row")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", primaryCTAHref), gosx.Attr("class", "btn btn-primary btn-lg")), gosx.Text(primaryCTALabel)),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", secondaryCTAHref), gosx.Attr("class", "btn btn-lg")), gosx.Text(secondaryCTALabel)),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "justify-content:center;gap:1.25rem;margin-top:0.85rem;font-size:0.84rem;color:var(--muted-fg)")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", subLink1Href), gosx.Attr("style", "color:var(--muted-fg);font-weight:500")), gosx.Text(subLink1Label)),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/languages"), gosx.Attr("style", "color:var(--muted-fg);font-weight:500")), gosx.Text("Try the Grammar Playground ->")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "metrics-strip")),
					gsxMetricTile("Languages", fmt.Sprintf("%d+ Built-in", builtinCount), grammarHint),
					gsxMetricTile("Zero Lock-In", "Git + Graft", "Plain git push + automatic GitHub push mirrors"),
					gsxMetricTile("Structural Engine", "Entity-Level", "AST diffs, 3-way merges, Semver & GRAFTOWNERS"),
					gsxMetricTile(tile4Label, tile4Value, tile4Hint),
				),
			),
		),

		// ── Entity Diff vs Line Diff Interactive Demo ──────────────────────
		gosx.El("section", gosx.Attrs(gosx.Attr("class", "section")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "container")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "section-head")),
					gosx.El("h2", gosx.Text("Two ways to see the same change")),
					gosx.El("p", gosx.Text("Line diffs make you reconstruct intent from raw characters. Orchard shows breaking signatures, impacted callers, cross-file moves, and automatic Semver bumps.")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "diff-compare-grid")),
					// Line diff card
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text("billing/calc.go")),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text("Line Diff · 2 hunks")),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("style", "padding:0.75rem 0")),
							diffDemoLine("ctx", " ", "// Package billing computes order totals and receipts."),
							diffDemoLine("del", "-", "func CalculateTotal(cents int64) int64 {"),
							diffDemoLine("del", "-", "  return cents"),
							diffDemoLine("del", "-", "}"),
							diffDemoLine("add", "+", "func CalculateTotal(cents int64, taxRate float64) (int64, error) {"),
							diffDemoLine("add", "+", "  if taxRate < 0 { return 0, ErrInvalidTaxRate }"),
							diffDemoLine("add", "+", "  return cents + int64(float64(cents)*taxRate), nil"),
							diffDemoLine("add", "+", "}"),
							diffDemoLine("ctx", " ", "@@ -34,0 +40,6 @@"),
							diffDemoLine("add", "+", "func FormatReceipt(cents int64) string { ... }"),
							diffDemoLine("add", "+", "func ApplyDiscount(cents, pct int64) int64 { ... }"),
						),
					),
					// Entity diff card
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "card"), gosx.Attr("style", "border-color:var(--primary)")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text("billing/calc.go")),
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text("Entity Diff · Semver MAJOR")),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded stack")),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-card risk-high")),
								gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-head")),
									gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-danger")), gosx.Text("Breaking Signature")),
									gosx.El("span", gosx.Attrs(gosx.Attr("class", "entity-badge entity-function")), gosx.Text("func")),
									gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text("CalculateTotal")),
									gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-warning"), gosx.Attr("style", "margin-left:auto")), gosx.Text("4 callers impacted")),
								),
								gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-body")),
									gosx.El("pre", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0;font-size:0.78rem;overflow-x:auto")), gosx.RawHTML(sampleHighlighted)),
								),
							),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-card")),
								gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-head")),
									gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text("Moved + Edited")),
									gosx.El("span", gosx.Attrs(gosx.Attr("class", "entity-badge entity-function")), gosx.Text("func")),
									gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text("FormatReceipt")),
									gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge"), gosx.Attr("style", "margin-left:auto")), gosx.Text("from invoice.go")),
								),
							),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-card")),
								gosx.El("div", gosx.Attrs(gosx.Attr("class", "entity-change-head")),
									gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success")), gosx.Text("Added")),
									gosx.El("span", gosx.Attrs(gosx.Attr("class", "entity-badge entity-function")), gosx.Text("func")),
									gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text("ApplyDiscount")),
									gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge"), gosx.Attr("style", "margin-left:auto")), gosx.Text("Non-breaking · 0 conflicts")),
								),
							),
						),
					),
				),
			),
		),

		// ── Features Grid (Strict .gsx Components) ─────────────────────────
		gosx.El("section", gosx.Attrs(gosx.Attr("class", "section section-subtle")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "container")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "section-head")),
					gosx.El("h2", gosx.Text("Built for humans reviewing code and agents writing it")),
					gosx.El("p", gosx.Text("Every workflow — diffs, merges, code ownership, search, and MCP context — runs on one live symbol graph.")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "feature-grid")),
					gsxFeatureCard("Structural Merge", "Entity-Level Diffs & Merges", "Two edits to different functions in the same file merge cleanly with zero false conflicts. Entity Blame and lineage follow functions across renames and file moves.", "blue"),
					gsxFeatureCard("Pull Requests", "PR Impact & Structural Merge Gates", "Surface breaking signatures, affected callers, duplicate code, and automatic Semver bumps — then enforce GRAFTOWNERS entity approvals, dead-code checks, and signed commits.", "amber"),
					gsxFeatureCard("Code Intelligence", "Semantic Search, AST Grep & Context", "Search by natural language or structural AST patterns, trace callers across files, and pack token-budgeted context bundles for reviewers and coding agents.", "indigo"),
					gsxFeatureCard("Agent Coordination", "Live Multi-Agent Relay & 3D Graphs", "Connect Claude, Codex, and Cursor with scoped MCP tokens, real-time agent activity feeds, speculative merge queues, and interactive 3D call graphs.", "sky"),
					gsxFeatureCard("Zero Lock-In", "Git-Compatible + GitHub Push Mirrors", "Keep using standard Git over HTTPS or SSH alongside Graft. Configure automatic server-side Push Mirrors so Orchard is your primary forge while GitHub stays synced.", "cyan"),
					gsxFeatureCard("Built to Last", "Custom Languages & Post-Quantum Security", "Drop any tree-sitter grammar in your repo for instant syntax highlighting, backed by FIPS 203/204 hybrid TLS, ML-DSA-65 signed commits and webhooks, and Passkeys.", "green"),
				),
			),
		),

		// ── Agent Quick-Connect & Self-Host CTA ────────────────────────────
		gosx.El("section", gosx.Attrs(gosx.Attr("class", "section")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "container")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded"), gosx.Attr("style", "padding:2rem")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2"), gosx.Attr("style", "align-items:center")),
						gosx.El("div",
							gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text(ctaBadge)),
							gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0.75rem 0 0.5rem")), gosx.Text(ctaTitle)),
							gosx.El("p", gosx.Attrs(gosx.Attr("style", "color:var(--muted-fg);margin:0 0 1.25rem")), gosx.Text(ctaBody)),
							ctaButtons,
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "code-frame"), gosx.Attr("style", "min-width:0")),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "code-toolbar"), gosx.Attr("style", "position:static")),
								gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text("Quick Start")),
								gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-copy", quickStartGit)), gosx.Text("Copy git push")),
							),
							gosx.El("pre", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0;padding:1rem;font-size:0.78rem;line-height:1.55;overflow-x:auto")),
								gosx.Text(quickStartSnippet),
							),
						),
					),
				),
			),
		),
	)

	return u.renderPage(ctx, pageOpts{Title: "Orchard — Code Hosting That Understands Your Code", ActiveNav: "home"}, body)
}

func diffDemoLine(kind, sign, text string) gosx.Node {
	cls := "diff-line-row diff-line-ctx"
	if kind == "add" {
		cls = "diff-line-row diff-line-add"
	} else if kind == "del" {
		cls = "diff-line-row diff-line-del"
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", cls)),
		gosx.El("span", gosx.Attrs(gosx.Attr("style", "width:14px;flex-shrink:0;user-select:none")), gosx.Text(sign)),
		gosx.El("span", gosx.Text(text)),
	)
}

// ── /pricing ─────────────────────────────────────────────────────────────────

func (u *UI) pagePricing(ctx *server.Context) gosx.Node {
	if !u.deps.HostedMode {
		return u.renderNotFound(ctx, "Pricing is not enabled on self-hosted Orchard instances.")
	}
	snap := defaultBillingPlansSnapshot()
	if u.deps.BillingPlans != nil {
		snap = u.deps.BillingPlans()
	}
	signedIn := u.currentUser(ctx.Request) != nil

	var cards []gosx.Node
	for _, tier := range snap.Tiers {
		cls := "pricing-card"
		if tier.Featured {
			cls += " featured"
		}
		var bullets []gosx.Node
		for _, h := range tier.Highlights {
			bullets = append(bullets, gosx.El("li",
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "pricing-check")), gosx.Text("✓")),
				gosx.El("span", gosx.Text(h)),
			))
		}
		btnCls := "btn"
		if tier.Featured {
			btnCls = "btn btn-primary"
		}
		ctaHref := tier.CTAHref
		if ctaHref == "" {
			if signedIn {
				ctaHref = "/settings"
			} else {
				ctaHref = "/signup?plan=" + tier.ID
			}
		}
		cards = append(cards, gosx.El("article", gosx.Attrs(gosx.Attr("class", cls)),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.2rem")), gosx.Text(tier.Name)),
				func() gosx.Node {
					if tier.Badge == "" {
						return gosx.Text("")
					}
					bCls := "badge"
					if tier.Featured {
						bCls = "badge badge-primary"
					}
					return gosx.El("span", gosx.Attrs(gosx.Attr("class", bCls)), gosx.Text(tier.Badge))
				}(),
			),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.45rem 0 0;font-size:0.86rem;color:var(--muted-fg)")), gosx.Text(tier.Tagline)),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "pricing-price")),
				gosx.Text(tier.PriceLabel),
				gosx.El("span", gosx.Text(" "+tier.PricePeriod)),
			),
			gosx.El("ul", gosx.Attrs(gosx.Attr("class", "pricing-list")), gosx.Fragment(bullets...)),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", ctaHref), gosx.Attr("class", btnCls), gosx.Attr("style", "width:100%")), gosx.Text(tier.CTALabel)),
		))
	}

	enforcementMsg := "Hosted Early Access: semantic search, AST grep, context packing, PR intelligence, and multi-agent coordination are unlocked during preview."
	if snap.EnforceProEntitlements {
		enforcementMsg = fmt.Sprintf("Hosted plan limits active: Free tier includes %d semantic searches/day and %d context packs/day.", snap.FreeSemanticDailyLimit, snap.FreeContextDailyLimit)
	}

	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "section-head")),
			gsxHeroPill("Open-Source Single Binary & Hosted Tiers"),
			gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:clamp(1.9rem,4vw,2.9rem);letter-spacing:-0.03em")), gosx.Text("Calm, predictable pricing for humans and agents")),
			gosx.El("p", gosx.Text("Self-host Orchard free forever with every feature unlocked, or use hosted Orchard — replacing separate code host, semantic search, and AI PR review tools with flat per-human pricing and unlimited coding agents.")),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "alert alert-info"), gosx.Attr("style", "margin-bottom:2rem;text-align:center")),
			gosx.Text(enforcementMsg),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "pricing-grid")), gosx.Fragment(cards...)),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card spacer-top"), gosx.Attr("style", "margin-top:2.5rem")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("h3", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Capability Matrix")),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", "/docs/self-host"), gosx.Attr("class", "btn btn-sm btn-ghost")), gosx.Text("Self-Host Free Forever ->")),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "table-scroll")),
				gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
					gosx.El("thead", gosx.El("tr",
						gosx.El("th", gosx.Text("Capability")),
						gosx.El("th", gosx.Text("Free / Self-Hosted")),
						gosx.El("th", gosx.Text("Pro ($19/mo)")),
						gosx.El("th", gosx.Text("Team ($49/human seat)")),
					)),
					gosx.El("tbody",
						matrixRow("Public Repositories (Git + Graft)", "Unlimited", "Unlimited", "Unlimited"),
						matrixRow("Private Repositories", "Unlimited self-host", "Unlimited", "Unlimited"),
						matrixRow("Automatic GitHub Push Mirrors", "Included", "Included", "Included"),
						matrixRow("Entity Diffs, 3-Way Merges & Entity Blame", "Included", "Included", "Included"),
						matrixRow("206+ Built-in & Custom In-Repo Grammars", "Included", "Included", "Included + Priority Onboarding"),
						matrixRow("Hybrid Semantic Search & AST Grep", fmt.Sprintf("%d/day hosted · Unlimited self-host", snap.FreeSemanticDailyLimit), "Unlimited", "Unlimited"),
						matrixRow("Token-Budgeted MCP Context Packing", fmt.Sprintf("%d/day hosted · Unlimited self-host", snap.FreeContextDailyLimit), "Unlimited (up to 64k)", "Unlimited (up to 64k)"),
						matrixRow("PR Impact, Duplicate & Semver Analysis", "Self-host / Early Access", "Included", "Included"),
						matrixRow("Multi-Agent Coordination & Integration Queue", "Self-host", "Personal Repos", "Org-Wide · Unlimited Agents"),
						matrixRow("GRAFTOWNERS Entity Ownership & Merge Gates", "Self-host", "Personal Repos", "Org-Wide + Protected Tags"),
						matrixRow("Post-Quantum Signatures (FIPS 203/204) & Passkeys", "Included", "Included", "Org-Enforced Policies"),
					),
				),
			),
		),
	)

	return u.renderPage(ctx, pageOpts{Title: "Pricing", ActiveNav: "pricing"}, body)
}

func matrixRow(feature, free, pro, team string) gosx.Node {
	return gosx.El("tr",
		gosx.El("td", gosx.El("strong", gosx.Text(feature))),
		gosx.El("td", gosx.Text(free)),
		gosx.El("td", gosx.Text(pro)),
		gosx.El("td", gosx.Text(team)),
	)
}

func defaultBillingPlansSnapshot() BillingPlansSnapshot {
	return BillingPlansSnapshot{
		EnforceProEntitlements: false,
		FreeSemanticDailyLimit: 100,
		FreeContextDailyLimit:  50,
		Tiers: []BillingPlanTier{
			{
				ID: "free", Name: "Free & Self-Hosted", Tagline: "Full Git and Graft hosting, entity diffs, custom languages, and self-hosting with every feature unlocked.",
				PriceLabel: "$0", PricePeriod: "forever", Badge: "Open Source",
				CTALabel: "Start Hosting Free", CTAHref: "/signup",
				Highlights: []string{
					"Unlimited public repositories with standard Git, Graft, and automatic GitHub push mirrors",
					"Entity-level diffs, 3-way structural merges, entity blame, and cross-file move lineage",
					"206+ built-in languages plus automatic highlighting for custom in-repo grammars",
					"Interactive 3D call graph + self-host free forever with every feature unlocked",
				},
			},
			{
				ID: "pro", Name: "Orchard Pro", Tagline: "Unlimited private repositories, semantic search, AST grep, and PR risk analysis.",
				PriceLabel: "$19", PricePeriod: "/ month", Featured: true, Badge: "Most Popular",
				CTALabel: "Upgrade to Pro", CTAHref: "",
				Highlights: []string{
					"Unlimited private repositories with automatic GitHub mirroring and synced search indexes",
					"Unlimited hybrid semantic + keyword code search and structural AST pattern grep",
					"Unlimited token-budgeted context packing (up to 64k tokens) for local & remote MCP agents",
					"Full PR impact analysis: breaking signatures, affected callers, duplicate code, and Semver bumps",
				},
			},
			{
				ID: "team", Name: "Orchard Team", Tagline: "Flat per-human seat pricing with unlimited coding agents, entity ownership, and merge governance.",
				PriceLabel: "$49", PricePeriod: "/ human seat / mo", Badge: "Unlimited Agents",
				CTALabel: "Start Team Plan", CTAHref: "",
				Highlights: []string{
					"Everything in Pro across unlimited organization repositories and unlimited connected coding agents",
					"Shared live multi-agent coordination relay, activity feeds, and speculative merge queue",
					"Entity-level code ownership (GRAFTOWNERS), dead-code & AST lint gates, and protected tags",
					"Enforced Passkeys, post-quantum signed commits & webhooks, plus custom grammar onboarding",
				},
			},
		},
	}
}

// ── /explore ─────────────────────────────────────────────────────────────────

func (u *UI) pageExplore(ctx *server.Context) gosx.Node {
	r := ctx.Request
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	sortBy := strings.TrimSpace(r.URL.Query().Get("sort"))
	if sortBy == "" {
		sortBy = "recent"
	}

	var repos []models.Repository
	var loadErr error
	if u.deps.DB != nil {
		var list []models.Repository
		list, loadErr = u.deps.DB.ListPublicRepositoriesPage(r.Context(), sortBy, 60, 0)
		if loadErr == nil {
			for _, repo := range list {
				if q != "" {
					hay := strings.ToLower(repo.OwnerName + "/" + repo.Name + " " + repo.Description)
					if !strings.Contains(hay, strings.ToLower(q)) {
						continue
					}
				}
				repos = append(repos, repo)
			}
		}
	}

	var cards []gosx.Node
	for _, repo := range repos {
		href := "/" + repo.OwnerName + "/" + repo.Name
		var gramBadge gosx.Node
		if u.deps.GrammarRegistry != nil {
			if reg := u.deps.GrammarRegistry.GetRegistration(repo.OwnerName, repo.Name); reg != nil && reg.Valid {
				gramBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text("Grammar: "+reg.Name))
			}
		}
		cards = append(cards, gosx.El("article", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", href), gosx.Attr("style", "font-weight:700;font-size:1rem;color:var(--primary)")), gosx.Text(repo.OwnerName+"/"+repo.Name)),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gramBadge,
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(fmt.Sprintf("★ %d", repo.StarCount))),
				),
			),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.5rem 0 0.85rem;font-size:0.86rem;color:var(--muted-fg)")),
				gosx.Text(nonEmpty(repo.Description, "Git & Graft repository.")),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "font-size:0.78rem;color:var(--muted-fg)")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text("branch: "+nonEmpty(repo.DefaultBranch, "main"))),
				gosx.El("span", gosx.Text("Created "+relativeTime(repo.CreatedAt))),
			),
		))
	}

	var listNode gosx.Node
	if loadErr != nil {
		listNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "alert alert-error")),
			gosx.Text("Unable to load repositories right now. "),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", r.URL.RequestURI()), gosx.Attr("style", "color:inherit;text-decoration:underline;font-weight:600")), gosx.Text("Retry")),
		)
	} else if len(cards) == 0 {
		listNode = gsxEmptyState("No public repositories yet", "Create your first Graft or Git repository to browse entities, call graphs, and bespoke syntax highlighting.", "Create Repository", "/new")
	} else {
		listNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")), gosx.Fragment(cards...))
	}

	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "margin-bottom:1.5rem")),
			gosx.El("div",
				gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0")), gosx.Text("Explore Repositories")),
				gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.35rem 0 0;color:var(--muted-fg)")), gosx.Text("Browse public repositories with structural search, call graphs, and custom language highlighting.")),
			),
			gosx.El("form", gosx.Attrs(gosx.Attr("method", "GET"), gosx.Attr("action", "/explore"), gosx.Attr("class", "row")),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "search"), gosx.Attr("name", "q"), gosx.Attr("value", q), gosx.Attr("placeholder", "Filter repositories..."), gosx.Attr("class", "input"), gosx.Attr("style", "width:240px"))),
				gosx.El("select", gosx.Attrs(gosx.Attr("name", "sort"), gosx.Attr("class", "select"), gosx.Attr("style", "width:140px")),
					optionNode("recent", "Newest", sortBy == "recent"),
					optionNode("stars", "Most Starred", sortBy == "stars"),
				),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Filter")),
			),
		),
		listNode,
	)
	return u.renderPage(ctx, pageOpts{Title: "Explore", ActiveNav: "explore"}, body)
}

// ── /docs & /docs/{section} + Live Bespoke Grammar Playground ────────────────

func (u *UI) pageDocs(ctx *server.Context, section string) gosx.Node {
	if section == "languages" {
		return u.pageLanguagesAndPlayground(ctx)
	}

	selfHostNavLabel := "Server Configuration"
	if u.deps.HostedMode {
		selfHostNavLabel = "Self-Hosting"
	}
	nav := []struct{ id, href, label string }{
		{"index", "/docs", "Overview"},
		{"self-host", "/docs/self-host", selfHostNavLabel},
		{"concepts", "/docs/concepts", "Structural Concepts"},
		{"governance", "/docs/governance", "Governance & Security"},
		{"cli", "/docs/cli", "CLI & Sync"},
		{"api", "/docs/api", "REST API"},
		{"mcp", "/docs/mcp", "MCP & Agents"},
		{"languages", "/docs/languages", "Bespoke Grammars"},
		{"migrate", "/docs/migrate", "Migrate & Mirror"},
	}

	var navLinks []gosx.Node
	for _, n := range nav {
		cls := "tree-item"
		aCls := ""
		if n.id == section {
			aCls = "active"
		}
		navLinks = append(navLinks, gosx.El("li", gosx.Attrs(gosx.Attr("class", cls)),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", n.href), gosx.Attr("class", aCls)), gosx.Text(n.label)),
		))
	}

	docTitle, docMD := docMarkdownForSection(section, u.publicOrigin(ctx.Request), u.deps.HostedMode)
	content := u.renderMarkdownHTML(ctx.Request.Context(), "", "", "", docMD)

	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container"), gosx.Attr("style", "padding-top:1.75rem")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "workbench-grid")),
			gosx.El("aside", gosx.Attrs(gosx.Attr("class", "card")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")), gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Documentation"))),
				gosx.El("ul", gosx.Attrs(gosx.Attr("class", "tree-list")), gosx.Fragment(navLinks...)),
			),
			gosx.El("article", gosx.Attrs(gosx.Attr("class", "card card-padded"), gosx.Attr("style", "padding:1.75rem 2rem")),
				content,
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: docTitle + " · Docs", ActiveNav: "docs"}, body)
}

func (u *UI) pageLanguagesAndPlayground(ctx *server.Context) gosx.Node {
	allLangs := grammars.AllLanguages()
	sort.Slice(allLangs, func(i, j int) bool { return allLangs[i].Name < allLangs[j].Name })

	var dynamicRegs []*service.GrammarRegistration
	if u.deps.GrammarRegistry != nil {
		for _, reg := range u.deps.GrammarRegistry.ListAllRegistrations() {
			if reg == nil {
				continue
			}
			if u.deps.CanReadRepo != nil {
				if _, ok := u.deps.CanReadRepo(ctx.Request, reg.Owner, reg.Repo); !ok {
					continue
				}
			}
			dynamicRegs = append(dynamicRegs, reg)
		}
	}

	// Render initial highlighted preview server-side so it's live on first paint!
	initialHTML := samplePlaygroundSource
	if prev, err := service.PreviewBespokeGrammar(ctx.Request.Context(), "json", samplePlaygroundGrammarJSON, "", samplePlaygroundSource); err == nil && prev != nil {
		initialHTML = renderHighlightedSourceHTML([]byte(samplePlaygroundSource), prev.Highlights)
	}

	var dynRows []gosx.Node
	for _, reg := range dynamicRegs {
		status := gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success")), gosx.Text("Active"))
		if !reg.Valid {
			status = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-danger")), gosx.Text("Error: "+reg.Error))
		}
		dynRows = append(dynRows, gosx.El("tr",
			gosx.El("td", gosx.El("strong", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(reg.Name))),
			gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+reg.Owner+"/"+reg.Repo), gosx.Attr("style", "color:var(--primary)")), gosx.Text(reg.Owner+"/"+reg.Repo))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(strings.Join(reg.FileExtensions, ", ")))),
			gosx.El("td", gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(reg.SourcePath))),
			gosx.El("td", status),
		))
	}

	var builtinPills []gosx.Node
	for _, l := range allLangs {
		builtinPills = append(builtinPills, gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge"), gosx.Attr("title", strings.Join(l.Extensions, ", "))), gosx.Text(l.Name)))
	}

	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between"), gosx.Attr("style", "margin-bottom:1.5rem")),
			gosx.El("div",
				gsxHeroPill("Custom Repository Language Support"),
				gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0")), gosx.Text("Bespoke Grammars & Live Playground")),
				gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.4rem 0 0;color:var(--muted-fg);max-width:720px")),
					gosx.Text("Drop a grammar.json, grammar.js, tree-sitter.json, precompiled *.blob, or .orchard/grammars.json anywhere in your repository and Orchard highlights your custom language automatically — even synthesizing highlights.scm when none is provided."),
				),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-primary")), gosx.Text(fmt.Sprintf("%d Built-in Languages", len(allLangs)))),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text(fmt.Sprintf("%d Dynamic Repo Grammars", len(dynamicRegs)))),
			),
		),

		// Live Grammar Playground
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Live Bespoke Grammar Playground")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success")), gosx.Text("Live Compiler")),
			),
			gosx.El("form", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("method", "POST"), gosx.Attr("action", "#"), gosx.Attr("data-gosx-no-nav", "true"), gosx.Attr("data-orchard-form", "grammar-preview")),
				gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:1rem"))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")),
					gosx.El("div",
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Grammar Format")),
							gosx.El("select", gosx.Attrs(gosx.Attr("name", "format"), gosx.Attr("class", "select")),
								optionNode("json", "grammar.json (Tree-sitter JSON)", true),
								optionNode("js", "grammar.js (Tree-sitter JS DSL)", false),
							),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Grammar Definition")),
							gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "grammar"), gosx.Attr("class", "textarea mono"), gosx.Attr("rows", "14"), gosx.Attr("style", "font-size:0.78rem")), gosx.Text(samplePlaygroundGrammarJSON)),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Optional highlights.scm (leave blank to auto-synthesize!)")),
							gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "highlights"), gosx.Attr("class", "textarea mono"), gosx.Attr("rows", "4"), gosx.Attr("placeholder", "; Leave empty to auto-generate highlight queries from your grammar")), gosx.Text("")),
						),
					),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Sample Bespoke Source")),
							gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "source"), gosx.Attr("class", "textarea mono"), gosx.Attr("rows", "6"), gosx.Attr("style", "font-size:0.82rem")), gosx.Text(samplePlaygroundSource)),
						),
						gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary")), gosx.Text("Compile Grammar & Highlight Live")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "code-frame")),
							gosx.El("div", gosx.Attrs(gosx.Attr("class", "code-toolbar")),
								gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text("Live Highlighted Output")),
								gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-bespoke")), gosx.Text("Live Preview")),
							),
							gosx.El("pre", gosx.Attrs(gosx.Attr("id", "grammar-preview-output"), gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0;padding:1rem;font-size:0.82rem;overflow-x:auto")),
								gosx.RawHTML(initialHTML),
							),
						),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
							gosx.El("label", gosx.Text("Active / Synthesized highlights.scm")),
							gosx.El("pre", gosx.Attrs(gosx.Attr("id", "grammar-preview-meta"), gosx.Attr("class", "mono"), gosx.Attr("style", "margin:0;padding:0.75rem;background:var(--bg-subtle);border:1px solid var(--border);border-radius:8px;font-size:0.74rem;max-height:140px;overflow:auto")),
								gosx.Text("Click 'Compile Grammar & Highlight Live' to inspect the synthesized query."),
							),
						),
					),
				),
			),
		),

		// Dynamic Discovered Grammars Table
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card spacer-top")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text("Dynamically Discovered Repository Grammars")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(fmt.Sprintf("%d registered", len(dynamicRegs)))),
			),
			func() gosx.Node {
				if len(dynRows) == 0 {
					return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded"), gosx.Attr("style", "color:var(--muted-fg);font-size:0.86rem")),
						gosx.Text("No dynamic repository grammars registered on this instance yet. Push any repository containing grammar.json, grammar.js, tree-sitter.json, *.blob, or .orchard/grammars.json and Orchard will discover and persist it automatically."),
					)
				}
				return gosx.El("table", gosx.Attrs(gosx.Attr("class", "data-table")),
					gosx.El("thead", gosx.El("tr",
						gosx.El("th", gosx.Text("Grammar")),
						gosx.El("th", gosx.Text("Repository")),
						gosx.El("th", gosx.Text("Extensions")),
						gosx.El("th", gosx.Text("Source Path")),
						gosx.El("th", gosx.Text("Status")),
					)),
					gosx.El("tbody", gosx.Fragment(dynRows...)),
				)
			}(),
		),

		// All Built-in Languages
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card spacer-top")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-header")),
				gosx.El("h2", gosx.Attrs(gosx.Attr("class", "card-title")), gosx.Text(fmt.Sprintf("Built-in Pure-Go Languages (%d)", len(allLangs)))),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "card-padded row"), gosx.Attr("style", "gap:0.45rem")), gosx.Fragment(builtinPills...)),
		),
	)

	return u.renderPage(ctx, pageOpts{Title: "Bespoke Grammars & Languages", ActiveNav: "grammars"}, body)
}

func docMarkdownForSection(section, origin string, hostedMode bool) (string, string) {
	if origin == "" {
		origin = "http://localhost:3000"
	}
	switch section {
	case "self-host":
		title := "Server Configuration"
		heading := "# Server Configuration & Self-Hosting"
		if hostedMode {
			title = "Self-Hosting Guide"
			heading = "# Self-Hosting Orchard"
		}
		return title, heading + `

Orchard compiles to a **single static Go binary** (` + "`orchard`" + `) with zero Node.js runtime, zero separate frontend server, and zero external search daemon. Everything — the web UI, Git Smart HTTP, Graft protocol, optional SSH server, semantic search, AST grep, call graphs, and MCP server — runs in one process.

## 1. Run Locally in 60 Seconds (SQLite)

No database server required. Orchard auto-migrates SQLite on startup and runs in **self-hosted mode by default** (no billing pages, no quota limits, all features unlocked):

` + "```bash\ngit clone https://github.com/odvcencio/Orchard.git\ncd Orchard\ngo build -o orchard ./cmd/orchard\n\nORCHARD_JWT_SECRET=\"$(openssl rand -hex 32)\" \\\nORCHARD_BASE_URL=\"http://localhost:3000\" \\\n./orchard serve\n```" + `

Open ` + "`http://localhost:3000`" + `. Data is stored in ` + "`orchard.db`" + ` and ` + "`data/repos`" + ` by default.

## 2. Production Deployment (Docker Compose + PostgreSQL)

Copy the example environment file, set a strong JWT secret, and start Orchard with PostgreSQL:

` + "```bash\ncp .env.example .env\n# Edit .env: set ORCHARD_JWT_SECRET, ORCHARD_BASE_URL, and optional OAuth keys\ndocker compose up -d --build\n```" + `

You can also pass a YAML configuration file (` + "`orchard.example.yaml`" + ` is included in the repository):

` + "```bash\ncp orchard.example.yaml orchard.yaml\n./orchard serve --config orchard.yaml\n```" + `

## 3. Configuration Reference

Environment variables always override values from ` + "`orchard.yaml`" + `:

| Variable | Default | Purpose |
| --- | --- | --- |
| ` + "`ORCHARD_JWT_SECRET`" + ` | *(required, >=16 chars)* | Signs session & API JWTs |
| ` + "`ORCHARD_BASE_URL`" + ` | ` + "`http://localhost:3000`" + ` | Public URL used for clone URLs, OAuth callbacks, and magic links |
| ` + "`ORCHARD_DB_DRIVER`" + ` | ` + "`sqlite`" + ` | ` + "`sqlite`" + ` (zero-dep) or ` + "`postgres`" + ` (production / multi-tenant) |
| ` + "`ORCHARD_DB_DSN`" + ` | ` + "`orchard.db`" + ` | File path for SQLite or ` + "`postgres://...`" + ` connection string |
| ` + "`ORCHARD_STORAGE_PATH`" + ` | ` + "`data/repos`" + ` | Local directory where repositories and indexes are stored |
| ` + "`ORCHARD_SSH_PORT`" + ` | *(disabled)* | Set to e.g. ` + "`2222`" + ` to enable Git/Graft over SSH |
| ` + "`ORCHARD_SSH_HOST_KEY_PATH`" + ` | *(required if SSH on)* | Path to PEM SSH host key (auto-generated if missing) |
| ` + "`ORCHARD_TRUSTED_PROXIES`" + ` | *(empty)* | Comma-separated proxy CIDRs (e.g. ` + "`10.0.0.0/8,127.0.0.1/32`" + `) behind reverse proxies |
| ` + "`ORCHARD_MODE`" + ` | ` + "`self-hosted`" + ` | ` + "`self-hosted`" + ` (default, all features unlocked, no billing UI) or ` + "`hosted`" + ` |

## 4. Authentication: OAuth, OIDC, Passkeys & Magic Links

Orchard uses passwordless authentication by default. Configure any combination of providers:

- **GitHub OAuth**: ` + "`ORCHARD_OAUTH_GITHUB_CLIENT_ID`" + `, ` + "`ORCHARD_OAUTH_GITHUB_CLIENT_SECRET`" + ` (callback: ` + "`{BASE_URL}/api/v1/auth/oauth/github/callback`" + `)
- **Google OAuth**: ` + "`ORCHARD_OAUTH_GOOGLE_CLIENT_ID`" + `, ` + "`ORCHARD_OAUTH_GOOGLE_CLIENT_SECRET`" + ` (callback: ` + "`{BASE_URL}/api/v1/auth/oauth/google/callback`" + `)
- **GitLab OAuth**: ` + "`ORCHARD_OAUTH_GITLAB_CLIENT_ID`" + `, ` + "`ORCHARD_OAUTH_GITLAB_CLIENT_SECRET`" + ` (optional ` + "`ORCHARD_OAUTH_GITLAB_BASE_URL`" + ` for self-hosted GitLab)
- **Generic OIDC / Enterprise SSO**: ` + "`ORCHARD_OAUTH_OIDC_ISSUER`" + `, ` + "`ORCHARD_OAUTH_OIDC_CLIENT_ID`" + `, ` + "`ORCHARD_OAUTH_OIDC_CLIENT_SECRET`" + ` (auto-discovers ` + "`/.well-known/openid-configuration`" + `; optional ` + "`ORCHARD_OAUTH_OIDC_NAME`" + `)
- **Passkeys (WebAuthn)**: Set ` + "`ORCHARD_WEBAUTHN_ORIGIN`" + ` (e.g. ` + "`https://code.yourcompany.com`" + `) and ` + "`ORCHARD_WEBAUTHN_RPID`" + ` (e.g. ` + "`code.yourcompany.com`" + `)

## 5. True Self-Hosted Mode

By default (` + "`ORCHARD_MODE=self-hosted`" + `), Orchard runs cleanly as your own code host with **all features unlocked**, zero pricing pages or upsell UI, zero metered search quotas, and zero telemetry or license-key phone-home.`

	case "concepts":
		return "Structural Concepts", `# Structural Version Control Concepts

Instead of treating repositories as opaque byte streams, every commit in Orchard is parsed into **named code entities** (functions, methods, structs, classes, interfaces, types) and a **cross-file call graph**.

## Entity-Aware Diffs & Merges
- **Zero false line conflicts**: When two developers — or two coding agents — edit different functions in the same file, Orchard merges cleanly at the declaration level.
- **Move + Edit detection**: Refactoring a function into a new file preserves its identity. PR reviews show the exact body delta instead of a scary wall of red deletions and green additions.
- **Cross-file Entity Blame**: Trace the real commit history of any function or type even across file renames and extractions (` + "`/{owner}/{repo}/blame/{file}`" + `).

## Pull Request Impact & Semantic Review
Every pull request computes structural intelligence automatically:
- **Blast radius**: Lists downstream callers affected when a function signature or exported symbol changes.
- **Duplicate detection**: Spots near-duplicate functions introduced alongside existing helpers before they land.
- **Interactive 3D Call Graph**: Explore caller/callee relationships directly in the browser on the repo's **Call Graph** tab.

## Dynamic Bespoke Grammar Highlighting
If Orchard finds a grammar anywhere inside a repository (` + "`grammar.json`" + `, ` + "`grammar.js`" + `, ` + "`tree-sitter.json`" + `, ` + "`*.blob`" + `, or ` + "`.orchard/grammars.json`" + `), it compiles and persists it automatically — synthesizing ` + "`highlights.scm`" + ` when none is provided — so every code view, diff, and Markdown fence highlights your custom language on the very first view.`

	case "governance":
		return "Governance & Security", `# Governance, Merge Gates & Post-Quantum Security

Orchard ships with symbol-level ownership rules, automated structural merge gates, and post-quantum commit verification out of the box.

## Entity-Level Code Ownership (` + "`.graftowners`" + `)

Standard ` + "`CODEOWNERS`" + ` files only match file paths — meaning every edit to a shared ` + "`utils.go`" + ` or ` + "`billing/calc.go`" + ` pages the entire team. Orchard's ` + "`.graftowners`" + ` matches **individual functions, methods, and types**:

` + "```text\n# Define reusable teams\nteam payments @alice @bob\nteam security @carol @dave\n\n# Require team/payments only when specific billing functions or types change\nbilling/*.go#func:CalculateInvoice @team/payments\nbilling/*.go#type:InvoiceConfig @team/payments\n\n# Match methods on a receiver or any symbol by prefix\ninternal/auth/*.go#method:Service.Verify* @team/security\ninternal/crypto/* @team/security\n```" + `

Supported selector forms:
- ` + "`path/glob#func:Pattern`" + ` — top-level functions matching ` + "`Pattern`" + `
- ` + "`path/glob#method:Receiver.Method*`" + ` — methods on a specific receiver
- ` + "`path/glob#type:TypeName`" + ` — structs, interfaces, classes, enums, type declarations
- ` + "`path/glob#name:Symbol*`" + ` — any declaration by name
- ` + "`path/glob#decl:Key*`" + ` — full declaration key match

## Automated Merge Gates & Protected Branches

In **Repository Settings → Branch Protection**, enforce structural and cryptographic checks before any PR can merge:
- **Required ` + "`.graftowners`" + ` approvals** on modified functions and types
- **Dead-code & structural lint gates** that flag newly orphaned symbols or policy violations on the PR diff
- **Required signed commits** enforcing verified cryptographic signatures on every commit in the PR
- **Protected tags** preventing accidental overwrite or deletion of release tags

## Post-Quantum Commit & Webhook Signing

Orchard supports **NIST FIPS 204 Hybrid ML-DSA-65 + Ed25519** signatures alongside traditional Ed25519 and SSH keys:
- Register keys in **Account Settings → SSH & Signing Keys**
- Signed commits display a verified ` + "`PQC · ML-DSA-65`" + ` or ` + "`Verified`" + ` badge in commit history and PR views
- Outbound webhooks include HMAC signatures and verifiable PQC delivery headers`

	case "cli":
		return "CLI & Sync", `# Orchard CLI, Git & Graft Sync

You can work with Orchard using **standard Git**, the **Graft CLI**, or the **` + "`orchard`" + ` CLI** depending on your workflow.

## Standard Git (Zero Tooling Change)

Every repository exposes Git Smart HTTP (and optional SSH):

` + "```bash\ngit clone " + origin + "/git/owner/repo.git\ngit checkout -b feat/billing\ngit commit -m \"update invoice tax calculation\"\ngit push -u origin feat/billing\n```" + `

## Graft CLI (Entity-Native Sync + Live Agent Relay)

` + "```bash\n# Clone using Graft\ngraft clone " + origin + "/graft/owner/repo\n\n# Push commits along with the precomputed structural index\ngraft push origin main --with-index\n\n# Connect a coding agent to the repository's live coordination relay\ngraft mcp serve --watch --relay-url " + origin + "/graft/owner/repo\n```" + `

## Orchard CLI Commands

The ` + "`orchard`" + ` binary works both as the server and as a lightweight CLI client:

| Command | Purpose |
| --- | --- |
| ` + "`orchard serve [--config orchard.yaml]`" + ` | Start the all-in-one Orchard server |
| ` + "`orchard migrate`" + ` | Run database migrations explicitly |
| ` + "`orchard mcp`" + ` | Start the stdio MCP server for Claude Code, Cursor, or Codex |
| ` + "`orchard whoami`" + ` | Print the authenticated account |
| ` + "`orchard repos`" + ` / ` + "`orchard repo create ...`" + ` | List or create repositories |
| ` + "`orchard prs`" + ` / ` + "`orchard pr create|view|merge`" + ` | Manage pull requests from the terminal |
| ` + "`orchard issues`" + ` | List repository issues |
| ` + "`orchard token create|list|revoke`" + ` | Mint or revoke scoped personal and agent API tokens |`

	case "api":
		return "REST API", `# Orchard REST API

All JSON API endpoints live under ` + "`/api/v1/*`" + ` on your Orchard server. Authenticate with ` + "`Authorization: Bearer <token>`" + ` using a scoped token created in **Account Settings → API Tokens** or via ` + "`orchard token create`" + `.

## Code Intelligence & Search

| Endpoint | Purpose |
| --- | --- |
| ` + "`GET /api/v1/repos/{owner}/{repo}/semantic/{ref}?q=...&top=10&hybrid=true`" + ` | Hybrid semantic + keyword code search |
| ` + "`POST /api/v1/repos/{owner}/{repo}/context/{ref}`" + ` | Pack relevant functions and callers within a token budget |
| ` + "`GET /api/v1/repos/{owner}/{repo}/symbols/{ref}?q=...`" + ` | Query declarations and symbols by selector |
| ` + "`GET /api/v1/repos/{owner}/{repo}/references/{ref}?name=...`" + ` | Find cross-file references to a symbol |
| ` + "`GET /api/v1/repos/{owner}/{repo}/callgraph/{ref}?symbol=...&depth=3`" + ` | Forward or reverse (` + "`reverse=true`" + `) call graph |
| ` + "`POST /api/v1/repos/{owner}/{repo}/grep/{ref}`" + ` | Structural AST pattern search across files |

## Pull Requests, Governance & Multi-Agent Relay

| Endpoint | Purpose |
| --- | --- |
| ` + "`GET /api/v1/repos/{owner}/{repo}/pulls/{number}/intelligence`" + ` | PR semantic diff, move+edit lineage, duplicate detection, and blast radius |
| ` + "`GET /api/v1/repos/{owner}/{repo}/pulls/{number}/merge-preview`" + ` | Check entity-level mergeability and ` + "`.graftowners`" + ` gate status |
| ` + "`GET /api/v1/repos/{owner}/{repo}/coord/status`" + ` | Live multi-agent leases, feeds, and speculative merge queue |
| ` + "`GET /api/v1/repos/{owner}/{repo}/mirrors`" + ` | Manage automatic outbound GitHub / Git push mirrors |

## Custom Language Grammars

| Endpoint | Purpose |
| --- | --- |
| ` + "`GET /api/v1/grammars`" + ` | List 206+ built-in and dynamically discovered repo grammars |
| ` + "`POST /api/v1/grammars/preview`" + ` | Compile a custom ` + "`grammar.json`" + ` or ` + "`grammar.js`" + ` and highlight live |`

	case "mcp":
		return "MCP & Agent Coordination", `# MCP Server & Multi-Agent Coordination

Orchard ships with **36 built-in MCP tools** via ` + "`orchard mcp`" + ` plus live multi-agent coordination relays — giving Claude Code, Cursor, Codex, and custom agents direct access to semantic search, exact-budget context packing, AST grep, entity edits, PR reviews, and branch conflict checks.

## Connect Claude Code, Cursor, or Codex

Create a scoped agent token in **Account Settings → API Tokens** (or ` + "`orchard token create`" + `), then add Orchard to your MCP config (` + "`.mcp.json`" + ` or editor settings):

` + "```json\n{\n  \"mcpServers\": {\n    \"orchard\": {\n      \"command\": \"orchard\",\n      \"args\": [\"mcp\"],\n      \"env\": {\n        \"ORCHARD_URL\": \"" + origin + "\",\n        \"ORCHARD_TOKEN\": \"your-scoped-agent-token\"\n      }\n    }\n  }\n}\n```" + `

For real-time multi-agent lease notifications and speculative merge queue updates, pair with Graft's relay watcher:

` + "```bash\ngraft mcp serve --watch --relay-url " + origin + "/graft/owner/repo\n```" + `

## Built-in MCP Tool Catalog (36 Tools)

### Semantic Code Intelligence & AST Editing
- ` + "`orchard_semantic_search`" + ` — Hybrid natural-language and keyword code search across any ref
- ` + "`orchard_context_pack`" + ` — Pack ranked function bodies and caller context under an exact token budget
- ` + "`orchard_search_symbols`" + ` — Find functions, methods, and types by selector
- ` + "`orchard_find_references`" + ` — Locate all cross-file call sites and references
- ` + "`orchard_call_graph`" + ` — Traverse callers and callees to configurable depth
- ` + "`orchard_impact_analysis`" + ` — Measure blast radius before editing a symbol
- ` + "`orchard_entity_blame`" + ` — Inspect function-level lineage across moves and refactors
- ` + "`orchard_diff`" + ` — Compute entity-level structural diffs between refs
- ` + "`orchard_grep`" + `, ` + "`orchard_grep_replace`" + `, ` + "`orchard_grep_diff`" + ` — AST-aware structural search and rewrite
- ` + "`orchard_entity_edit`" + ` — Edit a named function or type cleanly by symbol

### Repository Browsing & Commits
- ` + "`orchard_list_files`" + `, ` + "`orchard_read_file`" + `, ` + "`orchard_list_entities`" + `, ` + "`orchard_read_entities`" + `
- ` + "`orchard_list_branches`" + `, ` + "`orchard_list_commits`" + `, ` + "`orchard_create_branch`" + `, ` + "`orchard_create_commit`" + `

### Pull Requests, Issues & Coordination
- ` + "`orchard_get_repo`" + `, ` + "`orchard_list_repos`" + `
- ` + "`orchard_create_pr`" + `, ` + "`orchard_list_prs`" + `, ` + "`orchard_get_pr`" + `, ` + "`orchard_pr_diff`" + `, ` + "`orchard_pr_intelligence`" + `
- ` + "`orchard_merge_preview`" + `, ` + "`orchard_merge_pr`" + `, ` + "`orchard_comment_on_pr`" + `, ` + "`orchard_review_pr`" + `
- ` + "`orchard_create_issue`" + `, ` + "`orchard_list_issues`" + `, ` + "`orchard_get_issue`" + `, ` + "`orchard_comment_on_issue`" + `
- ` + "`orchard_coord_status`" + ` — Inspect live agent leases, feeds, and the integration queue`

	case "migrate":
		return "Migrate & GitHub Mirroring", `# Migrating from Git & Mirroring to GitHub

You do **not** have to abandon GitHub or switch your team's Git client to use Orchard. Every Orchard repository speaks standard Git over HTTPS/SSH and supports **automatic outbound push mirrors**.

## Recommended Setup: Orchard Primary, GitHub as Mirror

Keep Orchard as your day-to-day structural forge (entity diffs, semantic search, MCP agents, ` + "`.graftowners`" + `), while automatically mirroring every push out to GitHub for public discovery, GitHub Actions, or downstream package registries:

### Step 1 — Push Your Existing Repository to Orchard

` + "```bash\ngit remote add orchard " + origin + "/git/you/your-repo.git\ngit push orchard --all\ngit push orchard --tags\n```" + `

Orchard immediately builds the entity index, call graph, semantic search index, and discovers any custom language grammars inside your repository.

### Step 2 — Configure an Automatic GitHub Push Mirror

1. Open your repository on Orchard and go to **Settings → Push Mirrors**.
2. Add your GitHub repository URL (` + "`https://github.com/you/your-repo.git`" + `) and a fine-grained GitHub personal access token (` + "`Contents: Read and write`" + `).
3. Click **Save Mirror** (and optionally **Sync Now** to test).

From that point on, every push to Orchard — whether via ` + "`git push`" + `, ` + "`graft push`" + `, web commits, or merged PRs — automatically mirrors out to GitHub.

## Importing Directly from GitHub or Any Git URL

When creating a new repository at **[/new](/new)**, you can import an existing public or private Git URL directly into Orchard in one click.`

	default:
		startFirst := "- **[Server Configuration](/docs/self-host)** — Configure SQLite/PostgreSQL, OAuth/OIDC, Passkeys, and SSH"
		if hostedMode {
			startFirst = "- **[Self-Hosting Guide](/docs/self-host)** — Run Orchard locally with SQLite or in production with Docker & PostgreSQL"
		}
		return "Overview", `# Orchard Documentation

Welcome to **Orchard** — open-source structural code hosting built for humans and coding agents, compiled as a single zero-Node Go binary.

## What Makes Orchard Different
1. **Entity-Native Diffs & Merges** — Diff, blame, and merge at the function and type level so parallel edits in the same file don't collide.
2. **Built-in Semantic Search & Context Packing** — Find code by meaning, trace cross-file callers, run AST grep, and pack exact token budgets for reviews and agents.
3. **36 Native MCP Tools & Multi-Agent Relay** — Connect Claude Code, Cursor, or Codex directly to live branch leases and structural code intelligence.
4. **Git-Native + Automatic GitHub Mirrors** — Push with standard ` + "`git`" + ` or ` + "`graft`" + `, and mirror automatically to GitHub without changing your workflow.
5. **Custom Repository Languages** — Drop a ` + "`grammar.json`" + `, ` + "`grammar.js`" + `, ` + "`tree-sitter.json`" + `, or ` + "`*.blob`" + ` into any repo for instant highlighting on first view.
6. **Governance & Post-Quantum Security** — Assign ownership per symbol with ` + "`.graftowners`" + `, enforce merge gates, and sign commits with ML-DSA-65 + Ed25519.

## Where to Start
` + startFirst + `
- **[Migrate & GitHub Mirror](/docs/migrate)** — Push an existing Git repo and enable automatic GitHub push mirrors
- **[MCP & Agents](/docs/mcp)** — Connect Claude Code, Cursor, or Codex to all 36 MCP tools
- **[Governance & Security](/docs/governance)** — Configure ` + "`.graftowners`" + `, merge gates, and ML-DSA-65 commit signing
- **[Bespoke Grammars Playground](/docs/languages)** — Compile and test custom language highlighting live`
	}
}

// ── /login & /signup ─────────────────────────────────────────────────────────

func (u *UI) authCaps() AuthCapabilitiesSnapshot {
	if u.deps.AuthCapabilities != nil {
		return u.deps.AuthCapabilities()
	}
	return AuthCapabilitiesSnapshot{MagicLinkEnabled: true, PasskeyEnabled: true}
}

func renderOAuthButtons(providers []OAuthProviderInfo, returnTo, verb string) gosx.Node {
	if len(providers) == 0 {
		return gosx.Text("")
	}
	var btns []gosx.Node
	for _, p := range providers {
		href := p.AuthURL
		if returnTo != "" {
			href += "?returnTo=" + url.QueryEscape(returnTo)
		}
		btns = append(btns, gosx.El("a", gosx.Attrs(
			gosx.Attr("href", href),
			gosx.Attr("class", "btn oauth-btn"),
			gosx.Attr("data-gosx-no-nav", "true"),
		),
			iconOAuthProvider(p.ID),
			gosx.Text(verb+" "+p.Name),
		))
	}
	return gosx.Fragment(
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "oauth-btn-stack")), gosx.Fragment(btns...)),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "auth-divider")), gosx.El("span", gosx.Text("or"))),
	)
}

func (u *UI) pageLogin(ctx *server.Context) gosx.Node {
	r := ctx.Request
	caps := u.authCaps()
	returnTo := strings.TrimSpace(r.URL.Query().Get("returnTo"))
	if returnTo == "" || !strings.HasPrefix(returnTo, "/") || strings.HasPrefix(returnTo, "//") {
		returnTo = "/dashboard"
	}
	magicToken := strings.TrimSpace(r.URL.Query().Get("token"))
	oauthErr := strings.TrimSpace(r.URL.Query().Get("oauth_error"))

	var oauthErrNode gosx.Node
	if oauthErr != "" {
		oauthErrNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "alert alert-error"), gosx.Attr("style", "margin-bottom:1rem")), gosx.Text(oauthErr))
	}

	var cardInner gosx.Node
	if magicToken != "" {
		cardInner = gosx.El("div", gosx.Attrs(
			gosx.Attr("id", "magic-verify-card"),
			gosx.Attr("data-magic-token", magicToken),
			gosx.Attr("data-return-to", returnTo),
			gosx.Attr("class", "stack"),
		),
			gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.4rem")), gosx.Text("Signing you in...")),
			gosx.El("div", gosx.Attrs(gosx.Attr("id", "magic-verify-status"), gosx.Attr("class", "alert alert-info")), gosx.Text("Verifying your sign-in link...")),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", "/login"), gosx.Attr("class", "btn"), gosx.Attr("style", "width:100%")), gosx.Text("Back to Sign in")),
		)
	} else {
		var passkeySection gosx.Node
		if caps.PasskeyEnabled {
			passkeySection = gosx.Fragment(
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack"), gosx.Attr("style", "gap:0.65rem")),
					gosx.El("div", gosx.Attrs(gosx.Attr("id", "passkey-login-status"), gosx.Attr("style", "display:none"))),
					gosx.El("button", gosx.Attrs(
						gosx.Attr("type", "button"),
						gosx.Attr("class", "btn btn-primary oauth-btn"),
						gosx.Attr("data-action", "login-passkey"),
						gosx.Attr("data-return-to", returnTo),
					),
						iconPasskey(),
						gosx.Text("Sign in with Passkey"),
					),
					gosx.El("details", gosx.Attrs(gosx.Attr("class", "auth-more")),
						gosx.El("summary", gosx.Text("Using a non-discoverable key? Enter username")),
						gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-top:0.55rem")),
							gosx.El("input", gosx.Attrs(
								gosx.Attr("id", "passkey-login-username"),
								gosx.Attr("type", "text"),
								gosx.Attr("placeholder", "your-username"),
								gosx.Attr("autocomplete", "username webauthn"),
								gosx.Attr("class", "input"),
								gosx.Attr("style", "flex:1;min-width:0"),
							)),
							gosx.El("button", gosx.Attrs(
								gosx.Attr("type", "button"),
								gosx.Attr("class", "btn"),
								gosx.Attr("data-action", "login-passkey"),
								gosx.Attr("data-use-username", "1"),
								gosx.Attr("data-return-to", returnTo),
							), gosx.Text("Continue")),
						),
					),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "auth-divider")), gosx.El("span", gosx.Text("or email link"))),
			)
		}

		cardInner = gosx.Fragment(
			gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.35rem;font-size:1.45rem")), gosx.Text("Sign in to Orchard")),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0 0 1.35rem;font-size:0.86rem;color:var(--muted-fg)")), gosx.Text("Sign in with OAuth, a Passkey, or a passwordless email link.")),
			oauthErrNode,
			renderOAuthButtons(caps.OAuthProviders, returnTo, "Continue with"),
			passkeySection,
			gosx.El("form", gosx.Attrs(
				gosx.Attr("data-orchard-form", "magic-request"),
				gosx.Attr("data-method", "POST"),
				gosx.Attr("data-endpoint", "/api/v1/auth/magic/request"),
				gosx.Attr("data-return-to", returnTo),
			),
				gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.85rem"))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Text("Email or Username")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "email"), gosx.Attr("required", "true"), gosx.Attr("autocomplete", "email username"), gosx.Attr("placeholder", "you@domain.com"), gosx.Attr("class", "input"))),
				),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn"), gosx.Attr("style", "width:100%")), gosx.Text("Send Magic Sign-In Link")),
			),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:1.25rem 0 0;text-align:center;font-size:0.84rem;color:var(--muted-fg)")),
				gosx.Text("New to Orchard? "),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", "/signup"), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text("Create an account")),
			),
		)
	}

	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container-narrow section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded auth-card")), cardInner),
	)
	return u.renderPage(ctx, pageOpts{Title: "Sign in"}, body)
}

func (u *UI) pageSignup(ctx *server.Context) gosx.Node {
	caps := u.authCaps()
	subtitle := "Create your account on this Orchard instance to host Git and Graft repositories, inspect entity diffs, and connect coding agents."
	emailPlaceholder := "ada@example.com"
	var planBanner gosx.Node = gosx.Text("")
	if u.deps.HostedMode {
		subtitle = "Host Git and Graft repositories with entity diffs, PR impact analysis, semantic search, and automatic GitHub mirroring."
		emailPlaceholder = "ada@company.com"
		switch strings.ToLower(strings.TrimSpace(ctx.Request.URL.Query().Get("plan"))) {
		case "pro":
			planBanner = gosx.El("div", gosx.Attrs(gosx.Attr("class", "alert alert-info"), gosx.Attr("style", "margin-bottom:1rem;font-size:0.84rem")), gosx.Text("Selected plan: Orchard Pro ($19/month) — create your account first, then manage your plan in Settings."))
		case "team":
			planBanner = gosx.El("div", gosx.Attrs(gosx.Attr("class", "alert alert-info"), gosx.Attr("style", "margin-bottom:1rem;font-size:0.84rem")), gosx.Text("Selected plan: Orchard Team ($49/human seat/mo · Unlimited Agents) — create your account to get started."))
		}
	}
	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container-narrow section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded auth-card")),
			gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0 0 0.35rem;font-size:1.45rem")), gosx.Text("Create your Orchard account")),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0 0 1.35rem;font-size:0.86rem;color:var(--muted-fg)")), gosx.Text(subtitle)),
			planBanner,
			renderOAuthButtons(caps.OAuthProviders, "/dashboard", "Continue with"),
			gosx.El("form", gosx.Attrs(gosx.Attr("data-orchard-form", "signup"), gosx.Attr("data-method", "POST"), gosx.Attr("data-endpoint", "/api/v1/auth/register"), gosx.Attr("data-redirect", "/dashboard")),
				gosx.El("div", gosx.Attrs(gosx.Attr("data-form-status", "1"), gosx.Attr("style", "display:none;margin-bottom:0.85rem"))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Text("Username")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "username"), gosx.Attr("required", "true"), gosx.Attr("autocomplete", "username"), gosx.Attr("placeholder", "ada"), gosx.Attr("class", "input"))),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("label", gosx.Text("Email")),
					gosx.El("input", gosx.Attrs(gosx.Attr("type", "email"), gosx.Attr("name", "email"), gosx.Attr("required", "true"), gosx.Attr("autocomplete", "email"), gosx.Attr("placeholder", emailPlaceholder), gosx.Attr("class", "input"))),
				),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "btn btn-primary"), gosx.Attr("style", "width:100%")), gosx.Text("Create Account")),
			),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:1.25rem 0 0;text-align:center;font-size:0.84rem;color:var(--muted-fg)")),
				gosx.Text("Already have an account? "),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", "/login"), gosx.Attr("style", "color:var(--primary);font-weight:600")), gosx.Text("Sign in")),
			),
		),
	)
	return u.renderPage(ctx, pageOpts{Title: "Create Account"}, body)
}

// ── /[owner] public profile ──────────────────────────────────────────────────

func (u *UI) pageOwnerProfile(ctx *server.Context, owner string) gosx.Node {
	var repos []models.Repository
	var starred []models.Repository
	hasPQC := false
	if u.deps.DB != nil {
		if list, err := u.deps.DB.ListPublicRepositoriesByOwner(ctx.Request.Context(), owner); err == nil {
			repos = list
		}
		if usr, err := u.deps.DB.GetUserByUsername(ctx.Request.Context(), owner); err == nil && usr != nil {
			if keys, err := u.deps.DB.ListSSHKeys(ctx.Request.Context(), usr.ID); err == nil {
				for _, k := range keys {
					if strings.HasPrefix(k.Fingerprint, "PQC-SHA256:") || strings.Contains(k.KeyType, "mldsa") {
						hasPQC = true
						break
					}
				}
			}
			if st, err := u.deps.DB.ListUserStarredRepositoriesPage(ctx.Request.Context(), usr.ID, 12, 0); err == nil {
				starred = st
			}
		}
	}
	var cards []gosx.Node
	for _, repo := range repos {
		cards = append(cards, gosx.El("article", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+owner+"/"+repo.Name), gosx.Attr("style", "font-weight:700;color:var(--primary)")), gosx.Text(repo.Name)),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(fmt.Sprintf("★ %d", repo.StarCount))),
			),
			gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.45rem 0 0;font-size:0.85rem;color:var(--muted-fg)")), gosx.Text(nonEmpty(repo.Description, "Git & Graft repository."))),
		))
	}
	var listNode gosx.Node
	if len(cards) == 0 {
		listNode = gsxEmptyState("No public repositories", fmt.Sprintf("@%s has no public repositories yet.", owner), "Explore Repositories", "/explore")
	} else {
		listNode = gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")), gosx.Fragment(cards...))
	}

	var pqcBadge gosx.Node
	if hasPQC {
		pqcBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-pqc")), gosx.Text("PQC Verified Identity · ML-DSA-65"))
	}

	var starredSection gosx.Node
	if len(starred) > 0 {
		var sCards []gosx.Node
		for _, sr := range starred {
			sCards = append(sCards, gosx.El("article", gosx.Attrs(gosx.Attr("class", "card card-padded")),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", "/"+sr.OwnerName+"/"+sr.Name), gosx.Attr("style", "font-weight:600;color:var(--primary)")), gosx.Text(sr.OwnerName+"/"+sr.Name)),
				gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.35rem 0 0;font-size:0.82rem;color:var(--muted-fg)")), gosx.Text(nonEmpty(sr.Description, "Starred repository"))),
			))
		}
		starredSection = gosx.El("div", gosx.Attrs(gosx.Attr("class", "spacer-top")),
			gosx.El("h2", gosx.Attrs(gosx.Attr("style", "margin:1.75rem 0 0.85rem;font-size:1.15rem")), gosx.Text(fmt.Sprintf("Starred Repositories (%d)", len(starred)))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-2")), gosx.Fragment(sCards...)),
		)
	}

	body := gosx.El("div", gosx.Attrs(gosx.Attr("class", "container section")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "row"), gosx.Attr("style", "margin-bottom:1.75rem")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "brand-mark"), gosx.Attr("style", "width:48px;height:48px;font-size:1.3rem")), gosx.Text(strings.ToUpper(owner[:min(1, len(owner))]))),
			gosx.El("div",
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("h1", gosx.Attrs(gosx.Attr("style", "margin:0;font-size:1.6rem")), gosx.Text("@"+owner)),
					pqcBadge,
				),
				gosx.El("p", gosx.Attrs(gosx.Attr("style", "margin:0.2rem 0 0;color:var(--muted-fg);font-size:0.88rem")), gosx.Text(fmt.Sprintf("%d public repositories", len(repos)))),
			),
		),
		listNode,
		starredSection,
	)
	return u.renderPage(ctx, pageOpts{Title: "@" + owner}, body)
}

func optionNode(value, label string, selected bool) gosx.Node {
	if selected {
		return gosx.El("option", gosx.Attrs(gosx.Attr("value", value), gosx.Attr("selected", "selected")), gosx.Text(label))
	}
	return gosx.El("option", gosx.Attrs(gosx.Attr("value", value)), gosx.Text(label))
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}
