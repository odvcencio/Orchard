package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/graft/pkg/object"
)

func TestCoordStatus(t *testing.T) {
	ctx, svc, store, _ := setupPRMergeTestService(t)
	stamp := time.Unix(1702200000, 0).UTC()
	tip := writeMainCommit(t, store, "package main\n", nil, "agent checkpoint", stamp.Unix())
	event, err := json.Marshal(map[string]any{"event": map[string]any{"commit_hash": tip}})
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.Objects.WriteBlob(&object.Blob{Data: event})
	if err != nil {
		t.Fatal(err)
	}
	eventTip, err := store.Objects.WriteBlob(&object.Blob{Data: fmt.Appendf(nil, `{"parent":%q,"event":{"event":"heartbeat"}}`, blob)})
	if err != nil {
		t.Fatal(err)
	}
	missing := object.Hash(strings.Repeat("f", 64))
	expectedRefs := map[string]object.Hash{
		"coord/feeds/zulu": tip, "coord/feeds/alpha": eventTip, "coord/feeds/no-object": missing,
		"coord/feeds/_epoch/1": blob, "coord/feeds/broken": "invalid",
		"coord/integration/release/v1": tip, "coord/integration/main": missing,
		"heads/main": tip,
	}
	for name, hash := range expectedRefs {
		if err := store.Refs.Set(name, hash); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(store.Root(), "refs", "coord", "feeds", "stale.lock"), []byte(string(tip)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, err := svc.repoSvc.GetRepoCoordStatus(ctx, "alice", "repo")
	if err != nil {
		t.Fatal(err)
	}
	want := &RepoCoordStatus{
		AgentFeeds: []CoordAgentFeed{
			{AgentID: "alpha", Ref: "refs/coord/feeds/alpha", TipCommit: string(eventTip), Author: "alice", Message: "agent checkpoint", Timestamp: &stamp},
			{AgentID: "no-object", Ref: "refs/coord/feeds/no-object", TipCommit: string(missing)},
			{AgentID: "zulu", Ref: "refs/coord/feeds/zulu", TipCommit: string(tip), Author: "alice", Message: "agent checkpoint", Timestamp: &stamp},
		},
		IntegrationQueue: []CoordIntegrationRef{
			{Target: "main", Ref: "refs/coord/integration/main", TipCommit: string(missing)},
			{Target: "release/v1", Ref: "refs/coord/integration/release/v1", TipCommit: string(tip), UpdatedAt: &stamp},
		},
	}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("coord status = %+v, want %+v", status, want)
	}
	refs, err := store.Refs.ListAll()
	if err != nil || !reflect.DeepEqual(refs, expectedRefs) {
		t.Fatalf("reading changed stored refs: %+v, %v", refs, err)
	}
}

func TestCoordStatusBoundsCombinedQueue(t *testing.T) {
	ctx, svc, store, _ := setupPRMergeTestService(t)
	tip := writeMainCommit(t, store, "package main\n", nil, "checkpoint", 1702200000)
	for i := maxCoordStatusRefs; i >= 1; i-- {
		prefix := coordIntegrationPrefix
		if i == maxCoordStatusRefs {
			prefix = coordFeedPrefix
		}
		if err := store.Refs.Set(fmt.Sprintf("%s%03d", prefix, i), tip); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Refs.Set(coordIntegrationPrefix+"zzz", tip); err != nil {
		t.Fatal(err)
	}
	status, err := svc.repoSvc.GetRepoCoordStatus(ctx, "alice", "repo")
	if err != nil {
		t.Fatal(err)
	}
	if !status.Truncated || len(status.AgentFeeds) != 1 || len(status.IntegrationQueue) != maxCoordStatusRefs-1 ||
		status.IntegrationQueue[0].Target != "001" || status.IntegrationQueue[len(status.IntegrationQueue)-1].Target != "499" {
		t.Fatalf("unexpected cap or order: truncated=%v feeds=%d queue=%d",
			status.Truncated, len(status.AgentFeeds), len(status.IntegrationQueue))
	}
}

func TestCoordStatusDoesNotCreateStorage(t *testing.T) {
	ctx, svc, store, _ := setupPRMergeTestService(t)
	if err := os.Rename(store.Root(), filepath.Join(filepath.Dir(store.Root()), "parked")); err != nil {
		t.Fatal(err)
	}
	status, err := svc.repoSvc.GetRepoCoordStatus(ctx, "alice", "repo")
	if err != nil || status == nil || status.Truncated || len(status.AgentFeeds) != 0 || len(status.IntegrationQueue) != 0 {
		t.Fatalf("empty coord status = %+v, %v", status, err)
	}
	if _, err := os.Stat(store.Root()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("repository storage was created or could not be checked: %v", err)
	}
}
