package gitinterop

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"os"
	"path/filepath"

	gotstore "github.com/odvcencio/orchard/internal/graftstore"
)

const maxRawGitObjectBytes = 64 << 20

func isValidGitSHA1(hash string) bool {
	if len(hash) != 40 {
		return false
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// writeRawGitObject persists canonical raw Git object bytes (commits, tags, trees)
// alongside the Graft object store so signed commits, shallow boundary commits,
// extra headers, and mode-only trees round-trip bit-for-bit identically over Git.
func writeRawGitObject(store *gotstore.RepoStore, gitHash string, data []byte) error {
	if store == nil || store.Root() == "" || !isValidGitSHA1(gitHash) {
		return nil
	}
	dir := filepath.Join(store.Root(), "gitraw", gitHash[:2])
	dst := filepath.Join(dir, gitHash[2:])
	if _, err := os.Stat(dst); err == nil {
		return nil // already persisted
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir gitraw: %w", err)
	}
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	if _, err := zw.Write(data); err != nil {
		_ = zw.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(zbuf.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// readRawGitObject returns the preserved canonical Git bytes for gitHash if stored
// and verified to hash to gitHash for gitType.
func readRawGitObject(store *gotstore.RepoStore, gitType, gitHash string) ([]byte, bool) {
	if store == nil || store.Root() == "" || !isValidGitSHA1(gitHash) {
		return nil, false
	}
	src := filepath.Join(store.Root(), "gitraw", gitHash[:2], gitHash[2:])
	compressed, err := os.ReadFile(src)
	if err != nil {
		return nil, false
	}
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, false
	}
	defer zr.Close()
	data, err := io.ReadAll(io.LimitReader(zr, maxRawGitObjectBytes+1))
	if err != nil || len(data) > maxRawGitObjectBytes {
		return nil, false
	}
	if string(GitHashBytes(gitType, data)) != gitHash {
		return nil, false
	}
	return data, true
}
