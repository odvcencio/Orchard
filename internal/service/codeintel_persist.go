package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/odvcencio/graft/pkg/object"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
	"m31labs.dev/canopy/pkg/model"
	"m31labs.dev/canopy/pkg/xref"
)

// EnsureCommitIndexed ensures a persisted semantic index exists for a commit.
// cacheKey should be "owner/repo" when available, or empty to skip cache updates.
func (s *CodeIntelService) EnsureCommitIndexed(ctx context.Context, repoID int64, store *gotstore.RepoStore, cacheKey string, commitHash object.Hash) error {
	if strings.TrimSpace(string(commitHash)) == "" || store == nil {
		return nil
	}
	if err := s.persistCommitMetadata(ctx, repoID, store, commitHash); err != nil {
		return err
	}

	key := ""
	if strings.TrimSpace(cacheKey) != "" {
		key = fmt.Sprintf("%s@%s", cacheKey, commitHash)
		if idx, ok := s.getCachedIndex(key); ok {
			s.setCommitSymbolBloom(repoID, string(commitHash), buildSymbolSearchBloomFromIndex(idx))
			return s.persistEntityIndexIfNeeded(ctx, repoID, string(commitHash), idx)
		}
	}

	if idx, ok, err := s.loadPersistedIndex(ctx, store, repoID, string(commitHash)); err == nil && ok {
		if err := s.persistEntityIndexIfNeeded(ctx, repoID, string(commitHash), idx); err != nil {
			return err
		}
		if key != "" {
			s.setCachedIndex(key, idx)
		}
		return nil
	}

	idx, err := s.buildIndexForCommit(ctx, repoID, store, cacheKey, commitHash)
	if err != nil {
		return err
	}
	if err := s.persistIndex(ctx, store, repoID, string(commitHash), idx); err != nil {
		return err
	}
	if err := s.persistEntityIndex(ctx, repoID, string(commitHash), idx); err != nil {
		return err
	}
	if key != "" {
		s.setCachedIndex(key, idx)
	}
	return nil
}

func (s *CodeIntelService) persistCommitMetadata(ctx context.Context, repoID int64, store *gotstore.RepoStore, commitHash object.Hash) error {
	if s.db == nil || repoID <= 0 || store == nil || strings.TrimSpace(string(commitHash)) == "" {
		return nil
	}
	_, _, err := s.computeAndPersistCommitGeneration(ctx, repoID, store.Objects, commitHash, make(map[object.Hash]uint64), make(map[object.Hash]int), make(map[object.Hash]bool))
	return err
}

func (s *CodeIntelService) computeAndPersistCommitGeneration(
	ctx context.Context,
	repoID int64,
	objects *object.Store,
	commitHash object.Hash,
	generations map[object.Hash]uint64,
	parentCounts map[object.Hash]int,
	visiting map[object.Hash]bool,
) (uint64, int, error) {
	if g, ok := generations[commitHash]; ok {
		return g, parentCounts[commitHash], nil
	}
	if visiting[commitHash] {
		return 0, 0, fmt.Errorf("commit graph cycle detected at %s", commitHash)
	}
	visiting[commitHash] = true
	defer delete(visiting, commitHash)

	if meta, ok, err := s.db.GetCommitMetadata(ctx, repoID, string(commitHash)); err != nil {
		return 0, 0, err
	} else if ok && meta.Generation > 0 {
		gen := uint64(meta.Generation)
		generations[commitHash] = gen
		parentCounts[commitHash] = meta.ParentCount
		return gen, meta.ParentCount, nil
	}

	commit, err := objects.ReadCommit(commitHash)
	if err != nil {
		return 0, 0, fmt.Errorf("read commit %s: %w", commitHash, err)
	}

	maxParent := uint64(0)
	parentCount := 0
	for _, parent := range commit.Parents {
		if parent == "" {
			continue
		}
		parentCount++
		parentGen, _, err := s.computeAndPersistCommitGeneration(ctx, repoID, objects, parent, generations, parentCounts, visiting)
		if err != nil {
			return 0, 0, err
		}
		if parentGen > maxParent {
			maxParent = parentGen
		}
	}

	gen := maxParent + 1
	if err := s.db.UpsertCommitMetadata(ctx, &models.CommitMetadata{
		RepoID:      repoID,
		CommitHash:  string(commitHash),
		Generation:  int64(gen),
		ParentCount: parentCount,
	}); err != nil {
		return 0, 0, err
	}
	generations[commitHash] = gen
	parentCounts[commitHash] = parentCount
	return gen, parentCount, nil
}

func (s *CodeIntelService) loadPersistedIndex(ctx context.Context, store *gotstore.RepoStore, repoID int64, commitHash string) (*model.Index, bool, error) {
	indexHash, err := s.db.GetCommitIndex(ctx, repoID, commitHash)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, false, nil
		}
		return nil, false, err
	}
	objType, raw, err := store.Objects.Read(object.Hash(indexHash))
	if err != nil {
		return nil, false, nil
	}
	if objType != repoIndexObjectType {
		return nil, false, nil
	}

	// New format: wrapped index payload with optional bloom filter metadata.
	var wrapped persistedRepoIndexObject
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Index != nil {
		if wrapped.SymbolBloom != nil {
			s.setCommitSymbolBloom(repoID, commitHash, wrapped.SymbolBloom)
		}
		return wrapped.Index, true, nil
	}

	// Backward compatibility with older index objects.
	var idx model.Index
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, false, nil
	}
	if bloom := buildSymbolSearchBloomFromIndex(&idx); bloom != nil {
		s.setCommitSymbolBloom(repoID, commitHash, bloom)
	}
	return &idx, true, nil
}

