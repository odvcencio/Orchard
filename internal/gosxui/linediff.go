package gosxui

import (
	"context"
	"fmt"
	"html"
	"sort"
	"strings"
	"sync"

	"github.com/odvcencio/orchard/internal/service"
	"m31labs.dev/gosx"
)

// changedBlobPaths returns every file path whose blob hash differs between
// baseRef and headRef (union with entityFiles), ensuring bespoke DSL files,
// markdown, configs, and grammars always appear in Unified & Split line diffs.
func (u *UI) changedBlobPaths(ctx context.Context, owner, repoName, baseRef, headRef string, entityFiles []service.FileDiffResponse) []string {
	seen := make(map[string]struct{}, len(entityFiles))
	for _, f := range entityFiles {
		if f.Path != "" {
			seen[f.Path] = struct{}{}
		}
	}
	if u.deps.BrowseSvc != nil && baseRef != "" && headRef != "" {
		baseList, _ := u.deps.BrowseSvc.FlattenTree(ctx, owner, repoName, baseRef)
		headList, _ := u.deps.BrowseSvc.FlattenTree(ctx, owner, repoName, headRef)
		baseMap := make(map[string]string, len(baseList))
		for _, f := range baseList {
			baseMap[f.Path] = f.BlobHash
		}
		headMap := make(map[string]string, len(headList))
		for _, f := range headList {
			headMap[f.Path] = f.BlobHash
			if baseMap[f.Path] != f.BlobHash {
				seen[f.Path] = struct{}{}
			}
		}
		for p := range baseMap {
			if _, ok := headMap[p]; !ok {
				seen[p] = struct{}{}
			}
		}
	}
	paths := make([]string, 0, len(seen))
	for p := range seen {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

type lineDiffOp struct {
	kind    byte // ' ', '+', '-'
	oldLine int
	newLine int
	oldHTML string
	newHTML string
}

type fileLineDiff struct {
	Path      string
	Language  string
	Additions int
	Deletions int
	Ops       []lineDiffOp
}

// buildFileLineDiffs computes syntax-highlighted line diffs concurrently
// (using Orchard's dynamic bespoke gotreesitter registry!) for every changed
// file between two refs via a bounded worker pool.
func (u *UI) buildFileLineDiffs(ctx context.Context, owner, repoName, baseRef, headRef string, paths []string) []fileLineDiff {
	if u.deps.BrowseSvc == nil || len(paths) == 0 {
		return nil
	}
	const maxFiles = 30
	if len(paths) > maxFiles {
		paths = paths[:maxFiles]
	}
	results := make([]*fileLineDiff, len(paths))
	workers := min(len(paths), 6)
	jobs := make(chan int, len(paths))
	for i := range paths {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				p := paths[idx]
				var baseData, headData []byte
				if baseRef != "" {
					if b, err := u.deps.BrowseSvc.GetBlob(ctx, owner, repoName, baseRef, p); err == nil && b != nil {
						baseData = b.Data
					}
				}
				if headRef != "" {
					if b, err := u.deps.BrowseSvc.GetBlob(ctx, owner, repoName, headRef, p); err == nil && b != nil {
						headData = b.Data
					}
				}
				if len(baseData) == 0 && len(headData) == 0 {
					continue
				}
				var baseLinesHTML, headLinesHTML []string
				lang := ""
				if u.deps.HighlightSvc != nil {
					if len(baseData) > 0 {
						hl := u.deps.HighlightSvc.HighlightInRepo(ctx, owner, repoName, baseRef, p, baseData)
						lang = nonEmpty(lang, hl.Language)
						baseLinesHTML = splitHighlightedLines(baseData, hl.Highlights)
					}
					if len(headData) > 0 {
						hl := u.deps.HighlightSvc.HighlightInRepo(ctx, owner, repoName, headRef, p, headData)
						lang = nonEmpty(hl.Language, lang)
						headLinesHTML = splitHighlightedLines(headData, hl.Highlights)
					}
				}
				baseRaw := splitRawLines(baseData)
				headRaw := splitRawLines(headData)
				if len(baseLinesHTML) != len(baseRaw) {
					baseLinesHTML = escapeLines(baseRaw)
				}
				if len(headLinesHTML) != len(headRaw) {
					headLinesHTML = escapeLines(headRaw)
				}
				ops, adds, dels := computeLineDiff(baseRaw, headRaw, baseLinesHTML, headLinesHTML)
				results[idx] = &fileLineDiff{
					Path:      p,
					Language:  lang,
					Additions: adds,
					Deletions: dels,
					Ops:       ops,
				}
			}
		}()
	}
	wg.Wait()

	out := make([]fileLineDiff, 0, len(paths))
	for _, r := range results {
		if r != nil {
			out = append(out, *r)
		}
	}
	return out
}

func splitRawLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func escapeLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = html.EscapeString(l)
	}
	return out
}

// computeLineDiff performs bounded LCS diffing with fast prefix/suffix trimming
// so diffs remain sub-millisecond even on large source files.
func computeLineDiff(oldRaw, newRaw, oldHTML, newHTML []string) ([]lineDiffOp, int, int) {
	n, m := len(oldRaw), len(newRaw)
	prefix := 0
	for prefix < n && prefix < m && oldRaw[prefix] == newRaw[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && oldRaw[n-1-suffix] == newRaw[m-1-suffix] {
		suffix++
	}

	var ops []lineDiffOp
	adds, dels := 0, 0
	for i := 0; i < prefix; i++ {
		ops = append(ops, lineDiffOp{kind: ' ', oldLine: i + 1, newLine: i + 1, oldHTML: oldHTML[i], newHTML: newHTML[i]})
	}

	midOld := oldRaw[prefix : n-suffix]
	midNew := newRaw[prefix : m-suffix]
	midOldH := oldHTML[prefix : n-suffix]
	midNewH := newHTML[prefix : m-suffix]

	if len(midOld)*len(midNew) > 250000 {
		// Linear fallback for massive files to stay bounded in memory and latency.
		for i := range midOld {
			ops = append(ops, lineDiffOp{kind: '-', oldLine: prefix + i + 1, oldHTML: midOldH[i]})
			dels++
		}
		for j := range midNew {
			ops = append(ops, lineDiffOp{kind: '+', newLine: prefix + j + 1, newHTML: midNewH[j]})
			adds++
		}
	} else {
		aLen, bLen := len(midOld), len(midNew)
		dp := make([][]int, aLen+1)
		for i := range dp {
			dp[i] = make([]int, bLen+1)
		}
		for i := aLen - 1; i >= 0; i-- {
			for j := bLen - 1; j >= 0; j-- {
				if midOld[i] == midNew[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < aLen && j < bLen {
			if midOld[i] == midNew[j] {
				ops = append(ops, lineDiffOp{
					kind: ' ', oldLine: prefix + i + 1, newLine: prefix + j + 1,
					oldHTML: midOldH[i], newHTML: midNewH[j],
				})
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				ops = append(ops, lineDiffOp{kind: '-', oldLine: prefix + i + 1, oldHTML: midOldH[i]})
				dels++
				i++
			} else {
				ops = append(ops, lineDiffOp{kind: '+', newLine: prefix + j + 1, newHTML: midNewH[j]})
				adds++
				j++
			}
		}
		for ; i < aLen; i++ {
			ops = append(ops, lineDiffOp{kind: '-', oldLine: prefix + i + 1, oldHTML: midOldH[i]})
			dels++
		}
		for ; j < bLen; j++ {
			ops = append(ops, lineDiffOp{kind: '+', newLine: prefix + j + 1, newHTML: midNewH[j]})
			adds++
		}
	}

	for k := 0; k < suffix; k++ {
		oi := n - suffix + k
		ni := m - suffix + k
		ops = append(ops, lineDiffOp{kind: ' ', oldLine: oi + 1, newLine: ni + 1, oldHTML: oldHTML[oi], newHTML: newHTML[ni]})
	}
	return ops, adds, dels
}

// filterContextOps trims unchanged lines to ±ctxLines around changes, emitting hunk dividers.
func filterContextOps(ops []lineDiffOp, ctxLines int) []lineDiffOp {
	if len(ops) == 0 {
		return nil
	}
	keep := make([]bool, len(ops))
	hasChange := false
	for i, op := range ops {
		if op.kind != ' ' {
			hasChange = true
			lo := max(0, i-ctxLines)
			hi := min(len(ops)-1, i+ctxLines)
			for k := lo; k <= hi; k++ {
				keep[k] = true
			}
		}
	}
	if !hasChange {
		limit := min(len(ops), 20)
		return ops[:limit]
	}
	var out []lineDiffOp
	skipping := false
	for i, op := range ops {
		if keep[i] {
			if skipping {
				out = append(out, lineDiffOp{kind: '@', oldLine: op.oldLine, newLine: op.newLine})
				skipping = false
			}
			out = append(out, op)
		} else if len(out) > 0 {
			skipping = true
		} else {
			skipping = true
		}
	}
	return out
}

func renderUnifiedLineDiffs(files []fileLineDiff, enableInlineComment bool) gosx.Node {
	if len(files) == 0 {
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")), gosx.Text("No line changes to display."))
	}
	var cards []gosx.Node
	for idx, f := range files {
		filtered := filterContextOps(f.Ops, 3)
		escPath := html.EscapeString(f.Path)
		var b strings.Builder
		b.WriteString(`<div class="code-scroll"><table class="diff-table"><tbody>`)
		for _, op := range filtered {
			commentBtn := ""
			if enableInlineComment && op.newLine > 0 {
				commentBtn = fmt.Sprintf(`<button type="button" class="diff-comment-btn" title="Comment on %s:%d" data-inline-comment-file="%s" data-inline-comment-line="%d">+</button>`, escPath, op.newLine, escPath, op.newLine)
			}
			switch op.kind {
			case '@':
				fmt.Fprintf(&b, `<tr class="diff-tr-hunk"><td colspan="4">@@ -%d +%d @@</td></tr>`, op.oldLine, op.newLine)
			case '+':
				fmt.Fprintf(&b, `<tr class="diff-tr-add"><td class="diff-ln">%s</td><td class="diff-ln">%d</td><td class="diff-sign">+</td><td class="diff-code">%s</td></tr>`, commentBtn, op.newLine, op.newHTML)
			case '-':
				fmt.Fprintf(&b, `<tr class="diff-tr-del"><td class="diff-ln">%d</td><td class="diff-ln"></td><td class="diff-sign">-</td><td class="diff-code">%s</td></tr>`, op.oldLine, op.oldHTML)
			default:
				fmt.Fprintf(&b, `<tr class="diff-tr-ctx"><td class="diff-ln">%s%d</td><td class="diff-ln">%d</td><td class="diff-sign"> </td><td class="diff-code">%s</td></tr>`, commentBtn, op.oldLine, op.newLine, op.newHTML)
			}
		}
		b.WriteString(`</tbody></table></div>`)
		cards = append(cards, gosx.El("details", gosx.Attrs(gosx.Attr("id", fmt.Sprintf("diff-u-%d", idx)), gosx.Attr("class", "card diff-file-details"), gosx.Attr("open", "open")),
			gosx.El("summary", gosx.Attrs(gosx.Attr("class", "card-header diff-summary-bar")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "diff-chevron")), gosx.Text("▾")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title mono")), gosx.Text(f.Path)),
					func() gosx.Node {
						if f.Language == "" {
							return gosx.Text("")
						}
						return gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(f.Language))
					}(),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success mono")), gosx.Text(fmt.Sprintf("+%d", f.Additions))),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-danger mono")), gosx.Text(fmt.Sprintf("-%d", f.Deletions))),
				),
			),
			gosx.RawHTML(b.String()),
		))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack")), gosx.Fragment(cards...))
}

