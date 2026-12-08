package gotstore

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/odvcencio/graft/pkg/object"
)

// Refs manages references (branches/tags) for a bare repository on the local filesystem.
type Refs struct {
	dir string // e.g. "/data/repos/1/refs"
}

// RefCASMismatchError indicates an atomic ref update failed due to compare-and-swap mismatch.
type RefCASMismatchError struct {
	Name     string
	Expected object.Hash
	Actual   object.Hash
}

func (e *RefCASMismatchError) Error() string {
	return fmt.Sprintf("stale ref %s (expected %s, got %s)", e.Name, e.Expected, e.Actual)
}

func NewRefs(dir string) *Refs {
	return &Refs{dir: dir}
}

func (r *Refs) resolveRefPath(name string) (string, error) {
	if name == "" || name == "." || strings.ContainsAny(name, "\\\x00") || !fs.ValidPath(name) {
		return "", fmt.Errorf("invalid ref name %q", name)
	}
	if strings.HasSuffix(name, ".lock") {
		return "", fmt.Errorf("invalid ref name %q: .lock suffix is reserved", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasSuffix(seg, ".lock") {
			return "", fmt.Errorf("invalid ref name %q", name)
		}
	}
	base, err := filepath.Abs(r.dir)
	if err != nil {
		return "", err
	}
	target, err := filepath.Abs(filepath.Join(base, filepath.FromSlash(name)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("ref path %q escapes refs root", name)
	}
	return target, nil
}

func (r *Refs) resolvePrefixPath(prefix string) (string, error) {
	base, err := filepath.Abs(r.dir)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSuffix(prefix, "/")
	if trimmed == "" {
		if strings.HasPrefix(prefix, "/") {
			return "", fmt.Errorf("invalid ref prefix %q", prefix)
		}
		return base, nil
	}
	if trimmed == "." || strings.ContainsAny(trimmed, "\\\x00") || !fs.ValidPath(trimmed) {
		return "", fmt.Errorf("invalid ref prefix %q", prefix)
	}
	target, err := filepath.Abs(filepath.Join(base, filepath.FromSlash(trimmed)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("ref prefix %q escapes refs root", prefix)
	}
	return target, nil
}

// Get returns the commit hash for a reference (e.g. "heads/main").
func (r *Refs) Get(name string) (object.Hash, error) {
	if _, err := r.resolveRefPath(name); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return "", fmt.Errorf("ref %s: %w", name, err)
	}
	defer root.Close()
	data, err := root.ReadFile(filepath.FromSlash(name))
	if err != nil {
		return "", fmt.Errorf("ref %s: %w", name, err)
	}
	return object.Hash(strings.TrimSpace(string(data))), nil
}

// Set updates a reference to point to a commit hash.
func (r *Refs) Set(name string, h object.Hash) error {
	return r.Update(name, nil, &h)
}

// Update atomically compares and updates/deletes a reference.
// If expectedOld is non-nil and doesn't match the current value, returns RefCASMismatchError.
// If newHash is nil or empty, the ref is deleted.
func (r *Refs) Update(name string, expectedOld *object.Hash, newHash *object.Hash) error {
	if _, err := r.resolveRefPath(name); err != nil {
		return err
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return fmt.Errorf("open refs root: %w", err)
	}
	defer root.Close()

	osRel := filepath.FromSlash(name)
	if dir := filepath.Dir(osRel); dir != "." && dir != "" {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	lockRel := osRel + ".lock"
	f, err := root.OpenFile(lockRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		// Check if the existing lock file is stale (older than 5 minutes).
		info, statErr := root.Stat(lockRel)
		if statErr != nil {
			return fmt.Errorf("acquire ref lock %s: %w", lockRel, err)
		}
		if time.Since(info.ModTime()) < 5*time.Minute {
			return fmt.Errorf("acquire ref lock %s: %w", lockRel, err)
		}
		log.Printf("WARNING: breaking stale ref lock %s (last modified %s)", lockRel, info.ModTime())
		if removeErr := root.Remove(lockRel); removeErr != nil {
			return fmt.Errorf("remove stale ref lock %s: %w", lockRel, removeErr)
		}
		// Retry once after removing the stale lock.
		f, err = root.OpenFile(lockRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return fmt.Errorf("acquire ref lock %s after stale removal: %w", lockRel, err)
		}
	}
	current, err := r.getNoErrNotExist(name)
	if err != nil {
		f.Close()
		_ = root.Remove(lockRel)
		return err
	}
	if expectedOld != nil && current != *expectedOld {
		f.Close()
		_ = root.Remove(lockRel)
		return &RefCASMismatchError{
			Name:     name,
			Expected: *expectedOld,
			Actual:   current,
		}
	}
	if newHash == nil || *newHash == "" {
		if err := root.Remove(osRel); err != nil && !os.IsNotExist(err) {
			f.Close()
			_ = root.Remove(lockRel)
			return fmt.Errorf("delete ref %s: %w", name, err)
		}
		if err := syncParentDir(filepath.Join(r.dir, osRel)); err != nil {
			f.Close()
			_ = root.Remove(lockRel)
			return fmt.Errorf("delete ref %s: sync parent: %w", name, err)
		}
		if err := f.Close(); err != nil {
			_ = root.Remove(lockRel)
			return fmt.Errorf("close ref lock %s: %w", lockRel, err)
		}
		if err := root.Remove(lockRel); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove ref lock %s: %w", lockRel, err)
		}
		return nil
	}
	if _, err := f.WriteString(string(*newHash) + "\n"); err != nil {
		f.Close()
		_ = root.Remove(lockRel)
		return fmt.Errorf("write ref lock %s: %w", lockRel, err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = root.Remove(lockRel)
		return fmt.Errorf("sync ref lock %s: %w", lockRel, err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(lockRel)
		return fmt.Errorf("close ref lock %s: %w", lockRel, err)
	}
	if err := root.Rename(lockRel, osRel); err != nil {
		_ = root.Remove(lockRel)
		return fmt.Errorf("rename ref lock %s: %w", lockRel, err)
	}
	if err := syncParentDir(filepath.Join(r.dir, osRel)); err != nil {
		return fmt.Errorf("rename ref lock %s: sync parent: %w", lockRel, err)
	}
	return nil
}

func syncParentDir(targetPath string) error {
	d, err := os.Open(filepath.Dir(targetPath))
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

// Delete removes a reference.
func (r *Refs) Delete(name string) error {
	return r.Update(name, nil, nil)
}

// List returns all references under a prefix (e.g. "heads/" for branches).
func (r *Refs) List(prefix string) (map[string]object.Hash, error) {
	dir, err := r.resolvePrefixPath(prefix)
	if err != nil {
		return nil, err
	}
	base, err := filepath.Abs(r.dir)
	if err != nil {
		return nil, err
	}
	refs := make(map[string]object.Hash)
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.HasSuffix(d.Name(), ".lock") {
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		name := strings.ReplaceAll(rel, string(filepath.Separator), "/")
		h, err := r.Get(name)
		if err != nil {
			if os.IsNotExist(err) || strings.Contains(strings.ToLower(err.Error()), "no such file") {
				return nil
			}
			return err
		}
		refs[name] = h
		return nil
	})
	if os.IsNotExist(err) {
		return refs, nil
	}
	return refs, err
}

// ListAll returns all references.
func (r *Refs) ListAll() (map[string]object.Hash, error) {
	return r.List("")
}

// HEAD returns the default branch commit hash.
func (r *Refs) HEAD(defaultBranch string) (object.Hash, error) {
	return r.Get("heads/" + defaultBranch)
}

func (r *Refs) getNoErrNotExist(name string) (object.Hash, error) {
	h, err := r.Get(name)
	if err != nil {
		if os.IsNotExist(err) || strings.Contains(strings.ToLower(err.Error()), "no such file") {
			return "", nil
		}
		return "", err
	}
	return h, nil
}
