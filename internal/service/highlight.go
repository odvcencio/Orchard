package service

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"path"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/graft/pkg/entity"
	"github.com/odvcencio/orchard/internal/entityutil"
)

const (
	maxHighlightBytes            = 1024 * 1024
	currentHighlightCacheVersion = 2
)

// HighlightRange is a byte span with a capture name for syntax coloring.
type HighlightRange struct {
	StartByte uint32 `json:"start_byte"`
	EndByte   uint32 `json:"end_byte"`
	Capture   string `json:"capture"`
}

// HighlightResult holds server-side blob enrichment data.
type HighlightResult struct {
	CacheVersion  int              `json:"cache_version,omitempty"`
	GrammarHash   string           `json:"grammar_hash,omitempty"`
	Language      string           `json:"language,omitempty"`
	GrammarSource string           `json:"grammar_source,omitempty"`
	Highlights    []HighlightRange `json:"highlights,omitempty"`
	Entities      []EntityInfo     `json:"entities,omitempty"`
}

// HighlightService detects language, highlights source, and extracts entities.
type HighlightService struct {
	highlighters    sync.Map // map[string]*gotreesitter.Highlighter
	grammarRegistry *GrammarRegistry
}

func NewHighlightService() *HighlightService {
	return &HighlightService{}
}

// SetGrammarRegistry enables on-demand grammar discovery for custom extensions.
func (s *HighlightService) SetGrammarRegistry(gr *GrammarRegistry) {
	s.grammarRegistry = gr
}

func detectHighlightLanguage(filename string) string {
	name := path.Base(filename)
	if name == "" || name == "." || name == "/" {
		return ""
	}
	entry := grammars.DetectLanguage(name)
	if entry == nil {
		return ""
	}
	return entry.Name
}

// HighlightInRepo highlights source inside a repository context, checking:
//  1. Repo-scoped bespoke grammars discovered in owner/repo (takes priority even
//     if the extension overlaps a built-in language, without affecting other repos).
//  2. On-demand discovery if owner/repo has not been scanned yet and either the
//     extension is unknown or the repo might define a bespoke grammar.
//  3. Global built-in (206+) and globally registered bespoke grammars, plus shebang fallback.
func (s *HighlightService) HighlightInRepo(ctx context.Context, owner, repo, ref, filename string, content []byte) HighlightResult {
	if s == nil || len(content) == 0 || len(content) > maxHighlightBytes {
		return HighlightResult{}
	}
	if bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content) {
		return HighlightResult{}
	}

	ext := normalizeExtension(fileExtension(filename))
	if s.grammarRegistry != nil && ext != "" {
		// 1. Check already-discovered repo-scoped bespoke grammar first.
		if reg := s.grammarRegistry.GetRepoExtension(owner, repo, ext); reg != nil && reg.Valid && reg.lang != nil {
			res := s.highlightWithRegistration(owner, repo, reg, filename, content)
			res.GrammarSource = "repo-bespoke"
			if reg.RepoScopedOnly && isMonotoneVariableHighlights(res.Highlights) {
				if fallback := s.Highlight(filename, content); len(fallback.Highlights) > 0 && !isMonotoneVariableHighlights(fallback.Highlights) {
					fallback.GrammarSource = "builtin"
					return fallback
				}
			}
			return res
		}
	}

	// 2. Try global built-in or already-discovered global bespoke grammar.
	result := s.Highlight(filename, content)
	if result.Language != "" {
		if s.grammarRegistry != nil && ext != "" && s.grammarRegistry.GetByExtension(ext) != nil {
			result.GrammarSource = "global-bespoke"
		} else {
			result.GrammarSource = "builtin"
		}
		return result
	}

	if s.grammarRegistry == nil {
		return result
	}

	// 3. Trigger bounded synchronous on-demand grammar discovery in this repo.
	s.grammarRegistry.DiscoverOnDemand(ctx, owner, repo, ref, path.Base(filename))

	// Check repo-scoped match first after discovery.
	if ext != "" {
		if reg := s.grammarRegistry.GetRepoExtension(owner, repo, ext); reg != nil && reg.Valid && reg.lang != nil {
			res := s.highlightWithRegistration(owner, repo, reg, filename, content)
			res.GrammarSource = "repo-bespoke"
			return res
		}
	}

	// Fall back to global registry (which now includes newly discovered bespoke extensions).
	result = s.Highlight(filename, content)
	if result.Language != "" {
		result.GrammarSource = "global-bespoke"
	}
	return result
}

