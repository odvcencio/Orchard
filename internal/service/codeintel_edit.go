package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/odvcencio/graft/pkg/entity"
	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/apperr"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
)

// EntityEditRequest is the JSON body for the entity edit endpoint.
type EntityEditRequest struct {
	Ref       string `json:"ref"`
	File      string `json:"file"`
	EntityKey string `json:"entity_key"`
	Operation string `json:"operation"` // "replace_body", "insert_before", "insert_after", "delete"
	Content   string `json:"content"`   // New content (not needed for delete)
	Branch    string `json:"branch"`    // Branch to commit to (defaults to ref)
	Message   string `json:"message"`   // Commit message (auto-generated if empty)
	Author    string `json:"author"`    // Commit author (optional)
}

// EntityEditResult is the response from the entity edit endpoint.
type EntityEditResult struct {
	CommitHash string      `json:"commit_hash"`
	Branch     string      `json:"branch"`
	File       string      `json:"file"`
	EntityKey  string      `json:"entity_key"`
	Operation  string      `json:"operation"`
	Entity     *EntityInfo `json:"entity,omitempty"`
}

// EntityEdit applies a structural edit operation to a specific entity.
func (s *CodeIntelService) EntityEdit(ctx context.Context, owner, repo string, req EntityEditRequest) (*EntityEditResult, error) {
	// Validate operation.
	switch req.Operation {
	case "replace_body", "insert_before", "insert_after", "delete":
		// valid
	default:
		return nil, fmt.Errorf("invalid operation %q: must be replace_body, insert_before, insert_after, or delete", req.Operation)
	}
	if req.Operation != "delete" && req.Content == "" {
		return nil, fmt.Errorf("content is required for operation %q", req.Operation)
	}
	if req.File == "" {
		return nil, fmt.Errorf("file is required")
	}
	if req.EntityKey == "" {
		return nil, fmt.Errorf("entity_key is required")
	}
	if req.Ref == "" {
		return nil, fmt.Errorf("ref is required")
	}

	branch := req.Branch
	if branch == "" {
		branch = req.Ref
	}

	// Resolve the ref and get the file content.
	commitHash, err := s.browseSvc.ResolveRef(ctx, owner, repo, req.Ref)
	if err != nil {
		return nil, fmt.Errorf("resolve ref: %w", err)
	}
	store, err := s.repoSvc.OpenStore(ctx, owner, repo)
	if err != nil {
		return nil, err
	}

	// Capture destination branch existence and expected old hash at admission so
	// a concurrent branch deletion is never silently undone by falling back to
	// expected-absent creation.
	refName := "heads/" + branch
	expectedOld := commitHash
	if existingHash, getErr := store.Refs.Get(refName); getErr != nil {
		if !errors.Is(getErr, os.ErrNotExist) && !strings.Contains(strings.ToLower(getErr.Error()), "no such file") {
			return nil, fmt.Errorf("read target branch ref: %w", getErr)
		}
		if req.Branch == "" || req.Branch == req.Ref {
			return nil, fmt.Errorf("target branch %q does not exist", branch)
		}
		expectedOld = ""
	} else {
		expectedOld = existingHash
	}

	commit, err := store.Objects.ReadCommit(commitHash)
	if err != nil {
		return nil, fmt.Errorf("read commit: %w", err)
	}

	blobHash, err := findBlob(store.Objects, commit.TreeHash, req.File)
	if err != nil {
		return nil, fmt.Errorf("find file: %w", err)
	}

	blob, err := store.Objects.ReadBlob(blobHash)
	if err != nil {
		return nil, fmt.Errorf("read blob: %w", err)
	}

	// Extract entities and find the matching one.
	el, err := entity.Extract(req.File, blob.Data)
	if err != nil {
		return nil, fmt.Errorf("extract entities: %w", err)
	}

	var target *entity.Entity
	for i := range el.Entities {
		if el.Entities[i].IdentityKey() == req.EntityKey {
			target = &el.Entities[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("entity not found: %s", req.EntityKey)
	}

	// Apply the operation.
	source := blob.Data
	var modified []byte

	switch req.Operation {
	case "replace_body":
		modified = make([]byte, 0, int(target.StartByte)+len(req.Content)+len(source)-int(target.EndByte))
		modified = append(modified, source[:target.StartByte]...)
		modified = append(modified, []byte(req.Content)...)
		modified = append(modified, source[target.EndByte:]...)

	case "insert_before":
		modified = make([]byte, 0, len(source)+len(req.Content))
		modified = append(modified, source[:target.StartByte]...)
		modified = append(modified, []byte(req.Content)...)
		modified = append(modified, source[target.StartByte:]...)

	case "insert_after":
		modified = make([]byte, 0, len(source)+len(req.Content))
		modified = append(modified, source[:target.EndByte]...)
		modified = append(modified, []byte(req.Content)...)
		modified = append(modified, source[target.EndByte:]...)

	case "delete":
		modified = make([]byte, 0, len(source)-int(target.EndByte-target.StartByte))
		modified = append(modified, source[:target.StartByte]...)
		modified = append(modified, source[target.EndByte:]...)
	}

	// Create a commit with the modified file using the EditService pattern.
	message := req.Message
	if message == "" {
		message = fmt.Sprintf("%s entity %s in %s", req.Operation, req.EntityKey, req.File)
	}
	author := req.Author
	if author == "" {
		author = "orchard"
	}

	// Write blob, build tree, create commit, update ref — inline to avoid
	// the async job machinery since we need synchronous results.
	newBlobHash, err := store.Objects.WriteBlob(&object.Blob{Data: modified})
	if err != nil {
		return nil, fmt.Errorf("write blob: %w", err)
	}

	// Flatten the parent tree, replace the file entry, and rebuild.
	parentTreeHash := commit.TreeHash
	flatEntries := make(map[string]object.TreeEntry)
	if err := flattenTreeEntries(store.Objects, parentTreeHash, "", flatEntries); err != nil {
		return nil, fmt.Errorf("flatten tree: %w", err)
	}

	flatEntries[req.File] = object.TreeEntry{
		Name:     req.File,
		Mode:     object.TreeModeFile,
		BlobHash: newBlobHash,
	}

	newTreeHash, err := writeTreeFromFlat(store, flatEntries)
	if err != nil {
		return nil, fmt.Errorf("build tree: %w", err)
	}

	newCommit := &object.CommitObj{
		TreeHash:  newTreeHash,
		Parents:   []object.Hash{commitHash},
		Author:    author,
		Timestamp: time.Now().Unix(),
		Message:   message,
	}
	newCommitHash, err := store.Objects.WriteCommit(newCommit)
	if err != nil {
		return nil, fmt.Errorf("write commit: %w", err)
	}

	// Update the branch ref using CAS against the exact expected old hash
	// captured at admission.
	if err := store.Refs.Update(refName, &expectedOld, &newCommitHash); err != nil {
		var mismatch *gotstore.RefCASMismatchError
		if errors.As(err, &mismatch) {
			return nil, apperr.Newf(apperr.Conflict, err, "branch %q moved concurrently during entity edit", branch)
		}
		return nil, fmt.Errorf("update branch ref: %w", err)
	}

	// Extract the entity info from the modified file for the response.
	var resultEntity *EntityInfo
	if req.Operation != "delete" {
		newEl, err := entity.Extract(req.File, modified)
		if err == nil {
			for i := range newEl.Entities {
				e := &newEl.Entities[i]
				if e.IdentityKey() == req.EntityKey {
					info := entityToInfo(e)
					resultEntity = &info
					break
				}
			}
		}
	}

	return &EntityEditResult{
		CommitHash: string(newCommitHash),
		Branch:     branch,
		File:       req.File,
		EntityKey:  req.EntityKey,
		Operation:  req.Operation,
		Entity:     resultEntity,
	}, nil
}

// flattenTreeEntries recursively reads a tree and collects all file entries with full paths.
func flattenTreeEntries(store *object.Store, treeHash object.Hash, prefix string, out map[string]object.TreeEntry) error {
	tree, err := store.ReadTree(treeHash)
	if err != nil {
		return err
	}
	for _, entry := range tree.Entries {
		fullPath := entry.Name
		if prefix != "" {
			fullPath = prefix + "/" + entry.Name
		}
		if entry.IsDir {
			if err := flattenTreeEntries(store, entry.SubtreeHash, fullPath, out); err != nil {
				return err
			}
		} else {
			e := entry
			e.Name = fullPath
			out[fullPath] = e
		}
	}
	return nil
}

// writeTreeFromFlat takes a flat map of path->entry and builds a hierarchical tree.
func writeTreeFromFlat(store *gotstore.RepoStore, entries map[string]object.TreeEntry) (object.Hash, error) {
	type dirGroup struct {
		files   []object.TreeEntry
		subdirs map[string]map[string]object.TreeEntry
	}

	root := &dirGroup{subdirs: make(map[string]map[string]object.TreeEntry)}

	for path, entry := range entries {
		parts := strings.SplitN(path, "/", 2)
		if len(parts) == 1 {
			e := entry
			e.Name = parts[0]
			root.files = append(root.files, e)
		} else {
			topDir := parts[0]
			rest := parts[1]
			if root.subdirs[topDir] == nil {
				root.subdirs[topDir] = make(map[string]object.TreeEntry)
			}
			root.subdirs[topDir][rest] = entry
		}
	}

	var treeEntries []object.TreeEntry
	treeEntries = append(treeEntries, root.files...)

	for dirName, subEntries := range root.subdirs {
		subtreeHash, err := writeTreeFromFlat(store, subEntries)
		if err != nil {
			return "", err
		}
		treeEntries = append(treeEntries, object.TreeEntry{
			Name:        dirName,
			IsDir:       true,
			Mode:        object.TreeModeDir,
			SubtreeHash: subtreeHash,
		})
	}

	return store.Objects.WriteTree(&object.TreeObj{Entries: treeEntries})
}
