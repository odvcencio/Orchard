package service

import (
	"cmp"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/graft/pkg/entity"
	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/graft/pkg/tqindex"
	"m31labs.dev/canopy/pkg/lang/treesitter"
	"m31labs.dev/canopy/pkg/model"
	"m31labs.dev/canopy/pkg/vectorindex"
	"m31labs.dev/canopy/pkg/xref"
)

type PRIntelligenceReport struct {
	Number     int              `json:"number"`
	Base       string           `json:"base"`
	Head       string           `json:"head"`
	Changes    []PREntityChange `json:"changes"`
	Highlights []string         `json:"highlights"`
}

type PRIntelligenceEntity struct {
	Path string `json:"path"`
	EntityInfo
}

type PREntityChange struct {
	Type             string                `json:"type"`
	Before           *PRIntelligenceEntity `json:"before,omitempty"`
	After            *PRIntelligenceEntity `json:"after,omitempty"`
	MoveAndEdit      bool                  `json:"move_and_edit,omitempty"`
	SignatureChanged bool                  `json:"signature_changed,omitempty"`
	Duplicates       []PRSemanticDuplicate `json:"duplicates,omitempty"`
	BlastRadius      *PRBlastRadius        `json:"blast_radius,omitempty"`
}

type PRSemanticDuplicate struct {
	Path       string  `json:"path"`
	Name       string  `json:"name"`
	StartLine  int     `json:"start_line"`
	Similarity float32 `json:"similarity"`
}

type PRBlastRadius struct {
	CallerCount int               `json:"caller_count"`
	Risk        string            `json:"risk"`
	Callers     []xref.Definition `json:"callers"`
}

type prDeclaration struct {
	path, language string
	*entity.Entity
}

type prDeclarationChange struct {
	before, after *prDeclaration
}

// AnalyzePRIntelligence compares the PR head to its merge base with the target.
func (s *PRService) AnalyzePRIntelligence(ctx context.Context, owner, repo string, prNumber int) (*PRIntelligenceReport, error) {
	repository, err := s.repoSvc.Get(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	pr, err := s.Get(ctx, repository.ID, prNumber)
	if err != nil {
		return nil, err
	}
	store, err := s.repoSvc.OpenStoreByID(ctx, repository.ID)
	if err != nil {
		return nil, err
	}

	resolve := func(recorded, branch string) (object.Hash, error) {
		hash := object.Hash(recorded)
		if hash == "" {
			if !fs.ValidPath(branch) || branch == "." || strings.Contains(branch, "\\") {
				return "", fmt.Errorf("invalid PR branch %q", branch)
			}
			var err error
			hash, err = store.Refs.Get("heads/" + branch)
			if err != nil {
				return "", err
			}
		}
		if !validStoredObjectHash(hash) {
			return "", fmt.Errorf("invalid commit hash for branch %q", branch)
		}
		return hash, nil
	}
	head, err := resolve(pr.SourceCommit, pr.SourceBranch)
	if err != nil {
		return nil, fmt.Errorf("resolve PR head: %w", err)
	}
	target, err := resolve(pr.TargetCommit, pr.TargetBranch)
	if err != nil {
		return nil, fmt.Errorf("resolve PR target: %w", err)
	}
	base, err := s.findMergeBaseCached(ctx, pr.RepoID, store.Objects, target, head)
	if err != nil {
		return nil, fmt.Errorf("resolve PR merge base: %w", err)
	}

	report := &PRIntelligenceReport{
		Number: prNumber, Base: string(base), Head: string(head),
		Changes: []PREntityChange{}, Highlights: []string{},
	}
	if base == head {
		return report, nil
	}

	codeIntel := s.codeIntelSvc
	if codeIntel == nil {
		codeIntel = NewCodeIntelService(s.db, s.repoSvc, s.browseSvc)
	}
	baseFiles, err := codeIntel.flattenTreeForCommit(store, base)
	if err != nil {
		return nil, fmt.Errorf("read PR base files: %w", err)
	}
	headFiles, err := codeIntel.flattenTreeForCommit(store, head)
	if err != nil {
		return nil, fmt.Errorf("read PR head files: %w", err)
	}
	baseBlobs := fileEntriesByPath(baseFiles)
	changes, err := diffPRDeclarations(ctx, store.Objects, baseBlobs, fileEntriesByPath(headFiles))
	if err != nil {
		return nil, err
	}
	if err := report.analyzeChanges(ctx, codeIntel, owner, repo, base, store.Objects, baseBlobs, changes); err != nil {
		return nil, err
	}
	return report, nil
}

func diffPRDeclarations(ctx context.Context, store *object.Store, base, head map[string]FileEntry) ([]prDeclarationChange, error) {
	paths := make(map[string]struct{})
	for path, file := range base {
		if head[path].BlobHash != file.BlobHash {
			paths[path] = struct{}{}
		}
	}
	for path := range head {
		if _, existed := base[path]; !existed {
			paths[path] = struct{}{}
		}
	}

	var changes []prDeclarationChange
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		language := grammars.DetectLanguage(path)
		if language == nil {
			continue
		}
		before, err := readPRDeclarations(store, base[path], language)
		if err != nil {
			return nil, err
		}
		after, err := readPRDeclarations(store, head[path], language)
		if err != nil {
			return nil, err
		}
		for _, key := range slices.Sorted(maps.Keys(before)) {
			old, updated := before[key], after[key]
			if updated == nil || old.BodyHash != updated.BodyHash {
				changes = append(changes, prDeclarationChange{before: old, after: updated})
			}
		}
		for _, key := range slices.Sorted(maps.Keys(after)) {
			if before[key] == nil {
				changes = append(changes, prDeclarationChange{after: after[key]})
			}
		}
	}
	return matchPRMoves(changes), nil
}

