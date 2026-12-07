package gotstore

import (
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/odvcencio/graft/pkg/remote"
	"github.com/odvcencio/orchard/pkg/grafthttp"
)

// Match Graft's on-disk pack-sidecar size limit for files created by Graft.
const maxStoredSidecarBytes = 512 << 20

// An import checks peer codecs and then publishes the new file. Serialize these
// steps across RepoStore instances that open the same repository in this process.
var (
	sidecarWriteSeed  = maphash.MakeSeed()
	sidecarWriteLocks [64]sync.Mutex
)

var _ grafthttp.SidecarStore = (*RepoStore)(nil)

// ListSidecars returns metadata for the verified sidecars in the pack directory.
func (rs *RepoStore) ListSidecars() ([]grafthttp.SidecarInfo, error) {
	dir, err := rs.sidecarPackDir()
	if err != nil {
		return nil, err
	}
	sidecars, err := remote.ExportPackSidecars(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]grafthttp.SidecarInfo, 0, len(sidecars))
	for _, sidecar := range sidecars {
		if !grafthttp.ValidSidecarName(sidecar.Name) {
			return nil, fmt.Errorf("%w: invalid name %q", grafthttp.ErrInvalidSidecar, sidecar.Name)
		}
		entries = append(entries, grafthttp.SidecarInfo{Name: sidecar.Name, Size: int64(len(sidecar.Data))})
	}
	return entries, nil
}

// ReadSidecar verifies the exact bytes it returns, including files written by Graft.
func (rs *RepoStore) ReadSidecar(name string) ([]byte, error) {
	if !grafthttp.ValidSidecarName(name) {
		return nil, fmt.Errorf("%w: invalid name %q", grafthttp.ErrInvalidSidecar, name)
	}
	dir, err := rs.sidecarPackDir()
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() || entry.Size() > maxStoredSidecarBytes {
		return nil, fmt.Errorf("expected a regular GTQV sidecar of at most %d bytes", maxStoredSidecarBytes)
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxStoredSidecarBytes+1))
	if err != nil {
		return nil, err
	}
	if err := remote.VerifyPackSidecar(remote.PackSidecar{Name: name, Data: data}); err != nil {
		return nil, err
	}
	return data, nil
}

// WriteSidecar validates and atomically installs a GTQV sidecar.
func (rs *RepoStore) WriteSidecar(name string, data []byte) error {
	if !grafthttp.ValidSidecarName(name) {
		return fmt.Errorf("%w: invalid name %q", grafthttp.ErrInvalidSidecar, name)
	}
	sidecar := remote.PackSidecar{Name: name, Data: data}
	if err := remote.VerifyPackSidecar(sidecar); err != nil {
		return fmt.Errorf("%w: %v", grafthttp.ErrInvalidSidecar, err)
	}
	dir, err := rs.sidecarPackDir()
	if err != nil {
		return err
	}
	lock := &sidecarWriteLocks[maphash.String(sidecarWriteSeed, dir)%uint64(len(sidecarWriteLocks))]
	lock.Lock()
	defer lock.Unlock()

	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	foldedName := strings.ToLower(name)
	for _, entry := range entries {
		if entry.Name() == name && !entry.Type().IsRegular() {
			return fmt.Errorf("GTQV sidecar destination %q is not a regular file", name)
		}
		if entry.Name() != name && strings.HasSuffix(entry.Name(), ".gtqv") && strings.ToLower(entry.Name()) == foldedName {
			return fmt.Errorf("%w: duplicate name %q", grafthttp.ErrInvalidSidecar, name)
		}
	}
	return remote.ImportPackSidecars(dir, []remote.PackSidecar{sidecar})
}

func (rs *RepoStore) sidecarPackDir() (string, error) {
	objects := filepath.Join(rs.root, "objects")
	info, err := os.Lstat(objects)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("GTQV objects path is not a directory")
	}
	pack := filepath.Join(objects, "pack")
	info, err = os.Lstat(pack)
	if errors.Is(err, fs.ErrNotExist) {
		return pack, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("GTQV pack path is not a directory")
	}
	return pack, nil
}