// HighlightByLangInRepo highlights a Markdown code fence or snippet identified
// by a language tag (e.g. "dmj", "danmuji", "fw", "ferrous-wheel", "arb", "rust", "python").
func (s *HighlightService) HighlightByLangInRepo(ctx context.Context, owner, repo, ref, langTag string, content []byte) HighlightResult {
	if s == nil || len(content) == 0 || len(content) > maxHighlightBytes {
		return HighlightResult{}
	}
	tag := strings.ToLower(strings.TrimSpace(langTag))
	if tag == "" {
		return HighlightResult{}
	}
	if bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content) {
		return HighlightResult{}
	}

	fakeFile := "snippet." + tag
	if s.grammarRegistry != nil {
		if owner != "" && repo != "" {
			if reg := s.grammarRegistry.GetRepoByNameOrAlias(owner, repo, tag); reg != nil && reg.Valid && reg.lang != nil {
				res := s.highlightWithRegistration(owner, repo, reg, fakeFile, content)
				res.GrammarSource = "repo-bespoke"
				if reg.RepoScopedOnly && isMonotoneVariableHighlights(res.Highlights) {
					if entry := grammars.DetectLanguageByName(tag); entry != nil {
						if fallback := s.highlightWithEntry(entry, fakeFile, content); len(fallback.Highlights) > 0 && !isMonotoneVariableHighlights(fallback.Highlights) {
							fallback.GrammarSource = "builtin"
							return fallback
						}
					} else if fallback := s.Highlight(fakeFile, content); len(fallback.Highlights) > 0 && !isMonotoneVariableHighlights(fallback.Highlights) {
						fallback.GrammarSource = "builtin"
						return fallback
					}
				}
				return res
			}
		}
		if reg := s.grammarRegistry.GetByNameOrAlias(tag); reg != nil && reg.Valid && reg.lang != nil {
			res := s.highlightWithRegistration(reg.Owner, reg.Repo, reg, fakeFile, content)
			res.GrammarSource = "global-bespoke"
			return res
		}
	}

	if entry := grammars.DetectLanguageByName(tag); entry != nil {
		return s.highlightWithEntry(entry, fakeFile, content)
	}
	if owner != "" && repo != "" {
		return s.HighlightInRepo(ctx, owner, repo, ref, fakeFile, content)
	}
	return s.Highlight(fakeFile, content)
}

// expectedHighlightCacheMatch returns the expected language and grammar hash
// for validating on-disk HighlightCache entries for owner/repo/filename.
func (s *HighlightService) expectedHighlightCacheMatch(owner, repo, filename string) (langName, grammarHash string) {
	ext := normalizeExtension(fileExtension(filename))
	if s != nil && s.grammarRegistry != nil && ext != "" {
		if reg := s.grammarRegistry.GetRepoExtension(owner, repo, ext); reg != nil && reg.Valid && reg.lang != nil {
			return reg.Name, reg.ContentHash
		}
		if reg := s.grammarRegistry.GetByExtension(ext); reg != nil && reg.Valid && reg.lang != nil {
			return reg.Name, reg.ContentHash
		}
	}
	return detectHighlightLanguage(filename), ""
}