func (s *CodeIntelService) persistIndex(ctx context.Context, store *gotstore.RepoStore, repoID int64, commitHash string, idx *model.Index) error {
	if idx == nil {
		return nil
	}
	bloom := buildSymbolSearchBloomFromIndex(idx)
	payload := persistedRepoIndexObject{
		Index:       idx,
		SymbolBloom: bloom,
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	indexHash, err := store.Objects.Write(repoIndexObjectType, raw)
	if err != nil {
		return err
	}
	if bloom != nil {
		s.setCommitSymbolBloom(repoID, commitHash, bloom)
	}
	return s.db.SetCommitIndex(ctx, repoID, commitHash, string(indexHash))
}

func (s *CodeIntelService) persistEntityIndexIfNeeded(ctx context.Context, repoID int64, commitHash string, idx *model.Index) error {
	ok, err := s.db.HasEntityIndexForCommit(ctx, repoID, commitHash)
	if err == nil && ok {
		return nil
	}
	return s.persistEntityIndex(ctx, repoID, commitHash, idx)
}

func (s *CodeIntelService) persistEntityIndex(ctx context.Context, repoID int64, commitHash string, idx *model.Index) error {
	entries := make([]models.EntityIndexEntry, 0)
	if idx != nil {
		entries = buildEntityIndexEntries(repoID, commitHash, idx)
	}
	if err := s.db.SetEntityIndexEntries(ctx, repoID, commitHash, entries); err != nil {
		return err
	}
	s.setCommitSymbolBloom(repoID, commitHash, buildSymbolSearchBloomFromEntries(entries))
	return nil
}

func buildEntityIndexEntries(repoID int64, commitHash string, idx *model.Index) []models.EntityIndexEntry {
	if idx == nil {
		return nil
	}
	entries := make([]models.EntityIndexEntry, 0, idx.SymbolCount())
	for _, file := range idx.Files {
		for _, sym := range file.Symbols {
			key := symbolIndexKey(file.Path, sym)
			if strings.TrimSpace(key) == "" {
				continue
			}
			entries = append(entries, models.EntityIndexEntry{
				RepoID:     repoID,
				CommitHash: commitHash,
				FilePath:   file.Path,
				SymbolKey:  key,
				Kind:       sym.Kind,
				Name:       sym.Name,
				Signature:  sym.Signature,
				Receiver:   sym.Receiver,
				Language:   file.Language,
				StartLine:  sym.StartLine,
				EndLine:    sym.EndLine,
			})
		}
	}
	return entries
}

func symbolIndexKey(filePath string, sym model.Symbol) string {
	seed := strings.Join([]string{
		filePath,
		sym.Kind,
		sym.Name,
		sym.Signature,
		sym.Receiver,
		fmt.Sprintf("%d", sym.StartLine),
		fmt.Sprintf("%d", sym.EndLine),
	}, "\x00")
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

func (s *CodeIntelService) persistXRefGraph(ctx context.Context, repoID int64, commitHash string, graph xref.Graph) error {
	defs := make([]models.XRefDefinition, 0, len(graph.Definitions))
	for _, d := range graph.Definitions {
		defs = append(defs, models.XRefDefinition{
			RepoID:      repoID,
			CommitHash:  commitHash,
			EntityID:    d.ID,
			File:        d.File,
			PackageName: d.Package,
			Kind:        d.Kind,
			Name:        d.Name,
			Signature:   d.Signature,
			Receiver:    d.Receiver,
			StartLine:   d.StartLine,
			EndLine:     d.EndLine,
			Callable:    d.Callable,
		})
	}

	materializedEdges := graph.MaterializeEdges(graph.Edges)
	edges := make([]models.XRefEdge, 0, len(materializedEdges))
	for _, edge := range materializedEdges {
		sourceFile := edge.Caller.File
		sourceLine := 0
		if len(edge.Samples) > 0 {
			if strings.TrimSpace(edge.Samples[0].File) != "" {
				sourceFile = edge.Samples[0].File
			}
			sourceLine = edge.Samples[0].StartLine
		}
		count := edge.Count
		if count <= 0 {
			count = 1
		}
		edges = append(edges, models.XRefEdge{
			RepoID:         repoID,
			CommitHash:     commitHash,
			SourceEntityID: edge.Caller.ID,
			TargetEntityID: edge.Callee.ID,
			Kind:           "call",
			SourceFile:     sourceFile,
			SourceLine:     sourceLine,
			Resolution:     edge.Resolution,
			Count:          count,
		})
	}
	return s.db.SetCommitXRefGraph(ctx, repoID, commitHash, defs, edges)
}
