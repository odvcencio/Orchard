package service

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/odvcencio/gotreesitter/grammars"
	tsgrep "github.com/odvcencio/gotreesitter/grep"
	"github.com/odvcencio/graft/pkg/entity"
	"github.com/odvcencio/graft/pkg/object"
)

// grepPolicy holds the parse gateway's default policy, used to apply
// consistent file-filtering heuristics (binary detection, skip extensions,
// large-file threshold) when grepping blobs from the object store.
var grepPolicy = grammars.DefaultPolicy()

// grepSkipExtension returns true if the file path has a suffix that the
// gateway policy considers non-parseable (e.g. .min.js, .min.css, .map, .wasm).
func grepSkipExtension(filePath string) bool {
	base := path.Base(filePath)
	for _, ext := range grepPolicy.SkipExtensions {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	return false
}

// grepSkipBlob returns true if the blob data should be skipped based on the
// gateway's policy: binary detection (NUL in first 8 KB) or size exceeding
// the large-file threshold.
func grepSkipBlob(data []byte) bool {
	// Large-file check.
	if int64(len(data)) >= grepPolicy.LargeFileThreshold {
		return true
	}
	// Binary detection: NUL byte in first 8 KB.
	end := len(data)
	if end > 8192 {
		end = 8192
	}
	for i := 0; i < end; i++ {
		if data[i] == 0 {
			return true
		}
	}
	return false
}

// GrepResult represents a single structural match against a file.
type GrepResult struct {
	File        string            `json:"file"`
	StartLine   int               `json:"start_line"`
	EndLine     int               `json:"end_line"`
	MatchedText string            `json:"matched_text"`
	Captures    map[string]string `json:"captures,omitempty"`
	EntityName  string            `json:"entity_name,omitempty"`
	EntityKind  string            `json:"entity_kind,omitempty"`
	EntityKey   string            `json:"entity_key,omitempty"`
}

// GrepReplaceResult represents a structural match with a computed replacement.
type GrepReplaceResult struct {
	File        string            `json:"file"`
	StartLine   int               `json:"start_line"`
	EndLine     int               `json:"end_line"`
	MatchedText string            `json:"matched_text"`
	Captures    map[string]string `json:"captures,omitempty"`
	Replacement string            `json:"replacement"`
	EntityName  string            `json:"entity_name,omitempty"`
	EntityKind  string            `json:"entity_kind,omitempty"`
	EntityKey   string            `json:"entity_key,omitempty"`
	Diagnostics []string          `json:"diagnostics,omitempty"`
}

// GrepRequest is the JSON body for the grep endpoint.
type GrepRequest struct {
	Pattern     string `json:"pattern"`
	Lang        string `json:"lang,omitempty"`
	PathPattern string `json:"path_pattern,omitempty"`
}

// GrepReplaceRequest is the JSON body for the grep/replace endpoint.
type GrepReplaceRequest struct {
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
	Lang        string `json:"lang,omitempty"`
	PathPattern string `json:"path_pattern,omitempty"`
	Preview     bool   `json:"preview"`
}

// GrepStructural finds structural pattern matches across all files in a repo at a ref.
func (s *CodeIntelService) GrepStructural(ctx context.Context, owner, repo, ref string, req GrepRequest) ([]GrepResult, error) {
	commitHash, err := s.browseSvc.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		return nil, fmt.Errorf("resolve ref: %w", err)
	}
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}

	files, err := s.flattenTreeForCommit(store, commitHash)
	if err != nil {
		return nil, fmt.Errorf("flatten tree: %w", err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	const (
		maxGrepScannedBytes = 64 << 20
		maxGrepResults      = 2000
	)
	var (
		results      []GrepResult
		scannedBytes int
	)
	for _, fe := range files {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if scannedBytes >= maxGrepScannedBytes || len(results) >= maxGrepResults {
			break
		}
		if !grepPathMatches(fe.Path, req.PathPattern) {
			continue
		}
		if grepSkipExtension(fe.Path) {
			continue
		}

		langEntry := grammars.DetectLanguage(fe.Path)
		if langEntry == nil {
			continue
		}
		// If the caller specified a language filter, skip non-matching files.
		if req.Lang != "" && !strings.EqualFold(langEntry.Name, req.Lang) {
			continue
		}

		blob, err := store.Objects.ReadBlob(object.Hash(fe.BlobHash))
		if err != nil {
			continue
		}
		scannedBytes += len(blob.Data)
		if grepSkipBlob(blob.Data) {
			continue
		}

		lang := langEntry.Language()
		matches, err := tsgrep.Match(lang, req.Pattern, blob.Data)
		if err != nil || len(matches) == 0 {
			continue
		}

		// Extract entities for context enrichment.
		entities := extractEntitiesForGrep(fe.Path, blob.Data)

		for _, m := range matches {
			if len(results) >= maxGrepResults {
				break
			}
			gr := grepResultFromMatch(fe.Path, blob.Data, m, entities)
			results = append(results, gr)
		}
	}

	if results == nil {
		results = []GrepResult{}
	}
	return results, nil
}

// GrepStructuralReplace finds structural matches and computes replacements.
func (s *CodeIntelService) GrepStructuralReplace(ctx context.Context, owner, repo, ref string, req GrepReplaceRequest) ([]GrepReplaceResult, error) {
	commitHash, err := s.browseSvc.ResolveRef(ctx, owner, repo, ref)
	if err != nil {
		return nil, fmt.Errorf("resolve ref: %w", err)
	}
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}

	files, err := s.flattenTreeForCommit(store, commitHash)
	if err != nil {
		return nil, fmt.Errorf("flatten tree: %w", err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	const (
		maxReplaceScannedBytes = 64 << 20
		maxReplaceResults      = 2000
		maxReplaceOutputBytes  = 16 << 20
	)
	var (
		results      []GrepReplaceResult
		scannedBytes int
		outputBytes  int
	)
	for _, fe := range files {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if scannedBytes >= maxReplaceScannedBytes || len(results) >= maxReplaceResults || outputBytes >= maxReplaceOutputBytes {
			break
		}
		if !grepPathMatches(fe.Path, req.PathPattern) {
			continue
		}
		if grepSkipExtension(fe.Path) {
			continue
		}

		langEntry := grammars.DetectLanguage(fe.Path)
		if langEntry == nil {
			continue
		}
		if req.Lang != "" && !strings.EqualFold(langEntry.Name, req.Lang) {
			continue
		}

		blob, err := store.Objects.ReadBlob(object.Hash(fe.BlobHash))
		if err != nil {
			continue
		}
		scannedBytes += len(blob.Data)
		if grepSkipBlob(blob.Data) {
			continue
		}

		lang := langEntry.Language()
		rr, err := tsgrep.Replace(lang, req.Pattern, req.Replacement, blob.Data)
		if err != nil || len(rr.Edits) == 0 {
			continue
		}

		// Also run Match to get captures for each edit.
		matches, _ := tsgrep.Match(lang, req.Pattern, blob.Data)
		entities := extractEntitiesForGrep(fe.Path, blob.Data)

		// Build a lookup from startByte to match for capture info.
		matchByStart := make(map[uint32]tsgrep.Result, len(matches))
		for _, m := range matches {
			matchByStart[m.StartByte] = m
		}

		var fileDiags []string
		for _, d := range rr.Diagnostics {
			fileDiags = append(fileDiags, d.Message)
		}

		for _, edit := range rr.Edits {
			if len(results) >= maxReplaceResults || outputBytes >= maxReplaceOutputBytes {
				break
			}
			startLine := byteOffsetToLine(blob.Data, edit.StartByte) + 1
			endLine := byteOffsetToLine(blob.Data, edit.EndByte) + 1
			matchedText := safeSlice(blob.Data, edit.StartByte, edit.EndByte)
			replText := string(edit.Replacement)
			outputBytes += len(matchedText) + len(replText)

			captures := make(map[string]string)
			if m, ok := matchByStart[edit.StartByte]; ok {
				for name, cap := range m.Captures {
					captures[name] = string(cap.Text)
				}
			}

			eName, eKind, eKey := findEnclosingEntity(entities, int(edit.StartByte), int(edit.EndByte))

			results = append(results, GrepReplaceResult{
				File:        fe.Path,
				StartLine:   startLine,
				EndLine:     endLine,
				MatchedText: matchedText,
				Captures:    captures,
				Replacement: replText,
				EntityName:  eName,
				EntityKind:  eKind,
				EntityKey:   eKey,
				Diagnostics: fileDiags,
			})
		}
	}

	if results == nil {
		results = []GrepReplaceResult{}
	}
	return results, nil
}

// grepPathMatches checks if a file path matches the given glob pattern.
// An empty pattern matches everything.
func grepPathMatches(filePath, pattern string) bool {
	if pattern == "" {
		return true
	}
	// Match against the full path and the base name.
	if matched, _ := path.Match(pattern, filePath); matched {
		return true
	}
	if matched, _ := path.Match(pattern, path.Base(filePath)); matched {
		return true
	}
	return false
}

// grepResultFromMatch converts a tsgrep.Result to a GrepResult with entity context.
func grepResultFromMatch(filePath string, source []byte, m tsgrep.Result, entities *entity.EntityList) GrepResult {
	startLine := byteOffsetToLine(source, m.StartByte) + 1
	endLine := byteOffsetToLine(source, m.EndByte) + 1
	matchedText := safeSlice(source, m.StartByte, m.EndByte)

	captures := make(map[string]string, len(m.Captures))
	for name, cap := range m.Captures {
		captures[name] = string(cap.Text)
	}

	eName, eKind, eKey := findEnclosingEntity(entities, int(m.StartByte), int(m.EndByte))

	return GrepResult{
		File:        filePath,
		StartLine:   startLine,
		EndLine:     endLine,
		MatchedText: matchedText,
		Captures:    captures,
		EntityName:  eName,
		EntityKind:  eKind,
		EntityKey:   eKey,
	}
}

// extractEntitiesForGrep extracts entities from a file, returning nil on error.
func extractEntitiesForGrep(filePath string, source []byte) *entity.EntityList {
	el, err := entity.Extract(filePath, source)
	if err != nil {
		return nil
	}
	return el
}

// findEnclosingEntity finds the entity that encloses the given byte range.
func findEnclosingEntity(el *entity.EntityList, startByte, endByte int) (name, kind, key string) {
	if el == nil {
		return "", "", ""
	}
	for i := range el.Entities {
		e := &el.Entities[i]
		if int(e.StartByte) <= startByte && int(e.EndByte) >= endByte {
			return e.Name, e.Kind.String(), e.IdentityKey()
		}
	}
	return "", "", ""
}

// byteOffsetToLine returns the 0-based line number for a byte offset.
func byteOffsetToLine(source []byte, offset uint32) int {
	if int(offset) > len(source) {
		offset = uint32(len(source))
	}
	return bytes.Count(source[:offset], []byte{'\n'})
}

// GrepDiff finds structural pattern matches scoped to files changed between two refs.
func (s *CodeIntelService) GrepDiff(ctx context.Context, owner, repo, base, head string, req GrepRequest) ([]GrepResult, error) {
	baseHash, err := s.browseSvc.ResolveRef(ctx, owner, repo, base)
	if err != nil {
		return nil, fmt.Errorf("resolve base ref: %w", err)
	}
	headHash, err := s.browseSvc.ResolveRef(ctx, owner, repo, head)
	if err != nil {
		return nil, fmt.Errorf("resolve head ref: %w", err)
	}
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}

	// Flatten both trees and find changed files.
	baseCommit, err := store.Objects.ReadCommit(baseHash)
	if err != nil {
		return nil, fmt.Errorf("read base commit: %w", err)
	}
	headCommit, err := store.Objects.ReadCommit(headHash)
	if err != nil {
		return nil, fmt.Errorf("read head commit: %w", err)
	}

	baseFiles, err := flattenTree(store.Objects, baseCommit.TreeHash, "")
	if err != nil {
		return nil, fmt.Errorf("flatten base tree: %w", err)
	}
	headFiles, err := flattenTree(store.Objects, headCommit.TreeHash, "")
	if err != nil {
		return nil, fmt.Errorf("flatten head tree: %w", err)
	}

	baseMap := make(map[string]FileEntry, len(baseFiles))
	for _, f := range baseFiles {
		baseMap[f.Path] = f
	}

	// Identify changed files in head (added or modified).
	var changedHeadFiles []FileEntry
	for _, f := range headFiles {
		baseEntry, exists := baseMap[f.Path]
		if !exists || baseEntry.BlobHash != f.BlobHash {
			changedHeadFiles = append(changedHeadFiles, f)
		}
	}

	sort.Slice(changedHeadFiles, func(i, j int) bool {
		return changedHeadFiles[i].Path < changedHeadFiles[j].Path
	})

	// Run structural grep only on changed files at the head ref.
	var results []GrepResult
	for _, fe := range changedHeadFiles {
		if !grepPathMatches(fe.Path, req.PathPattern) {
			continue
		}
		if grepSkipExtension(fe.Path) {
			continue
		}

		langEntry := grammars.DetectLanguage(fe.Path)
		if langEntry == nil {
			continue
		}
		if req.Lang != "" && !strings.EqualFold(langEntry.Name, req.Lang) {
			continue
		}

		blob, err := store.Objects.ReadBlob(object.Hash(fe.BlobHash))
		if err != nil {
			continue
		}
		if grepSkipBlob(blob.Data) {
			continue
		}

		lang := langEntry.Language()
		matches, err := tsgrep.Match(lang, req.Pattern, blob.Data)
		if err != nil || len(matches) == 0 {
			continue
		}

		entities := extractEntitiesForGrep(fe.Path, blob.Data)

		for _, m := range matches {
			gr := grepResultFromMatch(fe.Path, blob.Data, m, entities)
			results = append(results, gr)
		}
	}

	if results == nil {
		results = []GrepResult{}
	}
	return results, nil
}

// safeSlice returns a string slice of source[start:end] with bounds checking.
func safeSlice(source []byte, start, end uint32) string {
	if int(start) > len(source) {
		start = uint32(len(source))
	}
	if int(end) > len(source) {
		end = uint32(len(source))
	}
	if start > end {
		return ""
	}
	return string(source[start:end])
}