func (s *HighlightService) highlightWithRegistration(owner, repo string, reg *GrammarRegistration, filename string, content []byte) HighlightResult {
	cacheKey := fmt.Sprintf("repo:%s/%s:%s:%s:%s", owner, repo, reg.Name, reg.Extends, reg.ContentHash)
	res := HighlightResult{
		CacheVersion: currentHighlightCacheVersion,
		GrammarHash:  reg.ContentHash,
		Language:     reg.Name,
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("repo bespoke highlight panic for %s (%s): %v", filename, reg.Name, r)
				res.Highlights = nil
			}
		}()

		var hl *gotreesitter.Highlighter
		if cached, ok := s.highlighters.Load(cacheKey); ok {
			hl = cached.(*gotreesitter.Highlighter)
		} else if reg.lang != nil {
			query := enhanceBespokeHighlightQuery(reg.Name, reg.HighlightQuery)
			built, err := newResilientHighlighter(reg.lang, reg.Extends, query)
			if err != nil {
				log.Printf("repo bespoke highlighter init failed for %s (%s): %v", filename, reg.Name, err)
				return
			}
			actual, _ := s.highlighters.LoadOrStore(cacheKey, built)
			hl = actual.(*gotreesitter.Highlighter)
		}
		if hl == nil {
			return
		}
		ranges := hl.Highlight(content)
		res.Highlights = make([]HighlightRange, len(ranges))
		for i, r := range ranges {
			res.Highlights[i] = HighlightRange{
				StartByte: r.StartByte,
				EndByte:   r.EndByte,
				Capture:   r.Capture,
			}
		}
	}()
	res.Entities = extractEntitiesSafe(path.Base(filename), reg.Name, content)
	return res
}

// HighlightWithGrammar highlights content using an explicit gotreesitter Language
// and query (used by repo-scoped bespoke grammars and the live Grammar Playground).
func (s *HighlightService) HighlightWithGrammar(lang *gotreesitter.Language, langName, highlightQuery string, content []byte) (result HighlightResult) {
	if lang == nil || len(content) == 0 || len(content) > maxHighlightBytes {
		return
	}
	if bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content) {
		return
	}
	result.Language = langName
	result.GrammarSource = "preview"
	if strings.TrimSpace(highlightQuery) == "" {
		return
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("highlightWithGrammar panic for %s: %v", langName, r)
				result.Highlights = nil
			}
		}()
		hl, err := newResilientHighlighter(lang, "", highlightQuery)
		if err != nil || hl == nil {
			return
		}
		ranges := hl.Highlight(content)
		result.Highlights = make([]HighlightRange, len(ranges))
		for i, r := range ranges {
			result.Highlights[i] = HighlightRange{
				StartByte: r.StartByte,
				EndByte:   r.EndByte,
				Capture:   r.Capture,
			}
		}
	}()
	return
}

// Highlight never returns an error. Unsupported or invalid input returns zero values.
func (s *HighlightService) Highlight(filename string, content []byte) (result HighlightResult) {
	if s == nil || len(content) == 0 || len(content) > maxHighlightBytes {
		return
	}
	if bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content) {
		return
	}

	name := path.Base(filename)
	if name == "" || name == "." || name == "/" {
		return
	}
	entry := grammars.DetectLanguage(name)
	if entry == nil {
		if firstLine := firstLineOf(content); strings.HasPrefix(firstLine, "#!") {
			entry = grammars.DetectLanguageByShebang(firstLine)
		}
	}
	if entry == nil {
		return
	}
	return s.highlightWithEntry(entry, name, content)
}

func (s *HighlightService) highlightWithEntry(entry *grammars.LangEntry, name string, content []byte) (result HighlightResult) {
	result.CacheVersion = currentHighlightCacheVersion
	result.Language = entry.Name

	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("highlight panic for %s (%s): %v", name, entry.Name, r)
				result.Highlights = nil
			}
		}()

		hl, err := s.getOrCreateHighlighter(entry)
		if err != nil || hl == nil {
			return
		}

		ranges := hl.Highlight(content)
		result.Highlights = make([]HighlightRange, len(ranges))
		for i, r := range ranges {
			result.Highlights[i] = HighlightRange{
				StartByte: r.StartByte,
				EndByte:   r.EndByte,
				Capture:   r.Capture,
			}
		}
	}()

	result.Entities = extractEntitiesSafe(name, entry.Name, content)
	return result
}

