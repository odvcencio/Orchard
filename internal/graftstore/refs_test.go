package gotstore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
)

func TestRefsRejectTraversalAndLockNames(t *testing.T) {
	base := t.TempDir()
	refsDir := filepath.Join(base, "refs")
	refs := NewRefs(refsDir)

	outside := filepath.Join(base, "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	badNames := []string{
		"",
		".",
		"..",
		"../secret.txt",
		"heads/../../secret.txt",
		"/etc/passwd",
		"heads\\main",
		"heads/main.lock",
		"heads/sub.lock/foo",
		"heads//main",
	}
	h := object.Hash("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	for _, name := range badNames {
		if _, err := refs.Get(name); err == nil {
			t.Errorf("Get(%q) unexpectedly succeeded", name)
		}
		if err := refs.Set(name, h); err == nil {
			t.Errorf("Set(%q) unexpectedly succeeded", name)
		}
		if err := refs.Delete(name); err == nil {
			t.Errorf("Delete(%q) unexpectedly succeeded", name)
		}
	}
	if _, err := refs.List("../"); err == nil {
		t.Error("List(\"../\") unexpectedly succeeded")
	}

	// Ensure outside file was not modified or deleted.
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "top-secret\n" {
		t.Fatalf("outside file altered: err=%v data=%q", err, string(data))
	}
}

func TestRefsDeleteRemovesRefAndLockCleanly(t *testing.T) {
	refsDir := filepath.Join(t.TempDir(), "refs")
	refs := NewRefs(refsDir)
	h := object.Hash("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")

	if err := refs.Set("heads/feature", h); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := refs.Update("heads/feature", &h, nil); err != nil {
		t.Fatalf("Update delete: %v", err)
	}
	if _, err := refs.Get("heads/feature"); err == nil {
		t.Fatal("expected deleted ref to return error on Get")
	}
	if _, err := os.Stat(filepath.Join(refsDir, "heads", "feature.lock")); !os.IsNotExist(err) {
		t.Fatalf("expected lock file to be cleaned up, stat err=%v", err)
	}
}
