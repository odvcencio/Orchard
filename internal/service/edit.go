package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/apperr"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
)

type FileChange struct {
	Path    string `json:"path"`
	Content string `json:"content,omitempty"` // base64-encoded
	Action  string `json:"action"`            // "edit", "create", "delete"
}

type CreateCommitRequest struct {
	Branch     string                                                 `json:"branch"`
	Message    string                                                 `json:"message"`
	Author     string                                                 `json:"author"`
	Changes    []FileChange                                           `json:"changes"`
	ParentHash string                                                 `json:"parent_hash,omitempty"`
	OnSuccess  func(branch string, oldHash, newHash object.Hash)      `json:"-"`
}

type CommitResult struct {
	CommitHash   string `json:"commit_hash"`
	Branch       string `json:"branch"`
	FilesChanged int    `json:"files_changed"`
}

type CreateBranchRequest struct {
	Name       string                                `json:"name"`
	SourceRef  string                                `json:"source_ref"`
	BeforePush func(sourceHash object.Hash) error    `json:"-"`
}

type BranchResult struct {
	Name       string `json:"name"`
	CommitHash string `json:"commit_hash"`
}

// blobResult is used internally to pass blob write results from runCommitJob to buildTree.
type blobResult struct {
	path     string
	blobHash object.Hash
	action   string
	err      error
}

type EditService struct {
	jobStore *OpJobStore
}

func NewEditService(jobStore *OpJobStore) *EditService {
	return &EditService{jobStore: jobStore}
}

// CreateCommit queues an async commit job. Returns the job ID immediately.
func (s *EditService) CreateCommit(ctx context.Context, store *gotstore.RepoStore, req CreateCommitRequest, userID int64) (string, error) {
	if req.Branch == "" {
		return "", fmt.Errorf("branch is required")
	}
	if req.Message == "" {
		return "", fmt.Errorf("message is required")
	}
	if len(req.Changes) == 0 {
		return "", fmt.Errorf("at least one change is required")
	}
	if len(req.Changes) > 100 {
		return "", fmt.Errorf("max 100 files per commit")
	}
	for _, ch := range req.Changes {
		if ch.Path == "" {
			return "", fmt.Errorf("file path must not be empty")
		}
		cleaned := path.Clean(ch.Path)
		if strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "..") || strings.Contains(cleaned, "/../") {
			return "", apperr.Newf(apperr.BadRequest, nil, "invalid file path: %s", ch.Path)
		}
	}

	// Validate parent_hash CAS if provided
	if req.ParentHash != "" {
		currentHash, err := store.Refs.Get("heads/" + req.Branch)
		if err != nil {
			return "", fmt.Errorf("resolve branch %q: %w", req.Branch, err)
		}
		if string(currentHash) != req.ParentHash {
			return "", apperr.New(apperr.Conflict, "branch has diverged", nil)
		}
	}

	job, err := s.jobStore.Create(userID)
	if err != nil {
		return "", fmt.Errorf("create job: %w", err)
	}
	go s.runCommitJob(job.ID, store, req)
	return job.ID, nil
}