func extractEntitiesSafe(name, langName string, content []byte) (out []EntityInfo) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("entity extraction panic for %s (%s): %v", name, langName, r)
			out = nil
		}
	}()
	list, err := entity.Extract(name, content)
	if err != nil || list == nil || len(list.Entities) == 0 {
		return nil
	}
	out = make([]EntityInfo, len(list.Entities))
	for i, extracted := range list.Entities {
		out[i] = EntityInfo{
			Kind:      entityutil.KindName(extracted.Kind),
			Name:      extracted.Name,
			DeclKind:  extracted.DeclKind,
			Receiver:  extracted.Receiver,
			StartLine: extracted.StartLine,
			EndLine:   extracted.EndLine,
			Key:       extracted.IdentityKey(),
		}
	}
	return out
}

func firstLineOf(content []byte) string {
	if idx := bytes.IndexByte(content, '\n'); idx >= 0 {
		return strings.TrimRight(string(content[:idx]), "\r")
	}
	if len(content) > 256 {
		return string(content[:256])
	}
	return string(content)
}

// InvalidateHighlighter removes a cached highlighter so the next call
// to Highlight rebuilds it from the current grammar and query.
func (s *HighlightService) InvalidateHighlighter(name string) {
	s.highlighters.Delete(name)
}

func (s *HighlightService) getOrCreateHighlighter(entry *grammars.LangEntry) (*gotreesitter.Highlighter, error) {
	if entry == nil {
		return nil, nil
	}
	if cached, ok := s.highlighters.Load(entry.Name); ok {
		return cached.(*gotreesitter.Highlighter), nil
	}
	if (entry.HighlightQuery == "" && entry.InheritHighlights == "") || entry.Language == nil {
		return nil, nil
	}

	lang := entry.Language()
	if lang == nil {
		return nil, nil
	}

	var opts []gotreesitter.HighlighterOption
	if entry.TokenSourceFactory != nil {
		opts = append(opts, gotreesitter.WithTokenSourceFactory(func(source []byte) gotreesitter.TokenSource {
			return entry.TokenSourceFactory(source, lang)
		}))
	}

	query := enhanceBespokeHighlightQuery(entry.Name, entry.HighlightQuery)
	highlighter, err := newResilientHighlighter(lang, entry.InheritHighlights, query, opts...)
	if err != nil {
		return nil, err
	}
	actual, _ := s.highlighters.LoadOrStore(entry.Name, highlighter)
	return actual.(*gotreesitter.Highlighter), nil
}

// resolveInheritedHighlightQuery prepends inherited base language highlight
// queries (following transitive InheritHighlights chains) before userQuery.
func resolveInheritedHighlightQuery(extends, userQuery string) string {
	var parts []string
	visited := make(map[string]bool)
	var collect func(name string)
	collect = func(name string) {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" || visited[key] {
			return
		}
		visited[key] = true
		base := grammars.DetectLanguageByName(key)
		if base == nil {
			return
		}
		if base.InheritHighlights != "" {
			collect(base.InheritHighlights)
		}
		if strings.TrimSpace(base.HighlightQuery) != "" {
			parts = append(parts, base.HighlightQuery)
		}
	}
	if strings.TrimSpace(extends) != "" {
		collect(extends)
	}
	if strings.TrimSpace(userQuery) != "" {
		parts = append(parts, userQuery)
	}
	return strings.Join(parts, "\n\n")
}

// newResilientHighlighter builds a gotreesitter Highlighter combining any
// inherited base query with userQuery. If a single pattern references a stale
// or renamed node type (common when repo grammars evolve), invalid top-level
// S-expression patterns are filtered out instead of zeroing all highlights.
func newResilientHighlighter(lang *gotreesitter.Language, extends, userQuery string, opts ...gotreesitter.HighlighterOption) (*gotreesitter.Highlighter, error) {
	if lang == nil {
		return nil, fmt.Errorf("nil language")
	}
	combined := hoistCatchAllHighlightPatterns(resolveInheritedHighlightQuery(extends, userQuery))
	if strings.TrimSpace(combined) != "" {
		if hl, err := gotreesitter.NewHighlighter(lang, combined, opts...); err == nil {
			return hl, nil
		}
		// Filter out only invalid top-level S-expression patterns so every valid
		// rule continues highlighting cleanly.
		if filtered := filterValidQueryPatterns(lang, combined); filtered != "" {
			if hl, err := gotreesitter.NewHighlighter(lang, filtered, opts...); err == nil {
				return hl, nil
			}
		}
	}
	if fallback := synthesizeFallbackHighlightQuery(lang); fallback != "" {
		return gotreesitter.NewHighlighter(lang, fallback, opts...)
	}
	return nil, fmt.Errorf("no valid highlight query patterns for language %q", lang.Name)
}