func readPRDeclarations(store *object.Store, file FileEntry, language *grammars.LangEntry) (map[string]*prDeclaration, error) {
	if file.BlobHash == "" {
		return nil, nil
	}
	data, err := readBlobData(store, object.Hash(file.BlobHash))
	if err != nil {
		return nil, fmt.Errorf("read PR source %q: %w", file.Path, err)
	}
	if entity.ShouldSkipExtraction(language.Name, int64(len(data)), false) {
		return nil, nil
	}
	// Keep large functions whole so edits in a sub-chunk reach their parent.
	list, err := entity.ExtractWithOptions(file.Path, data, entity.ExtractOptions{DisableSubChunking: true})
	if err != nil {
		// Dynamically registered bespoke grammars or unsupported syntax languages
		// may have a tree-sitter highlight grammar without an entity extractor.
		if strings.Contains(strings.ToLower(err.Error()), "unsupported") {
			return nil, nil
		}
		return nil, fmt.Errorf("extract PR declarations in %q: %w", file.Path, err)
	}

	declarations := make(map[string]*prDeclaration)
	var goTypes []*entity.Entity
	if language.Name == "go" && slices.ContainsFunc(list.Entities, func(ent entity.Entity) bool { return ent.DeclKind == "type_declaration" }) {
		goTypes = extractPRGoTypes(file.Path, data)
	}
	var wrapped []model.Symbol
	if slices.ContainsFunc(list.Entities, func(ent entity.Entity) bool { return isPRWrappedDeclaration(ent.DeclKind) }) {
		if parser, err := treesitter.NewParser(*language); err == nil {
			if summary, err := parser.Parse(file.Path, data); err == nil {
				wrapped = summary.Symbols
			}
		}
	}
	for i := range list.Entities {
		ent := &list.Entities[i]
		if goTypes != nil && ent.DeclKind == "type_declaration" {
			continue
		}
		if isPRWrappedDeclaration(ent.DeclKind) {
			for _, symbol := range wrapped {
				if symbol.Name == ent.Name && symbol.StartLine >= ent.StartLine && symbol.EndLine <= ent.EndLine &&
					prDeclarationFamily(symbol.Kind) != "" {
					ent.DeclKind = symbol.Kind
					break
				}
			}
		}
		if ent.Kind == entity.KindDeclaration && ent.Name != "" && prDeclarationFamily(ent.DeclKind) != "" {
			declarations[ent.IdentityKey()] = &prDeclaration{path: file.Path, language: language.Name, Entity: ent}
		}
	}
	for _, ent := range goTypes {
		declarations[ent.IdentityKey()] = &prDeclaration{path: file.Path, language: language.Name, Entity: ent}
	}
	return declarations, nil
}

