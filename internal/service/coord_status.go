package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
)

const (
	coordFeedPrefix        = "coord/feeds/"
	coordIntegrationPrefix = "coord/integration/"
	maxCoordStatusRefs     = 500
)

type RepoCoordStatus struct {
	AgentFeeds       []CoordAgentFeed      `json:"agent_feeds"`
	IntegrationQueue []CoordIntegrationRef `json:"integration_queue"`
	Truncated        bool                  `json:"truncated"`
}

type CoordAgentFeed struct {
	AgentID   string     `json:"agent_id"`
	Ref       string     `json:"ref"`
	TipCommit string     `json:"tip_commit"` // A Graft feed event can use a blob hash.
	Author    string     `json:"author,omitempty"`
	Message   string     `json:"message,omitempty"`
	Timestamp *time.Time `json:"timestamp,omitempty"`
}

type CoordIntegrationRef struct {
	Target    string     `json:"target"`
	Ref       string     `json:"ref"`
	TipCommit string     `json:"tip_commit"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// GetRepoCoordStatus reads the hosted refs without opening a working tree or
// creating a bare store. Each ref is reported at the tip read during listing.
func (s *RepoService) GetRepoCoordStatus(ctx context.Context, owner, repo string) (*RepoCoordStatus, error) {
	repository, err := s.Get(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	root := repository.StoragePath
	if root == "" || root == "pending" {
		root = s.resolveStoragePath(ctx, repository)
	}
	refs := gotstore.NewRefs(filepath.Join(root, "refs"))
	objects := object.NewStore(filepath.Join(root, "objects"))

	feeds, err := refs.List(coordFeedPrefix)
	if err != nil {
		return nil, fmt.Errorf("list agent feed refs: %w", err)
	}
	integration, err := refs.List(coordIntegrationPrefix)
	if err != nil {
		return nil, fmt.Errorf("list integration refs: %w", err)
	}

	status := &RepoCoordStatus{AgentFeeds: []CoordAgentFeed{}, IntegrationQueue: []CoordIntegrationRef{}}
	remaining := maxCoordStatusRefs
	for _, ref := range slices.Sorted(maps.Keys(feeds)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		agent, valid := strings.CutPrefix(ref, coordFeedPrefix)
		tip := feeds[ref]
		// Graft keeps epoch checkpoints in a nested namespace.
		if !valid || agent == "" || strings.Contains(agent, "/") || strings.HasSuffix(ref, ".lock") || !validStoredObjectHash(tip) {
			continue
		}
		if remaining == 0 {
			status.Truncated = true
			break
		}
		feed := CoordAgentFeed{AgentID: agent, Ref: "refs/" + ref, TipCommit: string(tip)}
		if commit := readCoordFeedCommit(ctx, objects, tip); commit != nil {
			author := maskAuthorEmail(commit.Author)
			feed.Author = author[:min(len(author), 512)]
			feed.Message = commit.Message[:min(len(commit.Message), 4096)]
			feed.Timestamp = coordCommitTime(commit)
		}
		status.AgentFeeds = append(status.AgentFeeds, feed)
		remaining--
	}
	for _, ref := range slices.Sorted(maps.Keys(integration)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		target, valid := strings.CutPrefix(ref, coordIntegrationPrefix)
		tip := integration[ref]
		if !valid || target == "" || strings.HasSuffix(ref, ".lock") || !validStoredObjectHash(tip) {
			continue
		}
		if remaining == 0 {
			status.Truncated = true
			break
		}
		item := CoordIntegrationRef{Target: target, Ref: "refs/" + ref, TipCommit: string(tip)}
		if commit, err := objects.ReadCommit(tip); err == nil {
			item.UpdatedAt = coordCommitTime(commit)
		}
		status.IntegrationQueue = append(status.IntegrationQueue, item)
		remaining--
	}
	return status, ctx.Err()
}

func validStoredObjectHash(hash object.Hash) bool {
	if len(hash) != sha256.Size*2 {
		return false
	}
	var decoded [sha256.Size]byte
	_, err := hex.Decode(decoded[:], []byte(hash))
	return err == nil
}

func readCoordFeedCommit(ctx context.Context, store *object.Store, tip object.Hash) *object.CommitObj {
	// A status request can follow recent activity without walking the full feed.
	const maxFeedEntries = 32
	for range maxFeedEntries {
		if ctx.Err() != nil || !validStoredObjectHash(tip) {
			break
		}
		kind, data, err := store.Read(tip)
		if err != nil {
			break
		}
		if kind == object.TypeCommit {
			commit, _ := object.UnmarshalCommit(data)
			return commit
		}
		if kind != object.TypeBlob {
			break
		}
		var entry struct {
			Parent object.Hash `json:"parent"`
			Event  struct {
				CommitHash object.Hash `json:"commit_hash"`
			} `json:"event"`
		}
		if json.Unmarshal(data, &entry) != nil {
			break
		}
		if validStoredObjectHash(entry.Event.CommitHash) {
			if commit, err := store.ReadCommit(entry.Event.CommitHash); err == nil {
				return commit
			}
		}
		tip = entry.Parent
	}
	return nil
}

func coordCommitTime(commit *object.CommitObj) *time.Time {
	stamp := time.Unix(commit.Timestamp, 0).UTC()
	if stamp.Year() < 0 || stamp.Year() > 9999 {
		return nil
	}
	return &stamp
}
