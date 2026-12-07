package service

import "testing"

func TestNewCodeIntelIndexBuilderRegistersGoParser(t *testing.T) {
	builder := newCodeIntelIndexBuilder()
	parser, ok := builder.ParserForPath("main.go")
	if !ok {
		t.Fatal("expected Go parser to be registered")
	}

	summary, err := parser.Parse("main.go", []byte("package main\n\nfunc Hello() {}\n"))
	if err != nil {
		t.Fatalf("Parse(main.go): %v", err)
	}
	if !codeIntelSummaryHasSymbol(summary, "Hello") {
		t.Fatalf("expected Hello symbol in parsed summary, got %+v", summary.Symbols)
	}
}