func renderSplitLineDiffs(files []fileLineDiff, enableInlineComment bool) gosx.Node {
	if len(files) == 0 {
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")), gosx.Text("No line changes to display."))
	}
	var cards []gosx.Node
	for idx, f := range files {
		filtered := filterContextOps(f.Ops, 3)
		escPath := html.EscapeString(f.Path)
		var left, right strings.Builder
		left.WriteString(`<table class="diff-table"><tbody>`)
		right.WriteString(`<table class="diff-table"><tbody>`)
		for i := 0; i < len(filtered); {
			op := filtered[i]
			switch op.kind {
			case '@':
				fmt.Fprintf(&left, `<tr class="diff-tr-hunk"><td colspan="3">@@ -%d @@</td></tr>`, op.oldLine)
				fmt.Fprintf(&right, `<tr class="diff-tr-hunk"><td colspan="3">@@ +%d @@</td></tr>`, op.newLine)
				i++
			case ' ':
				cBtn := ""
				if enableInlineComment && op.newLine > 0 {
					cBtn = fmt.Sprintf(`<button type="button" class="diff-comment-btn" title="Comment on %s:%d" data-inline-comment-file="%s" data-inline-comment-line="%d">+</button>`, escPath, op.newLine, escPath, op.newLine)
				}
				fmt.Fprintf(&left, `<tr class="diff-tr-ctx"><td class="diff-ln">%d</td><td class="diff-sign"> </td><td class="diff-code">%s</td></tr>`, op.oldLine, op.oldHTML)
				fmt.Fprintf(&right, `<tr class="diff-tr-ctx"><td class="diff-ln">%s%d</td><td class="diff-sign"> </td><td class="diff-code">%s</td></tr>`, cBtn, op.newLine, op.newHTML)
				i++
			default:
				var dels, adds []lineDiffOp
				for i < len(filtered) && (filtered[i].kind == '-' || filtered[i].kind == '+') {
					if filtered[i].kind == '-' {
						dels = append(dels, filtered[i])
					} else {
						adds = append(adds, filtered[i])
					}
					i++
				}
				rows := max(len(dels), len(adds))
				for r := 0; r < rows; r++ {
					if r < len(dels) {
						fmt.Fprintf(&left, `<tr class="diff-tr-del"><td class="diff-ln">%d</td><td class="diff-sign">-</td><td class="diff-code">%s</td></tr>`, dels[r].oldLine, dels[r].oldHTML)
					} else {
						left.WriteString(`<tr class="diff-tr-ctx"><td class="diff-ln"></td><td class="diff-sign"></td><td class="diff-code">&nbsp;</td></tr>`)
					}
					if r < len(adds) {
						cBtn := ""
						if enableInlineComment && adds[r].newLine > 0 {
							cBtn = fmt.Sprintf(`<button type="button" class="diff-comment-btn" title="Comment on %s:%d" data-inline-comment-file="%s" data-inline-comment-line="%d">+</button>`, escPath, adds[r].newLine, escPath, adds[r].newLine)
						}
						fmt.Fprintf(&right, `<tr class="diff-tr-add"><td class="diff-ln">%s%d</td><td class="diff-sign">+</td><td class="diff-code">%s</td></tr>`, cBtn, adds[r].newLine, adds[r].newHTML)
					} else {
						right.WriteString(`<tr class="diff-tr-ctx"><td class="diff-ln"></td><td class="diff-sign"></td><td class="diff-code">&nbsp;</td></tr>`)
					}
				}
			}
		}
		left.WriteString(`</tbody></table>`)
		right.WriteString(`</tbody></table>`)

		cards = append(cards, gosx.El("details", gosx.Attrs(gosx.Attr("id", fmt.Sprintf("diff-s-%d", idx)), gosx.Attr("class", "card diff-file-details"), gosx.Attr("open", "open")),
			gosx.El("summary", gosx.Attrs(gosx.Attr("class", "card-header diff-summary-bar")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "diff-chevron")), gosx.Text("▾")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "card-title mono")), gosx.Text(f.Path)),
					func() gosx.Node {
						if f.Language == "" {
							return gosx.Text("")
						}
						return gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(f.Language))
					}(),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success mono")), gosx.Text(fmt.Sprintf("+%d", f.Additions))),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-danger mono")), gosx.Text(fmt.Sprintf("-%d", f.Deletions))),
				),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "diff-split-grid")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "diff-split-col")), gosx.RawHTML(left.String())),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "diff-split-col")), gosx.RawHTML(right.String())),
			),
		))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack")), gosx.Fragment(cards...))
}