func (s *EditService) runCommitJob(jobID string, store *gotstore.RepoStore, req CreateCommitRequest) {
	defer func() {
		if r := recover(); r != nil {
			s.jobStore.SetFailed(jobID, fmt.Sprintf("internal panic: %v", r), "panic")
		}
	}()
	s.jobStore.SetRunning(jobID, "writing blobs")

	// Resolve current tree from branch head (if exists). Never ignore I/O or
	// object read errors so a transient fault cannot silently create a root
	// commit that wipes the repository tree.
	parentHash, refErr := store.Refs.Get("heads/" + req.Branch)
	if refErr != nil {
		if !errors.Is(refErr, os.ErrNotExist) && !strings.Contains(strings.ToLower(refErr.Error()), "no such file") {
			s.jobStore.SetFailed(jobID, fmt.Sprintf("read branch ref %q: %v", req.Branch, refErr), "ref_error")
			return
		}
		parentHash = ""
	}
	if req.ParentHash != "" && string(parentHash) != req.ParentHash {
		s.jobStore.SetFailed(jobID, "branch has diverged", "conflict")
		return
	}
	var parentTreeHash object.Hash
	if parentHash != "" {
		parentCommit, err := store.Objects.ReadCommit(parentHash)
		if err != nil {
			s.jobStore.SetFailed(jobID, fmt.Sprintf("read parent commit %s: %v", parentHash, err), "commit_error")
			return
		}
		parentTreeHash = parentCommit.TreeHash
	}

	// Fan-out: write blobs in parallel
	results := make([]blobResult, len(req.Changes))
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	var wg sync.WaitGroup

	for i, change := range req.Changes {
		wg.Add(1)
		go func(idx int, ch FileChange) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			res := blobResult{path: ch.Path, action: ch.Action}

			if ch.Action == "delete" {
				results[idx] = res
				return
			}

			// Check encoded size first to avoid large allocations.
			if len(ch.Content) > 14*1024*1024 { // ~10MB decoded
				res.err = fmt.Errorf("file %s exceeds 10MB limit", ch.Path)
				results[idx] = res
				return
			}
			data, err := base64.StdEncoding.DecodeString(ch.Content)
			if err != nil {
				res.err = fmt.Errorf("decode %s: %w", ch.Path, err)
				results[idx] = res
				return
			}

			if len(data) > 10*1024*1024 {
				res.err = fmt.Errorf("file %s exceeds 10MB limit", ch.Path)
				results[idx] = res
				return
			}

			hash, err := store.Objects.WriteBlob(&object.Blob{Data: data})
			if err != nil {
				res.err = fmt.Errorf("write blob %s: %w", ch.Path, err)
				results[idx] = res
				return
			}

			res.blobHash = hash
			results[idx] = res
		}(i, change)
	}
	wg.Wait()

	// Check for errors
	for _, res := range results {
		if res.err != nil {
			s.jobStore.SetFailed(jobID, res.err.Error(), "write_error")
			return
		}
	}

	s.jobStore.SetRunning(jobID, "building tree")

	// Build tree from parent tree + changes
	treeHash, err := s.buildTree(store, parentTreeHash, results)
	if err != nil {
		s.jobStore.SetFailed(jobID, fmt.Sprintf("build tree: %v", err), "tree_error")
		return
	}

	s.jobStore.SetRunning(jobID, "writing commit")

	// Create commit object
	commitObj := &object.CommitObj{
		TreeHash:  treeHash,
		Author:    req.Author,
		Timestamp: time.Now().Unix(),
		Message:   req.Message,
	}
	if parentHash != "" {
		commitObj.Parents = []object.Hash{parentHash}
	}

	commitHash, err := store.Objects.WriteCommit(commitObj)
	if err != nil {
		s.jobStore.SetFailed(jobID, fmt.Sprintf("write commit: %v", err), "commit_error")
		return
	}

	s.jobStore.SetRunning(jobID, "updating ref")

	// CAS ref update (expected-absent "" for brand new branch, expected parentHash otherwise).
	refName := "heads/" + req.Branch
	expectedOld := parentHash
	err = store.Refs.Update(refName, &expectedOld, &commitHash)
	if err != nil {
		s.jobStore.SetFailed(jobID, "branch has diverged", "conflict")
		return
	}
	if req.OnSuccess != nil {
		req.OnSuccess(req.Branch, parentHash, commitHash)
	}

	s.jobStore.SetCompleted(jobID, CommitResult{
		CommitHash:   string(commitHash),
		Branch:       req.Branch,
		FilesChanged: len(req.Changes),
	})
}