// hoistCatchAllHighlightPatterns moves bare single-node catch-all identifier
// patterns (e.g. `(identifier) @variable`, `(field_identifier) @property`) to
// the top of the query. gotreesitter resolves equal-span overlaps in favor of
// the LATER pattern, whereas several upstream tree-sitter queries (notably Go
// and Rust) place `(identifier) @variable` and `(field_identifier) @property`
// after `@function` / `@function.method` rules (expecting first-match-wins).
// Hoisting bare catch-alls ensures specific function/method/type rules win.
func hoistCatchAllHighlightPatterns(query string) string {
	patterns := splitTopLevelSExprPatterns(query)
	if len(patterns) <= 1 {
		return query
	}
	var catchAll, specific []string
	for _, pat := range patterns {
		if isBareCatchAllHighlightPattern(pat) {
			catchAll = append(catchAll, pat)
		} else {
			specific = append(specific, pat)
		}
	}
	if len(catchAll) == 0 {
		return query
	}
	reordered := make([]string, 0, len(patterns))
	reordered = append(reordered, catchAll...)
	reordered = append(reordered, specific...)
	return strings.Join(reordered, "\n")
}

func isBareCatchAllHighlightPattern(pat string) bool {
	fields := strings.Fields(pat)
	if len(fields) != 2 {
		return false
	}
	node, capName := fields[0], fields[1]
	switch node {
	case "(identifier)":
		return capName == "@variable"
	case "(field_identifier)", "(property_identifier)":
		return capName == "@property" || capName == "@field"
	default:
		return false
	}
}

// isMonotoneVariableHighlights reports whether a highlight result has almost
// exclusively generic @variable/@comment spans — the classic signature of a
// stale repo grammar hitting parse ERROR recovery on newer DSL syntax.
func isMonotoneVariableHighlights(ranges []HighlightRange) bool {
	if len(ranges) == 0 {
		return true
	}
	nonComment := 0
	nonVariable := 0
	for _, r := range ranges {
		if r.Capture == "comment" || strings.HasPrefix(r.Capture, "comment.") {
			continue
		}
		nonComment++
		if r.Capture != "variable" && !strings.HasPrefix(r.Capture, "variable.") {
			nonVariable++
		}
	}
	return nonComment >= 4 && nonVariable == 0
}

// enhanceBespokeHighlightQuery supplements older repo-persisted or vendored
// queries for Arbiter, Danmuji, and Ferrous Wheel with missing captures.
// newResilientHighlighter automatically filters out any pattern referencing a
// node type absent in older grammar blobs.
func enhanceBespokeHighlightQuery(langName, query string) string {
	switch strings.ToLower(strings.TrimSpace(langName)) {
	case "arbiter", "arb":
		if strings.Contains(query, "(outcome_declaration") && strings.Contains(query, "(member_expr") {
			return query
		}
		return query + "\n" + arbiterHighlightQuery
	case "danmuji", "dmj":
		if strings.Contains(query, "(duration_literal)") && strings.Contains(query, "(verify_statement") {
			return query
		}
		return query + "\n" + danmujiHighlightSupplement
	case "ferrous_wheel", "ferrous-wheel", "fw":
		if strings.Contains(query, "(fstring) @string") && strings.Contains(query, "(vectorize_statement \"in\"") {
			return query
		}
		return query + "\n" + ferrousWheelHighlightSupplement
	default:
		return query
	}
}

