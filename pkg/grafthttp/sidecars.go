package grafthttp

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSidecarUploadBytes = 64 << 20

// ErrInvalidSidecar indicates that a supplied name or payload is invalid.
var ErrInvalidSidecar = errors.New("invalid GTQV sidecar")

// SidecarInfo describes a GTQV sidecar in a repository's pack directory.
type SidecarInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// SidecarStore is an optional extension of the ObjectStore returned by OpenStore.
// Reads return verified bytes or fs.ErrNotExist for a missing sidecar. Writes
// verify the payload before publishing it and wrap ErrInvalidSidecar for bad input.
type SidecarStore interface {
	ListSidecars() ([]SidecarInfo, error)
	ReadSidecar(name string) ([]byte, error)
	WriteSidecar(name string, data []byte) error
}

// ValidSidecarName reports whether name is a visible, portable .gtqv basename.
func ValidSidecarName(name string) bool {
	return len(name) <= 255 && utf8.ValidString(name) && filepath.IsLocal(name) &&
		strings.HasSuffix(name, ".gtqv") && !strings.HasPrefix(name, ".") &&
		!strings.ContainsAny(name, `/\:<>"|?*`) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (h *Handler) openSidecarStore(w http.ResponseWriter, r *http.Request, named, write bool) (SidecarStore, bool) {
	repoID, ok := h.authorizeRequest(w, r, write)
	if !ok {
		return nil, false
	}
	h.setProtocolHeaders(w)
	if named && !ValidSidecarName(r.PathValue("name")) {
		writeJSONError(w, "invalid_sidecar", "invalid GTQV sidecar name", "", http.StatusBadRequest)
		return nil, false
	}
	objects, _, err := h.store.OpenStore(r.Context(), repoID)
	if err != nil {
		writeJSONError(w, "repository_not_found", "repository not found", "", http.StatusNotFound)
		return nil, false
	}
	store, ok := objects.(SidecarStore)
	if !ok {
		writeJSONError(w, "sidecars_unsupported", "repository does not support GTQV sidecars", "", http.StatusNotImplemented)
	}
	return store, ok
}

func (h *Handler) handleListSidecars(w http.ResponseWriter, r *http.Request) {
	store, ok := h.openSidecarStore(w, r, false, false)
	if !ok {
		return
	}
	sidecars, err := store.ListSidecars()
	if err != nil {
		writeJSONError(w, "sidecar_list_failed", "could not list GTQV sidecars", "", http.StatusInternalServerError)
		return
	}
	if sidecars == nil {
		sidecars = []SidecarInfo{}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(sidecars)
}

func (h *Handler) handleGetSidecar(w http.ResponseWriter, r *http.Request) {
	store, ok := h.openSidecarStore(w, r, true, false)
	if !ok {
		return
	}
	data, err := store.ReadSidecar(r.PathValue("name"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		writeJSONError(w, "sidecar_not_found", "GTQV sidecar not found", "", http.StatusNotFound)
	case err != nil:
		writeJSONError(w, "sidecar_read_failed", "could not read verified GTQV sidecar", "", http.StatusInternalServerError)
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Write(data)
	}
}

func (h *Handler) handlePutSidecar(w http.ResponseWriter, r *http.Request) {
	store, ok := h.openSidecarStore(w, r, true, true)
	if !ok {
		return
	}
	if r.ContentLength > maxSidecarUploadBytes {
		writeJSONError(w, "payload_too_large", "GTQV sidecar exceeds 64 MiB", "", http.StatusRequestEntityTooLarge)
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxSidecarUploadBytes)
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			writeJSONError(w, "payload_too_large", "GTQV sidecar exceeds 64 MiB", "", http.StatusRequestEntityTooLarge)
			return
		}
		writeJSONError(w, "invalid_sidecar", "could not read GTQV upload", "", http.StatusBadRequest)
		return
	}
	switch err := store.WriteSidecar(r.PathValue("name"), data); {
	case errors.Is(err, ErrInvalidSidecar):
		writeJSONError(w, "invalid_sidecar", "invalid GTQV sidecar", "", http.StatusBadRequest)
	case err != nil:
		writeJSONError(w, "sidecar_write_failed", "could not store GTQV sidecar", "", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