func renderDiffStatBar(adds, dels int) gosx.Node {
	total := adds + dels
	const blocks = 5
	greenCount, redCount := 0, 0
	if total > 0 {
		greenCount = (adds*blocks + total/2) / total
		if adds > 0 && greenCount == 0 {
			greenCount = 1
		}
		redCount = blocks - greenCount
		if dels == 0 {
			redCount = 0
		} else if redCount == 0 && greenCount > 1 {
			greenCount--
			redCount = 1
		}
	}
	var b strings.Builder
	b.WriteString(`<span class="diff-stat-bar" aria-hidden="true">`)
	for i := 0; i < blocks; i++ {
		cls := "ds-neu"
		if i < greenCount {
			cls = "ds-add"
		} else if i < greenCount+redCount {
			cls = "ds-del"
		}
		b.WriteString(`<i class="` + cls + `"></i>`)
	}
	b.WriteString(`</span>`)
	return gosx.RawHTML(b.String())
}

func renderDiffFileJumpIndex(files []fileLineDiff) gosx.Node {
	if len(files) <= 1 {
		return gosx.Text("")
	}
	var items []gosx.Node
	for idx, f := range files {
		items = append(items, gosx.El("a", gosx.Attrs(
			gosx.Attr("href", fmt.Sprintf("#diff-u-%d", idx)),
			gosx.Attr("class", "diff-jump-pill"),
			gosx.Attr("data-diff-jump-idx", fmt.Sprintf("%d", idx)),
		),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono")), gosx.Text(f.Path)),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "color:var(--success);font-size:0.72rem")), gosx.Text(fmt.Sprintf("+%d", f.Additions))),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "mono"), gosx.Attr("style", "color:var(--danger);font-size:0.72rem")), gosx.Text(fmt.Sprintf("-%d", f.Deletions))),
			renderDiffStatBar(f.Additions, f.Deletions),
		))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
		gosx.El("div", gosx.Attrs(gosx.Attr("style", "font-size:0.74rem;font-weight:700;text-transform:uppercase;letter-spacing:0.08em;color:var(--muted-fg);margin-bottom:0.55rem")), gosx.Text("Changed Files Quick Jump")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")), gosx.Fragment(items...)),
	)
}

// renderDiffModesWidget renders Orchard's 3-way diff switcher:
// Entity Diff (AST declarations & semver), Unified Line Diff, and Side-by-Side Split Diff.
func renderDiffModesWidget(groupID string, entityFiles []service.FileDiffResponse, lineDiffs []fileLineDiff) gosx.Node {
	totalAdds, totalDels := 0, 0
	for _, f := range lineDiffs {
		totalAdds += f.Additions
		totalDels += f.Deletions
	}
	enableInline := groupID == "pr-diff-mode"
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "stack")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "card card-padded")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "row-between")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-primary"), gosx.Attr("data-tab-group", groupID), gosx.Attr("data-tab-target", "entity"), gosx.Attr("data-url-param", "diff")), gosx.Text("Entity Diff (AST)")),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-tab-group", groupID), gosx.Attr("data-tab-target", "unified"), gosx.Attr("data-url-param", "diff")), gosx.Text("Unified Line Diff")),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm"), gosx.Attr("data-tab-group", groupID), gosx.Attr("data-tab-target", "split"), gosx.Attr("data-url-param", "diff")), gosx.Text("Split Side-by-Side")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "row")),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "btn btn-sm btn-ghost"), gosx.Attr("data-action", "toggle-all-diffs"), gosx.Attr("data-collapsed", "false")), gosx.Text("Collapse All")),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge")), gosx.Text(fmt.Sprintf("%d files", max(len(entityFiles), len(lineDiffs))))),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-success mono")), gosx.Text(fmt.Sprintf("+%d", totalAdds))),
					gosx.El("span", gosx.Attrs(gosx.Attr("class", "badge badge-danger mono")), gosx.Text(fmt.Sprintf("-%d", totalDels))),
				),
			),
		),
		renderDiffFileJumpIndex(lineDiffs),
		gosx.El("div", gosx.Attrs(gosx.Attr("data-tab-panel", groupID), gosx.Attr("data-tab-id", "entity")),
			renderEntityDiffFiles(entityFiles),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("data-tab-panel", groupID), gosx.Attr("data-tab-id", "unified"), gosx.Attr("style", "display:none")),
			renderUnifiedLineDiffs(lineDiffs, enableInline),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("data-tab-panel", groupID), gosx.Attr("data-tab-id", "split"), gosx.Attr("style", "display:none")),
			renderSplitLineDiffs(lineDiffs, enableInline),
		),
	)
}