func isPRWrappedDeclaration(kind string) bool {
	return kind == "export_statement" || kind == "decorated_definition"
}

// Graft groups Go type blocks into one entity. Use each type spec so changes
// inside a shared block can be attributed to their own declarations.
func extractPRGoTypes(path string, source []byte) []*entity.Entity {
	positions := token.NewFileSet()
	file, err := parser.ParseFile(positions, path, source, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	types := []*entity.Entity{}
	ordinals := make(map[string]int)
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.TYPE {
			continue
		}
		for _, item := range group.Specs {
			spec := item.(*ast.TypeSpec)
			start := positions.PositionFor(spec.Pos(), false)
			end := positions.PositionFor(spec.End(), false)
			header := positions.PositionFor(spec.Type.Pos(), false)
			name := spec.Name.Name
			ent := &entity.Entity{
				Kind: entity.KindDeclaration, DeclKind: "type_spec", Name: name, Ordinal: ordinals[name],
				Signature: strings.TrimSpace(string(source[start.Offset:header.Offset])),
				Body:      source[start.Offset:end.Offset], StartLine: start.Line, EndLine: end.Line,
			}
			ent.ComputeHash()
			ordinals[name]++
			types = append(types, ent)
		}
	}
	return types
}

func prDeclarationFamily(kind string) string {
	switch kind {
	case "function_declaration", "function_definition", "function_item", "function_definition_item",
		"method_declaration", "method_definition", "constructor_definition", "singleton_method", "decorated_definition":
		return "callable"
	case "type_definition", "type_declaration", "type_spec", "type_alias_declaration", "typealias_declaration",
		"class_definition", "class_declaration", "class_specifier", "struct_definition", "struct_declaration",
		"struct_item", "enum_definition", "enum_declaration", "enum_item", "interface_definition",
		"interface_declaration", "trait_item", "trait_declaration", "protocol_declaration",
		"record_declaration", "object_declaration", "data_declaration":
		return "type"
	default:
		return ""
	}
}

// Exact bodies take precedence over identities. Ambiguous pairs remain
// additions and deletions.
func matchPRMoves(changes []prDeclarationChange) []prDeclarationChange {
	matched := make(map[int]bool)
	match := func(key func(*prDeclaration) string) {
		removed, added := make(map[string][]int), make(map[string][]int)
		for i, change := range changes {
			if matched[i] {
				continue
			}
			switch {
			case change.after == nil:
				k := key(change.before)
				removed[k] = append(removed[k], i)
			case change.before == nil:
				k := key(change.after)
				added[k] = append(added[k], i)
			}
		}
		for k, from := range removed {
			to := added[k]
			if len(from) == 1 && len(to) == 1 && changes[from[0]].before.path != changes[to[0]].after.path {
				changes[from[0]].after = changes[to[0]].after
				matched[to[0]] = true
			}
		}
	}
	match(func(d *prDeclaration) string { return d.language + "\x00" + d.DeclKind + "\x00" + d.BodyHash })
	match(func(d *prDeclaration) string { return d.language + "\x00" + d.IdentityKey() })

	result := make([]prDeclarationChange, 0, len(changes)-len(matched))
	for i, change := range changes {
		if !matched[i] {
			result = append(result, change)
		}
	}
	return result
}

