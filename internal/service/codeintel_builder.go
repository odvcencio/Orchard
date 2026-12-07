package service

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter/grammars"
	"m31labs.dev/canopy/pkg/index"
	"m31labs.dev/canopy/pkg/lang"
	"m31labs.dev/canopy/pkg/lang/treesitter"
	"m31labs.dev/canopy/pkg/model"
)

// newCodeIntelIndexBuilder bridges Orchard's older canopy builder with the
// newer gotreesitter registry, which now leaves some tags queries inferred
// rather than pre-populated in AllLanguages metadata.
func newCodeIntelIndexBuilder() *index.Builder {
	builder := index.NewBuilder()

	entries := append([]grammars.LangEntry(nil), grammars.AllLanguages()...)
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})

	for _, entry := range entries {
		if entry.Language == nil {
			continue
		}
		resolved := strings.TrimSpace(grammars.ResolveTagsQuery(entry))
		if resolved == "" {
			continue
		}
		entry.TagsQuery = resolved
		parser := newLazyCodeIntelParser(entry)
		for _, ext := range entry.Extensions {
			if strings.TrimSpace(ext) == "" {
				continue
			}
			builder.Register(ext, parser)
		}
	}

	return builder
}

type lazyCodeIntelParser struct {
	entry  grammars.LangEntry
	once   sync.Once
	parser lang.Parser
	err    error
}

func newLazyCodeIntelParser(entry grammars.LangEntry) lang.Parser {
	return &lazyCodeIntelParser{entry: entry}
}

func (p *lazyCodeIntelParser) Language() string {
	return p.entry.Name
}

func (p *lazyCodeIntelParser) Parse(path string, src []byte) (model.FileSummary, error) {
	p.once.Do(func() {
		parser, err := treesitter.NewParser(p.entry)
		if err != nil {
			p.err = fmt.Errorf("init parser for %q: %w", p.entry.Name, err)
			return
		}
		p.parser = parser
	})
	if p.err != nil {
		return model.FileSummary{}, p.err
	}
	return p.parser.Parse(path, src)
}
