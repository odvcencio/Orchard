package gotstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/odvcencio/graft/pkg/tqindex"
	"github.com/odvcencio/orchard/pkg/grafthttp"
)

func openSidecarTestRepo(t *testing.T) *RepoStore {
	t.Helper()
	rs, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func marshalTestSidecar(t *testing.T, codec *tqindex.Codec) []byte {
	t.Helper()
	data, err := tqindex.MarshalGTQV(codec, nil)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRepoStoreSidecarRoundTrip(t *testing.T) {
	rs := openSidecarTestRepo(t)
	const name = "pack-a.gtqv"
	data := marshalTestSidecar(t, tqindex.DefaultCodec())
	if entries, err := rs.ListSidecars(); len(entries) != 0 || err != nil {
		t.Fatalf("empty listing = %v, %v", entries, err)
	}
	if _, err := rs.ReadSidecar(name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing read = %v, want fs.ErrNotExist", err)
	}
	if err := rs.WriteSidecar(name, data); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(rs.Root(), "objects", "pack")
	stored, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatalf("file in the pack directory does not match the upload: %v", err)
	}
	for _, ignored := range []string{"pack-a.pack", ".staging.gtqv"} {
		if err := os.WriteFile(filepath.Join(dir, ignored), []byte("ignored"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := rs.WriteSidecar("PACK-A.gtqv", data); !errors.Is(err, grafthttp.ErrInvalidSidecar) {
		t.Fatalf("case-colliding write = %v, want invalid sidecar", err)
	}
	entries, err := rs.ListSidecars()
	want := []grafthttp.SidecarInfo{{Name: name, Size: int64(len(data))}}
	if err != nil || !slices.Equal(entries, want) {
		t.Fatalf("listing = %+v, %v, want %+v", entries, err, want)
	}
	read, err := rs.ReadSidecar(name)
	if err != nil || !bytes.Equal(read, data) {
		t.Fatalf("verified read does not match the upload: %v", err)
	}
}

func TestRepoStoreRejectsInvalidGTQV(t *testing.T) {
	rs := openSidecarTestRepo(t)
	const name = "pack-a.gtqv"
	valid := marshalTestSidecar(t, tqindex.DefaultCodec())
	if err := rs.WriteSidecar(name, valid); err != nil {
		t.Fatal(err)
	}
	badChecksum := bytes.Clone(valid)
	badChecksum[len(badChecksum)-1] ^= 1
	badBounds := bytes.Clone(valid)
	// Set the GTQV header's record count beyond the available bytes and
	// recompute the checksum so the decoder must reject it on bounds.
	binary.BigEndian.PutUint32(badBounds[8:12], ^uint32(0))
	bodyEnd := len(badBounds) - sha256.Size
	sum := sha256.Sum256(badBounds[:bodyEnd])
	copy(badBounds[bodyEnd:], sum[:])

	for _, corrupt := range [][]byte{badChecksum, badBounds} {
		if err := rs.WriteSidecar(name, corrupt); !errors.Is(err, grafthttp.ErrInvalidSidecar) {
			t.Fatalf("corrupt write = %v, want invalid sidecar", err)
		}
		read, err := rs.ReadSidecar(name)
		if err != nil || !bytes.Equal(read, valid) {
			t.Fatalf("rejected overwrite changed the installed sidecar: %v", err)
		}
	}
	path := filepath.Join(rs.Root(), "objects", "pack", name)
	if err := os.WriteFile(path, badChecksum, 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := rs.ReadSidecar(name); data != nil || err == nil {
		t.Fatalf("stored corrupt GTQV read returned %d bytes, error %v", len(data), err)
	}
	if entries, err := rs.ListSidecars(); entries != nil || err == nil {
		t.Fatalf("stored corrupt GTQV listing = %+v, %v", entries, err)
	}
}

func TestRepoStoreRejectsSidecarTraversal(t *testing.T) {
	rs := openSidecarTestRepo(t)
	data := marshalTestSidecar(t, tqindex.DefaultCodec())
	for _, name := range []string{"../escape.gtqv", "nested/escape.gtqv", `..\escape.gtqv`, "C:escape.gtqv", ".hidden.gtqv", "pack.idx", "pack\x00.gtqv"} {
		if err := rs.WriteSidecar(name, data); !errors.Is(err, grafthttp.ErrInvalidSidecar) {
			t.Errorf("write %q = %v, want invalid sidecar", name, err)
		}
		if _, err := rs.ReadSidecar(name); !errors.Is(err, grafthttp.ErrInvalidSidecar) {
			t.Errorf("read %q = %v, want invalid sidecar", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(rs.Root(), "objects", "pack")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("invalid names created the pack directory: %v", err)
	}
}

func TestRepoStoreRejectsSidecarSymlinks(t *testing.T) {
	for _, linkedPath := range []string{"objects", "objects/pack", "objects/pack/pack-a.gtqv"} {
		t.Run(linkedPath, func(t *testing.T) {
			rs := openSidecarTestRepo(t)
			data := marshalTestSidecar(t, tqindex.DefaultCodec())
			link := filepath.Join(rs.Root(), linkedPath)
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			target := t.TempDir()
			if filepath.Ext(link) == ".gtqv" {
				target = filepath.Join(target, "outside.gtqv")
				if err := os.WriteFile(target, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if err := rs.WriteSidecar("pack-a.gtqv", data); err == nil {
				t.Fatal("accepted a symbolic link on write")
			}
			if _, err := rs.ReadSidecar("pack-a.gtqv"); err == nil || errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("symbolic link read = %v, want a validation failure", err)
			}
			if _, err := rs.ListSidecars(); err == nil {
				t.Fatal("accepted a symbolic link on list")
			}
		})
	}
}

func TestRepoStoreSerializesSidecarImports(t *testing.T) {
	rs := openSidecarTestRepo(t)
	other, err := Open(rs.Root())
	if err != nil {
		t.Fatal(err)
	}
	codec := tqindex.DefaultCodec()
	a := marshalTestSidecar(t, codec)
	b := marshalTestSidecar(t, tqindex.NewCodec(codec.Spec, codec.Seed+1))
	results := make(chan error, 2)
	go func() { results <- rs.WriteSidecar("a.gtqv", a) }()
	go func() { results <- other.WriteSidecar("b.gtqv", b) }()
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("concurrent incompatible writes returned %v and %v, want exactly one success", first, second)
	}
	entries, err := rs.ListSidecars()
	if err != nil || len(entries) != 1 {
		t.Fatalf("listing after incompatible writes = %+v, %v", entries, err)
	}
}