// buildTree constructs a new tree by applying file changes to the parent tree.
func (s *EditService) buildTree(store *gotstore.RepoStore, parentTreeHash object.Hash, changes []blobResult) (object.Hash, error) {
	// Load existing tree entries
	entries := make(map[string]object.TreeEntry)
	if parentTreeHash != "" {
		if err := s.flattenTree(store, parentTreeHash, "", entries); err != nil {
			return "", err
		}
	}

	// Apply changes
	for _, ch := range changes {
		switch ch.action {
		case "delete":
			delete(entries, ch.path)
		case "create", "edit":
			entries[ch.path] = object.TreeEntry{
				Name:     ch.path,
				Mode:     object.TreeModeFile,
				BlobHash: ch.blobHash,
			}
		}
	}

	// Rebuild hierarchical tree
	return s.writeTreeFromFlat(store, entries)
}

// flattenTree recursively reads a tree and flattens all file entries with full paths.
func (s *EditService) flattenTree(store *gotstore.RepoStore, treeHash object.Hash, prefix string, out map[string]object.TreeEntry) error {
	tree, err := store.Objects.ReadTree(treeHash)
	if err != nil {
		return err
	}
	for _, entry := range tree.Entries {
		fullPath := entry.Name
		if prefix != "" {
			fullPath = prefix + "/" + entry.Name
		}
		if entry.IsDir {
			if err := s.flattenTree(store, entry.SubtreeHash, fullPath, out); err != nil {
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

// writeTreeFromFlat takes a flat map of path→entry and builds a hierarchical tree.
func (s *EditService) writeTreeFromFlat(store *gotstore.RepoStore, entries map[string]object.TreeEntry) (object.Hash, error) {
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

	// Recursively write subtrees
	var treeEntries []object.TreeEntry
	treeEntries = append(treeEntries, root.files...)

	for dirName, subEntries := range root.subdirs {
		subtreeHash, err := s.writeTreeFromFlat(store, subEntries)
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

// CreateBranch queues an async branch creation job.
func (s *EditService) CreateBranch(ctx context.Context, store *gotstore.RepoStore, req CreateBranchRequest, userID int64) (string, error) {
	if req.Name == "" {
		return "", fmt.Errorf("branch name is required")
	}
	if req.SourceRef == "" {
		return "", fmt.Errorf("source_ref is required")
	}

	job, err := s.jobStore.Create(userID)
	if err != nil {
		return "", fmt.Errorf("create job: %w", err)
	}
	go s.runBranchJob(job.ID, store, req)
	return job.ID, nil
}

func (s *EditService) runBranchJob(jobID string, store *gotstore.RepoStore, req CreateBranchRequest) {
	defer func() {
		if r := recover(); r != nil {
			s.jobStore.SetFailed(jobID, fmt.Sprintf("internal panic: %v", r), "panic")
		}
	}()
	s.jobStore.SetRunning(jobID, "resolving source ref")

	sourceHash, err := store.Refs.Get("heads/" + req.SourceRef)
	if err != nil {
		s.jobStore.SetFailed(jobID, fmt.Sprintf("resolve ref %q: %v", req.SourceRef, err), "ref_not_found")
		return
	}

	if req.BeforePush != nil {
		if gateErr := req.BeforePush(sourceHash); gateErr != nil {
			s.jobStore.SetFailed(jobID, gateErr.Error(), "policy_blocked")
			return
		}
	}

	s.jobStore.SetRunning(jobID, "creating branch")

	var expectedAbsent object.Hash
	err = store.Refs.Update("heads/"+req.Name, &expectedAbsent, &sourceHash)
	if err != nil {
		var mismatch *gotstore.RefCASMismatchError
		if errors.As(err, &mismatch) {
			s.jobStore.SetFailed(jobID, fmt.Sprintf("branch %q already exists", req.Name), "conflict")
			return
		}
		s.jobStore.SetFailed(jobID, fmt.Sprintf("create branch: %v", err), "branch_error")
		return
	}

	s.jobStore.SetCompleted(jobID, BranchResult{
		Name:       req.Name,
		CommitHash: string(sourceHash),
	})
}
