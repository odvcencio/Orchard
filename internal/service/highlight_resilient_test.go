package service

import (
	"context"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
)

func TestNewResilientHighlighter_FiltersStaleNodeType(t *testing.T) {
	goEntry := grammars.DetectLanguageByName("go")
	if goEntry == nil {
		t.Fatal("go grammar not found")
	}
	lang := goEntry.Language()

	// Inject a stale/nonexistent node type right alongside valid Go highlight rules
	// (mirrors arbiter's unknown node type "rule_excludes").
	brokenQuery := `
(nonexistent_rule_excludes) @keyword
"func" @keyword
(comment) @comment
(interpreted_string_literal) @string
`
	hl, err := newResilientHighlighter(lang, "", brokenQuery)
	if err != nil {
		t.Fatalf("newResilientHighlighter failed: %v", err)
	}
	src := []byte("// hello\nfunc main() { _ = \"ok\" }\n")
	ranges := hl.Highlight(src)
	if len(ranges) < 3 {
		t.Fatalf("expected >= 3 highlight ranges after filtering stale pattern, got %d: %+v", len(ranges), ranges)
	}
}

func TestHighlightWithRegistration_InheritsBaseGoHighlights(t *testing.T) {
	goEntry := grammars.DetectLanguageByName("go")
	if goEntry == nil {
		t.Fatal("go grammar not found")
	}
	lang := goEntry.Language()

	// Mirrors danmuji / ferrous-wheel: Extends="go", delta-only HighlightQuery.
	svc := NewHighlightService()
	reg := &GrammarRegistration{
		Owner:          "odvcencio",
		Repo:           "danmuji",
		Name:           "danmuji",
		FileExtensions: []string{".dmj"},
		Aliases:        []string{"danmuji", "dmj"},
		Valid:          true,
		Extends:        "go",
		HighlightQuery: `(comment) @comment`,
		ContentHash:    "test-hash-1",
		lang:           lang,
	}

	src := []byte("package cart_test\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\treturn\n}\n")
	res := svc.highlightWithRegistration("odvcencio", "danmuji", reg, "cart_test.dmj", src)
	if len(res.Highlights) < 8 {
		t.Fatalf("expected full inherited Go highlights (>= 8 ranges), got %d: %+v", len(res.Highlights), res.Highlights)
	}
}

func TestHighlightByLangInRepo_ResolvesLanguageNamesAndAliases(t *testing.T) {
	svc := NewHighlightService()
	gr := NewGrammarRegistry(nil, "")
	svc.SetGrammarRegistry(gr)

	goEntry := grammars.DetectLanguageByName("go")
	reg := &GrammarRegistration{
		Owner:          "odvcencio",
		Repo:           "ferrous-wheel",
		Name:           "ferrous_wheel",
		FileExtensions: []string{".fw"},
		Aliases:        []string{"ferrous_wheel", "fw"},
		Valid:          true,
		Extends:        "go",
		HighlightQuery: `(comment) @comment`,
		ContentHash:    "fw-test",
		lang:           goEntry.Language(),
	}
	gr.replaceRepoRegistrations("odvcencio", "ferrous-wheel", []*GrammarRegistration{reg})

	// Test repo bespoke lookup by hyphenated repo name ("ferrous-wheel") and alias ("fw").
	for _, tag := range []string{"ferrous-wheel", "ferrous_wheel", "fw"} {
		res := svc.HighlightByLangInRepo(context.Background(), "odvcencio", "ferrous-wheel", "main", tag, []byte("package main\nfunc main() {}\n"))
		if len(res.Highlights) < 3 {
			t.Fatalf("tag %q: expected highlights, got %d", tag, len(res.Highlights))
		}
	}

	// Test built-in language-name fences (not file extensions): rust, python, typescript.
	cases := []struct {
		tag string
		src string
	}{
		{"rust", "fn main() { let x = 42; }\n"},
		{"python", "def greet(name):\n    return \"hi\"\n"},
		{"typescript", "export function add(a: number, b: number): number { return a + b; }\n"},
	}
	for _, tc := range cases {
		res := svc.HighlightByLangInRepo(context.Background(), "", "", "", tc.tag, []byte(tc.src))
		if len(res.Highlights) < 3 {
			t.Fatalf("builtin fence %q: expected >= 3 highlights, got %d", tc.tag, len(res.Highlights))
		}
	}
}

func TestHighlightGoFunctionsNotOverriddenByCatchAll(t *testing.T) {
	svc := NewHighlightService()
	src := []byte("package main\n\nimport \"fmt\"\n\nfunc scrape(urls []string) int {\n\tfmt.Println(len(urls))\n\treturn helper(urls)\n}\n")
	res := svc.Highlight("main.go", src)
	if len(res.Highlights) == 0 {
		t.Fatal("expected highlights for Go source")
	}

	got := make(map[string]string)
	for _, h := range res.Highlights {
		got[string(src[h.StartByte:h.EndByte])] = h.Capture
	}
	checks := map[string]string{
		"scrape":  "function",
		"Println": "function.method",
		"len":     "function.builtin",
		"helper":  "function",
	}
	for tok, want := range checks {
		if got[tok] != want {
			t.Errorf("token %q: capture = %q, want %q (all=%v)", tok, got[tok], want, got)
		}
	}
}

func TestHighlightArbiterOutcomeStrategyAndMemberExpr(t *testing.T) {
	svc := NewHighlightService()
	src := []byte(`outcome CheckoutPath {
    target: string
    reason: string
}

strategy CheckoutRouting returns CheckoutPath {
    when {
        risk.requires_review == true
    } then Manual {
        target: "manual",
    }
    else Automatic {
        target: "auto",
    }
}
`)
	res := svc.Highlight("checkout.arb", src)
	if len(res.Highlights) == 0 {
		t.Fatal("expected highlights for Arbiter outcome/strategy source")
	}
	byTok := make(map[string]map[string]bool)
	for _, h := range res.Highlights {
		tok := string(src[h.StartByte:h.EndByte])
		if byTok[tok] == nil {
			byTok[tok] = make(map[string]bool)
		}
		byTok[tok][h.Capture] = true
	}
	want := []struct {
		tok string
		cap string
	}{
		{"outcome", "keyword"},
		{"CheckoutPath", "type.definition"},
		{"target", "property"},
		{"string", "type.builtin"},
		{"strategy", "keyword"},
		{"CheckoutRouting", "function"},
		{"returns", "keyword"},
		{"requires_review", "property"},
		{"Manual", "function"},
		{"else", "keyword"},
		{"Automatic", "function"},
	}
	for _, w := range want {
		if !byTok[w.tok][w.cap] {
			t.Errorf("token %q: expected capture %q, got %v", w.tok, w.cap, byTok[w.tok])
		}
	}
}
