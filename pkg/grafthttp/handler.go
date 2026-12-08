package grafthttp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
	"github.com/odvcencio/graft/pkg/object"
)

const (
	maxPushBodyBytes   int64 = 64 << 20
	maxPushObjectBytes int   = 16 << 20
	maxPushObjectCount int   = 50000
	maxRefUpdateBytes  int64 = 4 << 20
	maxBatchRequestB   int64 = 2 << 20
	defaultBatchMaxObj int   = 10000
	maxBatchMaxObj     int   = 50000

	graftProtocolHeader     = "Graft-Protocol"
	graftCapabilitiesHeader = "Graft-Capabilities"
	graftLimitsHeader       = "Graft-Limits"

	serverProtocolVersion = "1"
	serverCapabilities    = "pack,zstd,sideband,gtqv-sidecars"
)

// serverLimitsValue is the Graft-Limits header value advertised by this server.
var serverLimitsValue = fmt.Sprintf(
	"max_batch=%d,max_payload=%d,max_object=%d",
	maxBatchMaxObj, maxPushBodyBytes, maxPushObjectBytes,
)

// ObjectStore is the read/write interface for graft objects.
type ObjectStore interface {
	Has(hash object.Hash) bool
	Read(hash object.Hash) (object.ObjectType, []byte, error)
	Write(objType object.ObjectType, data []byte) (object.Hash, error)
	ReadCommit(hash object.Hash) (*object.CommitObj, error)
	ReadTree(hash object.Hash) (*object.TreeObj, error)
	ReadTag(hash object.Hash) (*object.TagObj, error)
	ReadEntityList(hash object.Hash) (*object.EntityListObj, error)
}

// RefCASMismatchError is returned by RefStore.Update when a compare-and-swap
// operation fails because the current value differs from the expected old value.
type RefCASMismatchError struct {
	Name     string
	Expected object.Hash
	Actual   object.Hash
}

func (e *RefCASMismatchError) Error() string {
	return fmt.Sprintf("stale ref %s (expected %s, got %s)", e.Name, e.Expected, e.Actual)
}

// RefStore is the read/write interface for graft refs.
// Update performs a compare-and-swap: if expectedOld is non-nil and the current
// value differs, it must return a *RefCASMismatchError.  Passing nil for newHash
// deletes the ref.
type RefStore interface {
	ListAll() (map[string]object.Hash, error)
	Get(name string) (object.Hash, error)
	Update(name string, expectedOld *object.Hash, newHash *object.Hash) error
}

// Store resolves a repository (by numeric ID) into its object and ref stores.
// The context may carry implementation-specific values (e.g. pre-opened stores
// attached by a middleware layer).
type Store interface {
	OpenStore(ctx context.Context, repoID int64) (ObjectStore, RefStore, error)
}

// RefUpdate describes a single ref name/value change that was applied.
type RefUpdate struct {
	Name string
	Old  object.Hash
	New  object.Hash
}

// Hooks carries optional callbacks for Orchard-specific behaviour.  All fields
// are optional; nil values are silently skipped.
type Hooks struct {
	// AuthorizeWithStatus is called before every request.  On success it must
	// return the numeric repository ID and a nil error.  On failure it returns
	// an HTTP status code and a non-nil error whose message is sent as the
	// response body. Write is true for pushes, ref updates, and sidecar uploads.
	AuthorizeWithStatus func(r *http.Request, write bool) (repoID int64, status int, err error)

	// ValidateRef is called before each ref update with the current and proposed
	// hash values.  A non-nil error aborts the entire update request with 409.
	ValidateRef func(ctx context.Context, repoID int64, name string, old, new object.Hash) error

	// OnRefsUpdated is called once after all ref updates have been applied,
	// with the full list of changes.  Errors are logged but do not affect the
	// HTTP response (updates are already committed).
	OnRefsUpdated func(ctx context.Context, repoID int64, updates []RefUpdate) error

	// OnObjectsPushed is called after all objects in a push have been written.
	// It can be used for entity extraction or other post-push indexing.
	// Errors are logged but do not affect the HTTP response.
	OnObjectsPushed func(ctx context.Context, repoID int64, hashes []object.Hash) error
}

// Handler implements the Graft HTTP protocol endpoints.
type Handler struct {
	store         Store
	hooks         Hooks
	refBatchLocks [64]sync.Mutex
}

// NewHandler constructs a Handler.  store must not be nil; hooks fields are all optional.
func NewHandler(store Store, hooks Hooks) *Handler {
	return &Handler{store: store, hooks: hooks}
}

