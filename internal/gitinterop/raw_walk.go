package gitinterop

import (
	"bytes"
	"context"
	"encoding/hex"
	"strings"

	gotstore "github.com/odvcencio/orchard/internal/graftstore"
)

type statefulSSHContextKey struct{}

func withStatefulSSHContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, statefulSSHContextKey{}, true)
}

func isStatefulSSHContext(ctx context.Context) bool {
	v, _ := ctx.Value(statefulSSHContextKey{}).(bool)
	return v
}

// parseTenantSSHUser supports an optional "<tenant>+<user>" prefix for multi-tenant
// Git SSH sessions while leaving plain usernames (e.g. "git" or "alice") untouched.
func parseTenantSSHUser(raw string) (tenantID, sshUser string) {
	raw = strings.TrimSpace(raw)
	if idx := strings.IndexByte(raw, '+'); idx > 0 && idx < len(raw)-1 {
		return strings.TrimSpace(raw[:idx]), strings.TrimSpace(raw[idx+1:])
	}
	return "", raw
}

// appendReachableRawGitObjects walks preserved raw Git objects referenced by
// raw Git commits and trees so Git objects that map to the same native Graft ID
// (such as two Git trees differing only in file mode 100644 vs 100755) are both
// emitted by their distinct Git SHA-1s.
func appendReachableRawGitObjects(store *gotstore.RepoStore, startType int, startData []byte, sentGit map[string]bool, packObjects *[]PackfileObject) {
	type queueItem struct {
		objType int
		data    []byte
	}
	queue := []queueItem{{objType: startType, data: startData}}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		switch cur.objType {
		case OBJ_COMMIT:
			for _, ref := range parseRawGitCommitObjectRefs(cur.data) {
				if sentGit[ref.gitID] {
					continue
				}
				if raw, ok := readRawGitObject(store, packTypeToString(ref.objType), ref.gitID); ok {
					sentGit[ref.gitID] = true
					*packObjects = append(*packObjects, PackfileObject{Type: ref.objType, Data: raw})
					if ref.objType == OBJ_TREE || ref.objType == OBJ_COMMIT {
						queue = append(queue, queueItem{objType: ref.objType, data: raw})
					}
				}
			}
		case OBJ_TREE:
			for _, ref := range parseRawGitTreeObjectRefs(cur.data) {
				if sentGit[ref.gitID] {
					continue
				}
				if raw, ok := readRawGitObject(store, packTypeToString(ref.objType), ref.gitID); ok {
					sentGit[ref.gitID] = true
					*packObjects = append(*packObjects, PackfileObject{Type: ref.objType, Data: raw})
					if ref.objType == OBJ_TREE {
						queue = append(queue, queueItem{objType: ref.objType, data: raw})
					}
				}
			}
		}
	}
}

type rawGitObjRef struct {
	objType int
	gitID   string
}

func parseRawGitCommitObjectRefs(data []byte) []rawGitObjRef {
	header := data
	if idx := bytes.Index(data, []byte("\n\n")); idx >= 0 {
		header = data[:idx]
	}
	var refs []rawGitObjRef
	for _, line := range bytes.Split(header, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("tree ")) {
			id := strings.TrimSpace(string(line[len("tree "):]))
			if len(id) == 40 {
				refs = append(refs, rawGitObjRef{objType: OBJ_TREE, gitID: id})
			}
		}
	}
	return refs
}

func parseRawGitTreeObjectRefs(data []byte) []rawGitObjRef {
	var refs []rawGitObjRef
	i := 0
	for i < len(data) {
		spaceIdx := bytes.IndexByte(data[i:], ' ')
		if spaceIdx <= 0 {
			break
		}
		mode := string(data[i : i+spaceIdx])
		i += spaceIdx + 1
		nulIdx := bytes.IndexByte(data[i:], 0)
		if nulIdx < 0 || i+nulIdx+1+20 > len(data) {
			break
		}
		shaBytes := data[i+nulIdx+1 : i+nulIdx+1+20]
		i += nulIdx + 1 + 20
		objType := OBJ_BLOB
		if mode == "40000" || mode == "040000" {
			objType = OBJ_TREE
		} else if mode == "160000" {
			continue // gitlink/submodule
		}
		refs = append(refs, rawGitObjRef{
			objType: objType,
			gitID:   hex.EncodeToString(shaBytes),
		})
	}
	return refs
}