func (report *PRIntelligenceReport) analyzeChanges(ctx context.Context, codeIntel *CodeIntelService, owner, repo string, base object.Hash, store *object.Store, blobs map[string]FileEntry, changes []prDeclarationChange) error {
	var graph *xref.Graph
	graphTried := false
	var vectors *vectorindex.Index
	vectorsTried := false
	duplicates := prDuplicateIndex{
		store: store, blobs: blobs, removed: make(map[string][]*prDeclaration),
		embeddings: make(map[prSymbolLocation][]float32), embedder: tqindex.NewStructuralEmbedder(),
	}
	for _, change := range changes {
		if change.before != nil && (change.after == nil || change.before.path != change.after.path) {
			duplicates.removed[change.before.path] = append(duplicates.removed[change.before.path], change.before)
		}
	}

	for _, edit := range changes {
		if err := ctx.Err(); err != nil {
			return err
		}
		change := edit.reportChange()
		if change.Type == "modified" || change.MoveAndEdit {
			if !graphTried {
				graphTried = true
				if idx, err := codeIntel.semanticStructuralIndex(ctx, owner, repo, base); err == nil {
					if built, err := xref.Build(idx); err == nil {
						graph = &built
					}
				}
			}
			if graph != nil {
				if radius, err := prBlastRadius(ctx, graph, edit.before, change.SignatureChanged); err == nil {
					change.BlastRadius = radius
				}
			}
		}
		if change.Type == "added" || change.Type == "modified" || change.MoveAndEdit {
			if !vectorsTried {
				vectorsTried = true
				if idx, err := codeIntel.semanticIndex(ctx, owner, repo, base); err == nil {
					vectors = idx
				}
			}
			if vectors != nil {
				if matches, err := duplicates.find(ctx, vectors, edit.after, edit.before); err == nil {
					change.Duplicates = matches
				}
			}
		}
		report.Changes = append(report.Changes, change)
		report.Highlights = append(report.Highlights, prReviewHighlights(change)...)
	}
	return nil
}

func (edit prDeclarationChange) reportChange() PREntityChange {
	change := PREntityChange{}
	if edit.before != nil {
		change.Before = &PRIntelligenceEntity{Path: edit.before.path, EntityInfo: entityToInfo(edit.before.Entity)}
	}
	if edit.after != nil {
		change.After = &PRIntelligenceEntity{Path: edit.after.path, EntityInfo: entityToInfo(edit.after.Entity)}
	}
	switch {
	case edit.before == nil:
		change.Type = "added"
	case edit.after == nil:
		change.Type = "deleted"
	case edit.before.path != edit.after.path:
		change.Type = "moved"
		change.MoveAndEdit = edit.before.BodyHash != edit.after.BodyHash
	default:
		change.Type = "modified"
	}
	if change.Before != nil && change.After != nil {
		change.SignatureChanged = hasEntityInfoSignatureChange(&change.Before.EntityInfo, &change.After.EntityInfo)
	}
	return change
}

type prSymbolLocation struct {
	path, name string
	start, end int
}

func (decl *prDeclaration) containsSymbol(symbol prSymbolLocation) bool {
	return decl != nil && decl.path == symbol.path && decl.Name == symbol.name &&
		decl.StartLine <= symbol.start && symbol.start <= decl.EndLine
}

type prDuplicateIndex struct {
	store      *object.Store
	blobs      map[string]FileEntry
	removed    map[string][]*prDeclaration
	embeddings map[prSymbolLocation][]float32
	embedder   *tqindex.StructuralEmbedder
}