// RegisterRoutes registers the Graft protocol routes on mux using the given
// URL prefix.  prefix should include a trailing slash, e.g. "/graft/".
// Routes are registered as:
//
//	GET  <prefix>{repoID}/refs
//	POST <prefix>{repoID}/objects/batch
//	GET  <prefix>{repoID}/objects/{hash}
//	POST <prefix>{repoID}/objects
//	POST <prefix>{repoID}/refs
//	GET  <prefix>{repoID}/sidecars
//	GET  <prefix>{repoID}/sidecars/{name}
//	PUT  <prefix>{repoID}/sidecars/{name}
func (h *Handler) RegisterRoutes(mux *http.ServeMux, prefix string) {
	mux.HandleFunc("GET "+prefix+"{repoID}/refs", h.handleListRefs)
	mux.HandleFunc("POST "+prefix+"{repoID}/objects/batch", h.handleBatchObjects)
	mux.HandleFunc("GET "+prefix+"{repoID}/objects/{hash}", h.handleGetObject)
	mux.HandleFunc("POST "+prefix+"{repoID}/objects", h.handlePushObjects)
	mux.HandleFunc("POST "+prefix+"{repoID}/refs", h.handleUpdateRefs)
	mux.HandleFunc("GET "+prefix+"{repoID}/sidecars", h.handleListSidecars)
	mux.HandleFunc("GET "+prefix+"{repoID}/sidecars/{name}", h.handleGetSidecar)
	mux.HandleFunc("PUT "+prefix+"{repoID}/sidecars/{name}", h.handlePutSidecar)
}

// openRepo resolves the repository ID from the request path and opens the stores.
func (h *Handler) openRepo(r *http.Request) (int64, ObjectStore, RefStore, error) {
	repoIDStr := r.PathValue("repoID")
	repoID, err := strconv.ParseInt(repoIDStr, 10, 64)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("invalid repository ID")
	}
	objs, refs, err := h.store.OpenStore(r.Context(), repoID)
	if err != nil {
		return 0, nil, nil, err
	}
	return repoID, objs, refs, nil
}

