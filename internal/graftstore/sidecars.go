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

	sidecarVerifyMu    sync.RWMutex
	sidecarVerifyCache = make(map[string]verifiedSidecarStamp)
)

type verifiedSidecarStamp struct {
	size        int64
	modTimeNano int64
}

func isSidecarVerificationCached(absPath string, size, modTimeNano int64) bool {
	sidecarVerifyMu.RLock()
	stamp, ok := sidecarVerifyCache[absPath]
	sidecarVerifyMu.RUnlock()
	return ok && stamp.size == size && stamp.modTimeNano == modTimeNano
}

func recordSidecarVerification(absPath string, size, modTimeNano int64) {
	sidecarVerifyMu.Lock()
	if len(sidecarVerifyCache) >= 4096 {
		clear(sidecarVerifyCache)
	}
	sidecarVerifyCache[absPath] = verifiedSidecarStamp{size: size, modTimeNano: modTimeNano}
	sidecarVerifyMu.Unlock()
}

func invalidateSidecarVerification(absPath string) {
	sidecarVerifyMu.Lock()
	delete(sidecarVerifyCache, absPath)
	sidecarVerifyMu.Unlock()
}

var _ grafthttp.SidecarStore = (*RepoStore)(nil)

// ListSidecars returns metadata for the verified GTQV sidecars in the pack
// directory, validating one file at a time so listing never retains all
// sidecar payloads simultaneously in memory.
func (rs *RepoStore) ListSidecars() ([]grafthttp.SidecarInfo, error) {
	dir, err := rs.sidecarPackDir()
	if err != nil {
		return nil, err
	}
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []grafthttp.SidecarInfo{}, nil
		}
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []grafthttp.SidecarInfo{}, nil
		}
		return nil, err
	}
	defer root.Close()

	seenFolded := make(map[string]string, len(dirEntries))
	entries := make([]grafthttp.SidecarInfo, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if !strings.HasSuffix(name, ".gtqv") || strings.HasPrefix(name, ".") {
			continue
		}
		if !grafthttp.ValidSidecarName(name) {
			return nil, fmt.Errorf("%w: invalid name %q", grafthttp.ErrInvalidSidecar, name)
		}
		folded := strings.ToLower(name)
		if prev, dup := seenFolded[folded]; dup {
			return nil, fmt.Errorf("%w: duplicate GTQV sidecar %q conflicts with %q", grafthttp.ErrInvalidSidecar, name, prev)
		}
		seenFolded[folded] = name

		info, err := root.Lstat(name)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxStoredSidecarBytes {
			return nil, fmt.Errorf("%w: invalid GTQV sidecar %q (size=%d)", grafthttp.ErrInvalidSidecar, name, info.Size())
		}
		absPath := filepath.Join(dir, name)
		if isSidecarVerificationCached(absPath, info.Size(), info.ModTime().UnixNano()) {
			entries = append(entries, grafthttp.SidecarInfo{Name: name, Size: info.Size()})
			continue
		}
		file, err := root.Open(name)
		if err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(io.LimitReader(file, maxStoredSidecarBytes+1))
		_ = file.Close()
		if readErr != nil {
			return nil, readErr
		}
		if int64(len(data)) > maxStoredSidecarBytes {
			return nil, fmt.Errorf("%w: GTQV sidecar %q exceeds %d bytes", grafthttp.ErrInvalidSidecar, name, maxStoredSidecarBytes)
		}
		if err := remote.VerifyPackSidecar(remote.PackSidecar{Name: name, Data: data}); err != nil {
			return nil, fmt.Errorf("%w: %v", grafthttp.ErrInvalidSidecar, err)
		}
		recordSidecarVerification(absPath, info.Size(), info.ModTime().UnixNano())
		entries = append(entries, grafthttp.SidecarInfo{Name: name, Size: int64(len(data))})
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
	if err := remote.ImportPackSidecars(dir, []remote.PackSidecar{sidecar}); err != nil {
		return err
	}
	invalidateSidecarVerification(filepath.Join(dir, name))
	return nil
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