const danmujiHighlightSupplement = `
(tag) @attribute
(duration_literal) @number
(signal_name) @constant
(needs_block name: (identifier) @variable)
(factory_trait_block name: (identifier) @attribute)
(build_expression name: (identifier) @type)
(trait_list trait: (identifier) @attribute)
(expect_statement matcher: (identifier) @function)
(verify_statement target: (selector_expression field: (field_identifier) @function.method))
(await_statement name: (identifier) @variable)
(match_field key: (identifier) @property)
(scenario_field key: (identifier) @property)
(matrix_field key: (identifier) @property)
(table_row "|" @punctuation.delimiter)
`

const ferrousWheelHighlightSupplement = `
((identifier) @variable.builtin (#eq? @variable.builtin "self"))
(fstring) @string.special
(defer_bang) @keyword
(pipeline_expression "|>" @operator)
(pipeline_expression right: (identifier) @function)
(range_expression [".." "..="] @operator)
(vectorize_statement "for" @keyword)
(vectorize_statement "in" @keyword)
(vectorize_statement var: (identifier) @variable.definition)
(throttle_block "burst" @keyword)
(retry_block "delay" @keyword)
(retry_block "backoff" @keyword)
(retry_block "context" @keyword)
(breaker_block "threshold" @keyword)
(breaker_block "cooldown" @keyword)
(log_statement level: (identifier) @function.builtin)
(log_attr key: (identifier) @property)
(log_with_block . (identifier) @keyword)
(log_time_block . (identifier) @keyword)
(log_config "log" @variable.builtin)
(log_config "config" @function.builtin)
(log_config "!" @operator)
(log_config_option key: (identifier) @property)
(log_config_enum_value name: (identifier) @constant)
(color_call (color_callee) @function.builtin)
`

func filterValidQueryPatterns(lang *gotreesitter.Language, query string) string {
	patterns := splitTopLevelSExprPatterns(query)
	if len(patterns) == 0 {
		return ""
	}
	var kept []string
	for _, pat := range patterns {
		if _, err := gotreesitter.NewQuery(pat, lang); err == nil {
			kept = append(kept, pat)
		}
	}
	return strings.Join(kept, "\n")
}

// splitTopLevelSExprPatterns splits a tree-sitter .scm query into individual
// top-level pattern blocks (including trailing @capture names), respecting
// string escapes and `;` line comments.
func splitTopLevelSExprPatterns(src string) []string {
	var out []string
	n := len(src)
	i := 0
	for i < n {
		// Skip whitespace and comments before next top-level pattern.
		for i < n {
			c := src[i]
			if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
				i++
				continue
			}
			if c == ';' {
				for i < n && src[i] != '\n' {
					i++
				}
				continue
			}
			break
		}
		if i >= n {
			break
		}
		start := i
		depth := 0
		inString := false
		for i < n {
			c := src[i]
			if inString {
				if c == '\\' && i+1 < n {
					i += 2
					continue
				}
				if c == '"' {
					inString = false
				}
				i++
				continue
			}
			if c == ';' {
				for i < n && src[i] != '\n' {
					i++
				}
				continue
			}
			if c == '"' {
				inString = true
				i++
				continue
			}
			if c == '(' || c == '[' {
				depth++
				i++
				continue
			}
			if c == ')' || c == ']' {
				if depth > 0 {
					depth--
				}
				i++
				if depth == 0 {
					// Consume any trailing @capture annotations belonging to this pattern.
					for i < n {
						j := i
						for j < n && (src[j] == ' ' || src[j] == '\t') {
							j++
						}
						if j < n && src[j] == '@' {
							j++
							for j < n && src[j] != ' ' && src[j] != '\t' && src[j] != '\r' && src[j] != '\n' && src[j] != ';' && src[j] != '(' && src[j] != ')' && src[j] != '[' && src[j] != ']' {
								j++
							}
							i = j
							continue
						}
						break
					}
					break
				}
				continue
			}
			// Top-level bare token (e.g. `"keyword" @keyword`)
			i++
			if depth == 0 && (c == '\n') {
				break
			}
		}
		if chunk := strings.TrimSpace(src[start:i]); chunk != "" {
			out = append(out, chunk)
		}
	}
	return out
}