// authorizeRequest calls the Authorize hook.  Returns (repoID, true) on success
// or writes an error response and returns (0, false).
func (h *Handler) authorizeRequest(w http.ResponseWriter, r *http.Request, write bool) (int64, bool) {
	if h.hooks.AuthorizeWithStatus == nil {
		// No auth — open the store to get the repoID so callers can use it.
		repoIDStr := r.PathValue("repoID")
		repoID, err := strconv.ParseInt(repoIDStr, 10, 64)
		if err != nil {
			http.Error(w, "invalid repository ID", http.StatusBadRequest)
			return 0, false
		}
		return repoID, true
	}
	repoID, status, err := h.hooks.AuthorizeWithStatus(r, write)
	if err == nil {
		return repoID, true
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="graft"`)
	}
	http.Error(w, err.Error(), status)
	return 0, false
}

func (h *Handler) setProtocolHeaders(w http.ResponseWriter) {
	w.Header().Set(graftProtocolHeader, serverProtocolVersion)
	w.Header().Set(graftCapabilitiesHeader, serverCapabilities)
	w.Header().Set(graftLimitsHeader, serverLimitsValue)
}

// GET /{repoID}/refs — list all refs
func (h *Handler) handleListRefs(w http.ResponseWriter, r *http.Request) {
	_, ok := h.authorizeRequest(w, r, false)
	if !ok {
		return
	}
	h.setProtocolHeaders(w)

	_, _, refs, err := h.openRepo(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	allRefs, err := refs.ListAll()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	limitStr := r.URL.Query().Get("limit")
	cursor := r.URL.Query().Get("cursor")

	// If no pagination params, return legacy flat format.
	if limitStr == "" && cursor == "" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(allRefs)
		return
	}

	// Parse limit (default 1000).
	limit := 1000
	if limitStr != "" {
		if n, err := strconv.Atoi(limitStr); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 10000 {
		limit = 10000
	}

	// Sort ref names for deterministic pagination.
	names := make([]string, 0, len(allRefs))
	for name := range allRefs {
		names = append(names, name)
	}
	sort.Strings(names)

	// Find cursor position.
	startIdx := 0
	if cursor != "" {
		for i, name := range names {
			if name > cursor {
				startIdx = i
				break
			}
			if i == len(names)-1 {
				startIdx = len(names)
			}
		}
	}

	// Build page.
	pageRefs := make(map[string]object.Hash)
	endIdx := startIdx + limit
	if endIdx > len(names) {
		endIdx = len(names)
	}
	for _, name := range names[startIdx:endIdx] {
		pageRefs[name] = allRefs[name]
	}

	resp := map[string]any{"refs": pageRefs}
	if endIdx < len(names) {
		resp["cursor"] = names[endIdx-1]
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// GET /{repoID}/objects/{hash} — fetch a single object
func (h *Handler) handleGetObject(w http.ResponseWriter, r *http.Request) {
	_, ok := h.authorizeRequest(w, r, false)
	if !ok {
		return
	}
	h.setProtocolHeaders(w)

	_, objs, _, err := h.openRepo(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	hash := object.Hash(r.PathValue("hash"))
	if !objs.Has(hash) {
		writeJSONError(w, "object_not_found", "object not found", string(hash), http.StatusNotFound)
		return
	}
	objType, data, err := objs.Read(hash)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Object-Type", string(objType))
	w.Write(data)
}

// POST /{repoID}/objects/batch — fetch missing object graph in one round-trip
func (h *Handler) handleBatchObjects(w http.ResponseWriter, r *http.Request) {
	_, ok := h.authorizeRequest(w, r, false)
	if !ok {
		return
	}
	h.setProtocolHeaders(w)

	_, objs, _, err := h.openRepo(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	var req struct {
		Wants      []string `json:"wants"`
		Haves      []string `json:"haves"`
		MaxObjects int      `json:"max_objects"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBatchRequestB)).Decode(&req); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if len(req.Wants) == 0 {
		writeJSONError(w, "invalid_request", "at least one want hash is required", "", http.StatusBadRequest)
		return
	}

	maxObjects := req.MaxObjects
	if maxObjects <= 0 {
		maxObjects = defaultBatchMaxObj
	}
	if maxObjects > maxBatchMaxObj {
		maxObjects = maxBatchMaxObj
	}

	haveSet := make(map[object.Hash]bool, len(req.Haves))
	for _, have := range req.Haves {
		have = strings.TrimSpace(have)
		if have == "" {
			continue
		}
		haveSet[object.Hash(have)] = true
	}

	seen := make(map[object.Hash]bool)
	missing := make([]object.Hash, 0, maxObjects)
	truncated := false
	for _, want := range req.Wants {
		want = strings.TrimSpace(want)
		if want == "" {
			continue
		}
		root := object.Hash(want)
		if !objs.Has(root) {
			continue
		}
		walked, err := WalkObjects(objs, root, func(hh object.Hash) bool {
			return haveSet[hh] || seen[hh]
		})
		if err != nil {
			http.Error(w, fmt.Sprintf("walk objects for %s: %v", root, err), http.StatusBadRequest)
			return
		}
		for _, hh := range walked {
			if seen[hh] {
				continue
			}
			seen[hh] = true
			missing = append(missing, hh)
			if len(missing) >= maxObjects {
				truncated = true
				break
			}
		}
		if truncated {
			break
		}
	}

	// Check if client accepts pack transport.
	acceptPack := strings.Contains(r.Header.Get("Accept"), "application/x-graft-pack")

	if acceptPack {
		var packBuf bytes.Buffer
		pw, err := object.NewPackWriter(&packBuf, uint32(len(missing)))
		if err != nil {
			http.Error(w, fmt.Sprintf("create pack writer: %v", err), http.StatusInternalServerError)
			return
		}

		var entityEntries []object.PackEntityTrailerEntry
		for _, hh := range missing {
			objType, data, err := objs.Read(hh)
			if err != nil {
				http.Error(w, fmt.Sprintf("read object %s: %v", hh, err), http.StatusInternalServerError)
				return
			}
			packType := objectTypeToPackType(objType)
			if objType == object.TypeEntity || objType == object.TypeEntityList {
				entityEntries = append(entityEntries, object.PackEntityTrailerEntry{
					ObjectHash: hh,
					StableID:   "type:" + string(objType),
				})
			}
			if err := pw.WriteEntry(packType, data); err != nil {
				http.Error(w, fmt.Sprintf("write pack entry: %v", err), http.StatusInternalServerError)
				return
			}
		}

		if len(entityEntries) > 0 {
			if _, err := pw.FinishWithEntityTrailer(entityEntries); err != nil {
				http.Error(w, fmt.Sprintf("finish pack: %v", err), http.StatusInternalServerError)
				return
			}
		} else {
			if _, err := pw.Finish(); err != nil {
				http.Error(w, fmt.Sprintf("finish pack: %v", err), http.StatusInternalServerError)
				return
			}
		}

		packData := packBuf.Bytes()

		if strings.Contains(r.Header.Get("Accept-Encoding"), "zstd") {
			enc, err := zstd.NewWriter(nil)
			if err != nil {
				http.Error(w, "zstd init: "+err.Error(), http.StatusInternalServerError)
				return
			}
			packData = enc.EncodeAll(packData, nil)
			enc.Close()
			w.Header().Set("Content-Encoding", "zstd")
		}

		if truncated {
			w.Header().Set("X-Truncated", "true")
		}
		w.Header().Set("Content-Type", "application/x-graft-pack")
		w.Write(packData)
		return
	}

	// JSON response path.
	type batchObject struct {
		Hash string `json:"hash"`
		Type string `json:"type"`
		Data []byte `json:"data"`
	}
	out := make([]batchObject, 0, len(missing))
	for _, hh := range missing {
		objType, data, err := objs.Read(hh)
		if err != nil {
			http.Error(w, fmt.Sprintf("read object %s: %v", hh, err), http.StatusInternalServerError)
			return
		}
		out = append(out, batchObject{
			Hash: string(hh),
			Type: string(objType),
			Data: data,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"objects":   out,
		"truncated": truncated,
	})
}