func (idx *prDuplicateIndex) find(ctx context.Context, vectors *vectorindex.Index, decl, prior *prDeclaration) ([]PRSemanticDuplicate, error) {
	const shortlist, maxBodyBytes, threshold = 100, 12 << 10, 0.85
	body := strings.TrimSpace(string(decl.Body[:min(maxBodyBytes, len(decl.Body))]))
	if body == "" {
		return nil, nil
	}
	hits, err := vectors.Search(ctx, body, vectorindex.SearchOptions{Top: shortlist, Language: decl.language})
	if err != nil {
		return nil, fmt.Errorf("search PR semantic duplicates: %w", err)
	}
	// Canopy ranks candidates with quantized vectors. Apply the cutoff to the
	// exact cosine of Graft's structural body embeddings, without path weights.
	query, err := idx.embedder.EmbedChunk(ctx, tqindex.ChunkInput{Body: body})
	if err != nil {
		return nil, err
	}
	sources := make(map[string][]byte)
	var matches []PRSemanticDuplicate
	for _, hit := range hits {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if prDeclarationFamily(hit.Kind) != prDeclarationFamily(decl.DeclKind) {
			continue
		}
		location := prSymbolLocation{path: hit.File, name: hit.Name, start: hit.StartLine, end: hit.EndLine}
		if prior.containsSymbol(location) || slices.ContainsFunc(idx.removed[hit.File], func(removed *prDeclaration) bool {
			return removed.containsSymbol(location)
		}) {
			continue
		}
		vector, ok := idx.embeddings[location]
		if !ok {
			source, ok := sources[hit.File]
			if !ok {
				source, err = readSemanticBlob(idx.store, idx.blobs, hit.File)
				if err != nil {
					return nil, err
				}
				sources[hit.File] = source
			}
			code := strings.TrimSpace(string(contextSourceLines(source, hit.StartLine, hit.EndLine, maxBodyBytes)))
			vector, err = idx.embedder.EmbedChunk(ctx, tqindex.ChunkInput{Body: code})
			if err != nil {
				return nil, err
			}
			idx.embeddings[location] = vector
		}
		_, score := tqindex.ComputeDrift(query, vector)
		if score >= threshold {
			matches = append(matches, PRSemanticDuplicate{Path: hit.File, Name: hit.Name, StartLine: hit.StartLine, Similarity: score})
		}
	}
	slices.SortFunc(matches, func(a, b PRSemanticDuplicate) int {
		return cmp.Or(cmp.Compare(b.Similarity, a.Similarity), cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.StartLine, b.StartLine), cmp.Compare(a.Name, b.Name))
	})
	return matches, nil
}

func prBlastRadius(ctx context.Context, graph *xref.Graph, decl *prDeclaration, signatureChanged bool) (*PRBlastRadius, error) {
	var queue []string
	seen := make(map[string]bool)
	for _, def := range graph.Definitions {
		if def.Callable && decl.containsSymbol(prSymbolLocation{path: def.File, name: def.Name, start: def.StartLine}) {
			queue = append(queue, def.ID)
			seen[def.ID] = true
		}
	}
	radius := &PRBlastRadius{Callers: []xref.Definition{}, Risk: "low"}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, edge := range graph.IncomingEdges(queue[i]) {
			caller := graph.EdgeCaller(edge)
			if seen[caller.ID] {
				continue
			}
			seen[caller.ID] = true
			queue = append(queue, caller.ID)
			radius.Callers = append(radius.Callers, *caller)
		}
	}
	sortImpactDefinitions(radius.Callers)
	radius.CallerCount = len(radius.Callers)
	switch {
	case radius.CallerCount >= 10 || signatureChanged && radius.CallerCount >= 5:
		radius.Risk = "high"
	case radius.CallerCount >= 5 || signatureChanged:
		radius.Risk = "medium"
	}
	return radius, nil
}

func prReviewHighlights(change PREntityChange) []string {
	var highlights []string
	if change.MoveAndEdit {
		highlights = append(highlights, fmt.Sprintf("Moved and edited %s from %s to %s",
			change.After.Name, change.Before.Path, change.After.Path))
	}
	for _, duplicate := range change.Duplicates {
		highlights = append(highlights, fmt.Sprintf("Potential semantic duplicate of %s:%s (%.2f) for %s:%s",
			duplicate.Path, duplicate.Name, duplicate.Similarity, change.After.Path, change.After.Name))
	}
	if radius := change.BlastRadius; radius != nil && radius.Risk == "high" {
		highlights = append(highlights, fmt.Sprintf("High blast-radius change: %d downstream callers of %s:%s",
			radius.CallerCount, change.Before.Path, change.Before.Name))
	}
	return highlights
}