// POST /{repoID}/objects — push objects (NDJSON or pack)
func (h *Handler) handlePushObjects(w http.ResponseWriter, r *http.Request) {
	repoID, ok := h.authorizeRequest(w, r, true)
	if !ok {
		return
	}
	h.setProtocolHeaders(w)

	_, objs, _, err := h.openRepo(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	type pushedObject struct {
		Hash string `json:"hash,omitempty"`
		Type string `json:"type"`
		Data []byte `json:"data"`
	}
	type decodedPushObject struct {
		objType object.ObjectType
		data    []byte
		hash    object.Hash
	}

	var decoded []decodedPushObject
	known := make(map[object.Hash]object.ObjectType)
	contentType := r.Header.Get("Content-Type")

	if strings.HasPrefix(contentType, "application/x-graft-pack") {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPushBodyBytes))
		if err != nil {
			http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
			return
		}

		if strings.Contains(r.Header.Get("Content-Encoding"), "zstd") {
			const maxPackInflatedBytes = maxPushBodyBytes * 2
			dec, err := zstd.NewReader(nil,
				zstd.WithDecoderMaxMemory(uint64(maxPackInflatedBytes)),
				zstd.WithDecoderMaxWindow(32<<20),
			)
			if err != nil {
				http.Error(w, "zstd init: "+err.Error(), http.StatusInternalServerError)
				return
			}
			body, err = dec.DecodeAll(body, nil)
			dec.Close()
			if err != nil {
				http.Error(w, "decompress: "+err.Error(), http.StatusBadRequest)
				return
			}
			if int64(len(body)) > maxPackInflatedBytes {
				writeJSONError(w, "payload_too_large", "decompressed pack exceeds limit", "", http.StatusRequestEntityTooLarge)
				return
			}
		}

		// Pre-check pack entry count from header before ReadPack allocates/inflates.
		if len(body) >= 12 && string(body[:4]) == "PACK" {
			numObjs := binary.BigEndian.Uint32(body[8:12])
			if int(numObjs) > maxPushObjectCount {
				writeJSONError(w, "payload_too_large", "too many objects in push", "", http.StatusRequestEntityTooLarge)
				return
			}
		}

		pf, err := object.ReadPack(body)
		if err != nil {
			http.Error(w, "read pack: "+err.Error(), http.StatusBadRequest)
			return
		}
		resolved, err := object.ResolvePackEntries(pf.Entries)
		if err != nil {
			http.Error(w, "resolve pack: "+err.Error(), http.StatusBadRequest)
			return
		}

		typeOverrides := map[object.Hash]object.ObjectType{}
		if pf.EntityTrailer != nil {
			for _, entry := range pf.EntityTrailer.Entries {
				if len(entry.StableID) > 5 && entry.StableID[:5] == "type:" {
					typeOverrides[entry.ObjectHash] = object.ObjectType(entry.StableID[5:])
				}
			}
		}

		if len(resolved) > maxPushObjectCount {
			writeJSONError(w, "payload_too_large", "too many objects in push", "", http.StatusRequestEntityTooLarge)
			return
		}

		decoded = make([]decodedPushObject, 0, len(resolved))
		for _, entry := range resolved {
			objType := packTypeToObjectType(entry.Type)
			hash := object.HashObject(objType, entry.Data)
			// Graft encodes entity and entity-list objects as pack blobs and keys
			// trailer overrides by the entity/entitylist-typed SHA-256 hash.
			matchedOverride := false
			if entry.Type == object.PackBlob && len(typeOverrides) > 0 {
				for _, candidate := range []object.ObjectType{object.TypeEntity, object.TypeEntityList} {
					candidateHash := object.HashObject(candidate, entry.Data)
					if override, ok := typeOverrides[candidateHash]; ok && override == candidate {
						objType = candidate
						hash = candidateHash
						matchedOverride = true
						break
					}
				}
			}
			if !matchedOverride {
				if override, ok := typeOverrides[hash]; ok {
					objType = override
					hash = object.HashObject(objType, entry.Data)
				}
			}
			if len(entry.Data) > maxPushObjectBytes {
				http.Error(w, fmt.Sprintf("object exceeds %d-byte limit", maxPushObjectBytes), http.StatusRequestEntityTooLarge)
				return
			}
			decoded = append(decoded, decodedPushObject{objType: objType, data: entry.Data, hash: hash})
			known[hash] = objType
		}
	} else {
		// NDJSON path.
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPushBodyBytes))
		decoded = make([]decodedPushObject, 0, 128)
		for {
			var obj pushedObject
			if err := dec.Decode(&obj); err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				http.Error(w, fmt.Sprintf("decode object %d: %v", len(decoded), err), http.StatusBadRequest)
				return
			}
			if len(decoded) >= maxPushObjectCount {
				writeJSONError(w, "payload_too_large", "too many objects in push", "", http.StatusRequestEntityTooLarge)
				return
			}
			objType, err := parsePushedObjectType(obj.Type)
			if err != nil {
				http.Error(w, fmt.Sprintf("object %d: %v", len(decoded), err), http.StatusBadRequest)
				return
			}
			if len(obj.Data) > maxPushObjectBytes {
				http.Error(w, fmt.Sprintf("object %d exceeds %d-byte limit", len(decoded), maxPushObjectBytes), http.StatusRequestEntityTooLarge)
				return
			}
			hash := object.HashObject(objType, obj.Data)
			if provided := strings.TrimSpace(obj.Hash); provided != "" {
				if object.Hash(provided) != hash {
					writeJSONError(w, "hash_mismatch", "object hash mismatch", fmt.Sprintf("computed %s, got %s", hash, provided), http.StatusBadRequest)
					return
				}
			}
			decoded = append(decoded, decodedPushObject{
				objType: objType,
				data:    obj.Data,
				hash:    hash,
			})
			known[hash] = objType
		}
	}

	for i, obj := range decoded {
		if err := validatePushedObject(obj.objType, obj.data, known, objs, false); err != nil {
			http.Error(w, fmt.Sprintf("object %d validation failed: %v", i, err), http.StatusBadRequest)
			return
		}
	}
	for i, obj := range decoded {
		if _, err := objs.Write(obj.objType, obj.data); err != nil {
			http.Error(w, fmt.Sprintf("write object %d: %v", i, err), http.StatusInternalServerError)
			return
		}
	}

	if h.hooks.OnObjectsPushed != nil && len(decoded) > 0 {
		hashes := make([]object.Hash, len(decoded))
		for i, obj := range decoded {
			hashes[i] = obj.hash
		}
		// Best-effort; errors do not abort the response.
		_ = h.hooks.OnObjectsPushed(r.Context(), repoID, hashes)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]int{"received": len(decoded)})
}

// POST /{repoID}/refs — update refs
func (h *Handler) handleUpdateRefs(w http.ResponseWriter, r *http.Request) {
	repoID, ok := h.authorizeRequest(w, r, true)
	if !ok {
		return
	}
	h.setProtocolHeaders(w)

	_, objs, refsStore, err := h.openRepo(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	updates, err := parseRefUpdates(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Precompute and validate all new target hashes before applying any ref updates.
	validatedTargets := make(map[object.Hash]struct{}, len(updates))
	refTargets := make(map[string]object.Hash, len(updates))
	for _, u := range updates {
		if u.New == nil || *u.New == "" {
			continue
		}
		target := object.Hash(*u.New)
		objType, _, err := objs.Read(target)
		if err != nil {
			http.Error(w, fmt.Sprintf("set ref %s: target object missing: %v", u.Name, err), http.StatusBadRequest)
			return
		}
		// Tags refs may point to tag objects; resolve through to the commit.
		resolvedTarget := target
		if objType == object.TypeTag {
			// Walk through nested tags to find the commit.
			for objType == object.TypeTag {
				tagObj, readErr := objs.ReadTag(resolvedTarget)
				if readErr != nil {
					http.Error(w, fmt.Sprintf("set ref %s: cannot read tag object: %v", u.Name, readErr), http.StatusBadRequest)
					return
				}
				resolvedTarget = tagObj.TargetHash
				objType, _, readErr = objs.Read(resolvedTarget)
				if readErr != nil {
					http.Error(w, fmt.Sprintf("set ref %s: tag target missing: %v", u.Name, readErr), http.StatusBadRequest)
					return
				}
			}
		}
		if objType != object.TypeCommit {
			http.Error(w, fmt.Sprintf("set ref %s: target must be commit or tag, got %s", u.Name, objType), http.StatusBadRequest)
			return
		}
		if _, done := validatedTargets[resolvedTarget]; !done {
			if err := validateCommitClosure(objs, resolvedTarget); err != nil {
				http.Error(w, fmt.Sprintf("set ref %s: commit graph incomplete: %v", u.Name, err), http.StatusBadRequest)
				return
			}
			validatedTargets[resolvedTarget] = struct{}{}
		}
		refTargets[u.Name] = target
	}

	// Serialize multi-ref updates per repository so concurrent batches cannot
	// interleave and leave partially-applied ref states.
	batchLock := &h.refBatchLocks[uint64(repoID)%uint64(len(h.refBatchLocks))]
	batchLock.Lock()
	batchUnlocked := false
	unlockBatch := func() {
		if !batchUnlocked {
			batchUnlocked = true
			batchLock.Unlock()
		}
	}
	defer unlockBatch()

	// Pre-flight validation across every update in the batch before mutating any
	// ref so policy or stale-CAS errors never leave earlier refs partially applied.
	type preparedUpdate struct {
		item        refUpdateItem
		currentHash object.Hash
		newHash     object.Hash
	}
	prepared := make([]preparedUpdate, 0, len(updates))
	for _, u := range updates {
		currentHash, err := refsStore.Get(u.Name)
		if err != nil {
			if !isMissingRefErr(err) {
				http.Error(w, fmt.Sprintf("read ref %s: %v", u.Name, err), http.StatusInternalServerError)
				return
			}
			currentHash = ""
		}
		if u.Old != nil && currentHash != object.Hash(*u.Old) {
			writeJSONError(w, "ref_conflict", "stale old hash", fmt.Sprintf("expected %s, got %s", *u.Old, currentHash), http.StatusConflict)
			return
		}
		newHash := object.Hash("")
		if u.New != nil && *u.New != "" {
			newHash = refTargets[u.Name]
		}
		if h.hooks.ValidateRef != nil {
			if err := h.hooks.ValidateRef(r.Context(), repoID, u.Name, currentHash, newHash); err != nil {
				http.Error(w, fmt.Sprintf("set ref %s: %v", u.Name, err), http.StatusConflict)
				return
			}
		}
		prepared = append(prepared, preparedUpdate{
			item:        u,
			currentHash: currentHash,
			newHash:     newHash,
		})
	}

	applied := make(map[string]string, len(prepared))
	var appliedUpdates []RefUpdate
	rollbackApplied := func() {
		for i := len(appliedUpdates) - 1; i >= 0; i-- {
			prev := appliedUpdates[i]
			expected := prev.New
			var rbErr error
			if prev.Old == "" {
				rbErr = refsStore.Update(prev.Name, &expected, nil)
			} else {
				restore := prev.Old
				rbErr = refsStore.Update(prev.Name, &expected, &restore)
			}
			if rbErr != nil {
				slog.Error("grafthttp: ref batch rollback failed", "repo_id", repoID, "ref", prev.Name, "error", rbErr)
			}
		}
	}
	for _, pu := range prepared {
		u := pu.item
		var expectedOld *object.Hash
		if u.Old != nil {
			oldHash := object.Hash(*u.Old)
			expectedOld = &oldHash
		}
		if u.New == nil || *u.New == "" {
			if err := refsStore.Update(u.Name, expectedOld, nil); err != nil {
				rollbackApplied()
				var mismatch *RefCASMismatchError
				if errors.As(err, &mismatch) {
					expected := ""
					if u.Old != nil {
						expected = *u.Old
					}
					writeJSONError(w, "ref_conflict", "stale old hash", fmt.Sprintf("expected %s, got %s", expected, mismatch.Actual), http.StatusConflict)
					return
				}
				http.Error(w, fmt.Sprintf("delete ref %s: %v", u.Name, err), http.StatusInternalServerError)
				return
			}
			applied[u.Name] = ""
			appliedUpdates = append(appliedUpdates, RefUpdate{Name: u.Name, Old: pu.currentHash, New: ""})
			continue
		}
		target := pu.newHash
		if err := refsStore.Update(u.Name, expectedOld, &target); err != nil {
			rollbackApplied()
			var mismatch *RefCASMismatchError
			if errors.As(err, &mismatch) {
				expected := ""
				if u.Old != nil {
					expected = *u.Old
				}
				writeJSONError(w, "ref_conflict", "stale old hash", fmt.Sprintf("expected %s, got %s", expected, mismatch.Actual), http.StatusConflict)
				return
			}
			http.Error(w, fmt.Sprintf("set ref %s: %v", u.Name, err), http.StatusInternalServerError)
			return
		}
		applied[u.Name] = string(target)
		appliedUpdates = append(appliedUpdates, RefUpdate{Name: u.Name, Old: pu.currentHash, New: target})
	}

	// Release the repository batch lock before dispatching post-commit hooks so
	// webhooks/indexing never stall unrelated ref writes.
	unlockBatch()

	if h.hooks.OnRefsUpdated != nil && len(appliedUpdates) > 0 && !isDeferPostRefUpdate(r.Context()) {
		// Best-effort; errors do not abort the response.
		_ = h.hooks.OnRefsUpdated(r.Context(), repoID, appliedUpdates)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": "ok", "updated": applied})
}

type deferPostRefUpdateKey struct{}

// WithDeferPostRefUpdate returns a context instructing grafthttp's ref batch
// handler to skip invoking OnRefsUpdated so an outer multi-ref coordinator
// (such as mixed commit+coord batches) can fire hooks only after full commit.
func WithDeferPostRefUpdate(ctx context.Context) context.Context {
	return context.WithValue(ctx, deferPostRefUpdateKey{}, true)
}

func isDeferPostRefUpdate(ctx context.Context) bool {
	v, _ := ctx.Value(deferPostRefUpdateKey{}).(bool)
	return v
}

// writeJSONError writes a structured JSON error response.
func writeJSONError(w http.ResponseWriter, code, message, detail string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	resp := map[string]string{"error": message, "code": code}
	if detail != "" {
		resp["detail"] = detail
	}
	json.NewEncoder(w).Encode(resp)
}

// refUpdateItem is the internal parsed form of a single ref update request.
type refUpdateItem struct {
	Name string
	Old  *string
	New  *string
}

func parseRefUpdates(w http.ResponseWriter, r *http.Request) ([]refUpdateItem, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRefUpdateBytes))
	if err != nil {
		return nil, fmt.Errorf("invalid JSON")
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("invalid JSON")
	}
	_, hasStructuredUpdates := raw["updates"]

	if hasStructuredUpdates {
		var req struct {
			Updates []struct {
				Name string  `json:"name"`
				Old  *string `json:"old,omitempty"`
				New  *string `json:"new"`
			} `json:"updates"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, fmt.Errorf("invalid JSON")
		}
		if len(req.Updates) == 0 {
			return nil, fmt.Errorf("at least one ref update is required")
		}
		out := make([]refUpdateItem, 0, len(req.Updates))
		seen := make(map[string]struct{}, len(req.Updates))
		for _, u := range req.Updates {
			name := strings.TrimSpace(u.Name)
			if name == "" {
				return nil, fmt.Errorf("ref update name is required")
			}
			if u.New == nil {
				return nil, fmt.Errorf("ref %s: new hash must be provided", name)
			}
			if _, exists := seen[name]; exists {
				return nil, fmt.Errorf("duplicate ref update for %s", name)
			}
			seen[name] = struct{}{}
			newHash := strings.TrimSpace(*u.New)
			var oldHash *string
			if u.Old != nil {
				v := strings.TrimSpace(*u.Old)
				oldHash = &v
			}
			out = append(out, refUpdateItem{
				Name: name,
				Old:  oldHash,
				New:  &newHash,
			})
		}
		return out, nil
	}

	var legacy map[string]string
	if err := json.Unmarshal(body, &legacy); err != nil {
		return nil, fmt.Errorf("invalid JSON")
	}
	if len(legacy) == 0 {
		return nil, fmt.Errorf("at least one ref update is required")
	}
	out := make([]refUpdateItem, 0, len(legacy))
	for name, hash := range legacy {
		n := strings.TrimSpace(name)
		if n == "" {
			return nil, fmt.Errorf("ref update name is required")
		}
		hh := strings.TrimSpace(hash)
		out = append(out, refUpdateItem{Name: n, New: &hh})
	}
	return out, nil
}

func objectTypeToPackType(t object.ObjectType) object.PackObjectType {
	switch t {
	case object.TypeCommit:
		return object.PackCommit
	case object.TypeTree:
		return object.PackTree
	case object.TypeBlob, object.TypeEntity, object.TypeEntityList:
		return object.PackBlob
	case object.TypeTag:
		return object.PackTag
	default:
		return object.PackBlob
	}
}

func packTypeToObjectType(t object.PackObjectType) object.ObjectType {
	switch t {
	case object.PackCommit:
		return object.TypeCommit
	case object.PackTree:
		return object.TypeTree
	case object.PackBlob:
		return object.TypeBlob
	case object.PackTag:
		return object.TypeTag
	default:
		return object.TypeBlob
	}
}

func parsePushedObjectType(raw string) (object.ObjectType, error) {
	switch object.ObjectType(strings.TrimSpace(raw)) {
	case object.TypeBlob, object.TypeTag, object.TypeTree, object.TypeCommit, object.TypeEntity, object.TypeEntityList:
		return object.ObjectType(strings.TrimSpace(raw)), nil
	default:
		return "", fmt.Errorf("unsupported object type %q", raw)
	}
}

func isMissingRefErr(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "not exist") || strings.Contains(s, "no such file")
}

func resolveObjectType(hash object.Hash, known map[object.Hash]object.ObjectType, store ObjectStore) (object.ObjectType, bool) {
	if t, ok := known[hash]; ok {
		return t, true
	}
	if !store.Has(hash) {
		return "", false
	}
	t, _, err := store.Read(hash)
	if err != nil {
		return "", false
	}
	return t, true
}

func validatePushedObject(
	objType object.ObjectType,
	data []byte,
	known map[object.Hash]object.ObjectType,
	store ObjectStore,
	requireReachableRefs bool,
) error {
	requireRef := func(hash object.Hash, expected ...object.ObjectType) error {
		if hash == "" {
			return fmt.Errorf("empty reference hash")
		}
		gotType, ok := resolveObjectType(hash, known, store)
		if !ok {
			if !requireReachableRefs {
				return nil
			}
			return fmt.Errorf("missing referenced object %s", hash)
		}
		if len(expected) == 0 {
			return nil
		}
		for _, t := range expected {
			if gotType == t {
				return nil
			}
		}
		return fmt.Errorf("referenced object %s has type %s", hash, gotType)
	}

	switch objType {
	case object.TypeBlob:
		_, err := object.UnmarshalBlob(data)
		return err
	case object.TypeTag:
		tag, err := object.UnmarshalTag(data)
		if err != nil {
			return err
		}
		if err := requireRef(tag.TargetHash, object.TypeCommit, object.TypeTree, object.TypeBlob, object.TypeTag); err != nil {
			return fmt.Errorf("tag target: %w", err)
		}
		return nil
	case object.TypeEntity:
		_, err := object.UnmarshalEntity(data)
		return err
	case object.TypeEntityList:
		el, err := object.UnmarshalEntityList(data)
		if err != nil {
			return err
		}
		for _, ref := range el.EntityRefs {
			if err := requireRef(ref, object.TypeEntity); err != nil {
				return err
			}
		}
		return nil
	case object.TypeTree:
		tree, err := object.UnmarshalTree(data)
		if err != nil {
			return err
		}
		for _, e := range tree.Entries {
			if strings.TrimSpace(e.Name) == "" {
				return fmt.Errorf("tree entry has empty name")
			}
			if strings.Contains(e.Name, "/") {
				return fmt.Errorf("tree entry %q contains path separator", e.Name)
			}
			if e.IsDir {
				if err := requireRef(e.SubtreeHash, object.TypeTree); err != nil {
					return fmt.Errorf("tree entry %q subtree: %w", e.Name, err)
				}
			} else {
				if err := requireRef(e.BlobHash, object.TypeBlob); err != nil {
					return fmt.Errorf("tree entry %q blob: %w", e.Name, err)
				}
				if e.EntityListHash != "" {
					if err := requireRef(e.EntityListHash, object.TypeEntityList); err != nil {
						return fmt.Errorf("tree entry %q entity list: %w", e.Name, err)
					}
				}
			}
		}
		return nil
	case object.TypeCommit:
		commit, err := object.UnmarshalCommit(data)
		if err != nil {
			return err
		}
		if err := requireRef(commit.TreeHash, object.TypeTree); err != nil {
			return fmt.Errorf("commit tree: %w", err)
		}
		for _, p := range commit.Parents {
			if err := requireRef(p, object.TypeCommit); err != nil {
				return fmt.Errorf("commit parent: %w", err)
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported object type %q", objType)
	}
}

func validateCommitClosure(store ObjectStore, root object.Hash) error {
	seenCommits := make(map[object.Hash]struct{})
	seenTrees := make(map[object.Hash]struct{})
	seenEntityLists := make(map[object.Hash]struct{})
	verifiedTypes := make(map[object.Hash]object.ObjectType)

	checkTypedObject := func(h object.Hash, want object.ObjectType) error {
		if got, ok := verifiedTypes[h]; ok {
			if got != want {
				return fmt.Errorf("object %s has type %s, expected %s", h, got, want)
			}
			return nil
		}
		got, _, err := store.Read(h)
		if err != nil {
			return fmt.Errorf("missing %s %s: %w", want, h, err)
		}
		verifiedTypes[h] = got
		if got != want {
			return fmt.Errorf("object %s has type %s, expected %s", h, got, want)
		}
		return nil
	}

	validateEntityList := func(listHash object.Hash) error {
		if listHash == "" {
			return nil
		}
		if _, ok := seenEntityLists[listHash]; ok {
			return nil
		}
		seenEntityLists[listHash] = struct{}{}
		objType, data, err := store.Read(listHash)
		if err != nil {
			return fmt.Errorf("missing entity list %s: %w", listHash, err)
		}
		if objType != object.TypeEntityList {
			return fmt.Errorf("expected entitylist %s, got %s", listHash, objType)
		}
		el, err := object.UnmarshalEntityList(data)
		if err != nil {
			return fmt.Errorf("unmarshal entity list %s: %w", listHash, err)
		}
		for _, ref := range el.EntityRefs {
			if ref == "" {
				return fmt.Errorf("entity list %s contains empty entity ref", listHash)
			}
			if err := checkTypedObject(ref, object.TypeEntity); err != nil {
				return fmt.Errorf("entity list %s: %w", listHash, err)
			}
		}
		return nil
	}

	var walkTree func(hash object.Hash) error
	walkTree = func(hash object.Hash) error {
		if hash == "" {
			return fmt.Errorf("empty tree hash")
		}
		if _, ok := seenTrees[hash]; ok {
			return nil
		}
		seenTrees[hash] = struct{}{}

		objType, data, err := store.Read(hash)
		if err != nil {
			return err
		}
		if objType != object.TypeTree {
			return fmt.Errorf("expected tree %s, got %s", hash, objType)
		}
		tree, err := object.UnmarshalTree(data)
		if err != nil {
			return err
		}
		for _, e := range tree.Entries {
			if e.IsDir {
				if err := walkTree(e.SubtreeHash); err != nil {
					return err
				}
				continue
			}
			if e.BlobHash == "" {
				return fmt.Errorf("tree entry %q missing blob hash", e.Name)
			}
			if err := checkTypedObject(e.BlobHash, object.TypeBlob); err != nil {
				return fmt.Errorf("tree entry %q: %w", e.Name, err)
			}
			if e.EntityListHash != "" {
				if err := validateEntityList(e.EntityListHash); err != nil {
					return fmt.Errorf("tree entry %q: %w", e.Name, err)
				}
			}
		}
		return nil
	}

	var walkCommit func(hash object.Hash) error
	walkCommit = func(hash object.Hash) error {
		if hash == "" {
			return fmt.Errorf("empty commit hash")
		}
		if _, ok := seenCommits[hash]; ok {
			return nil
		}
		seenCommits[hash] = struct{}{}

		objType, data, err := store.Read(hash)
		if err != nil {
			return err
		}
		if objType != object.TypeCommit {
			return fmt.Errorf("expected commit %s, got %s", hash, objType)
		}
		commit, err := object.UnmarshalCommit(data)
		if err != nil {
			return err
		}
		if err := walkTree(commit.TreeHash); err != nil {
			return err
		}
		for _, parent := range commit.Parents {
			if err := walkCommit(parent); err != nil {
				return err
			}
		}
		return nil
	}

	return walkCommit(root)
}

// WalkObjects walks the object graph from root, calling has for each candidate.
// Objects for which has returns true (or that have already been visited) are
// skipped.  The returned slice contains all reachable objects not skipped by has.
func WalkObjects(store ObjectStore, root object.Hash, has func(object.Hash) bool) ([]object.Hash, error) {
	var missing []object.Hash
	seen := make(map[object.Hash]bool)

	var walk func(h object.Hash) error
	walk = func(h object.Hash) error {
		if seen[h] || has(h) {
			return nil
		}
		seen[h] = true

		objType, _, err := store.Read(h)
		if err != nil {
			return err
		}
		missing = append(missing, h)

		switch objType {
		case object.TypeCommit:
			commit, err := store.ReadCommit(h)
			if err != nil {
				return err
			}
			if err := walk(commit.TreeHash); err != nil {
				return err
			}
			for _, p := range commit.Parents {
				if err := walk(p); err != nil {
					return err
				}
			}
		case object.TypeTag:
			tag, err := store.ReadTag(h)
			if err != nil {
				return err
			}
			if err := walk(tag.TargetHash); err != nil {
				return err
			}
		case object.TypeTree:
			tree, err := store.ReadTree(h)
			if err != nil {
				return err
			}
			for _, e := range tree.Entries {
				if e.IsDir {
					if err := walk(e.SubtreeHash); err != nil {
						return err
					}
				} else {
					if err := walk(e.BlobHash); err != nil {
						return err
					}
					if e.EntityListHash != "" {
						if err := walk(e.EntityListHash); err != nil {
							return err
						}
					}
				}
			}
		case object.TypeEntityList:
			el, err := store.ReadEntityList(h)
			if err != nil {
				return err
			}
			for _, ref := range el.EntityRefs {
				if err := walk(ref); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if err := walk(root); err != nil {
		return nil, err
	}
	return missing, nil
}
