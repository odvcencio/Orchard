package githttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// HTTPError can be returned by Backend methods to signal that the response
// should carry a specific HTTP status code. The backend must NOT write any
// bytes to w before returning this error, so that the handler can call
// WriteHeader with the correct status code.
//
// When UseSideband is true, the handler wraps the error on sideband channel 3.
type HTTPError struct {
	Status      int
	Message     string
	UseSideband bool
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message)
}

// Backend handles the repository-specific data operations for the Git smart HTTP
// protocol. Implementations are responsible for reading/writing objects and refs.
//
// InfoRefs returns the raw pkt-line advertisement body (everything after the
// service-announcement flush packet). The handler writes HTTP headers and the
// "# service=…" preamble; the backend provides the ref list lines.
//
// UploadPack reads a want/have negotiation from r and writes a packfile response
// to w (NAK + sideband-wrapped pack data or plain pack data as appropriate).
//
// ReceivePack reads a pkt-line command stream + packfile from r, stores incoming
// objects, updates refs, and writes a pkt-line status response to w.
type Backend interface {
	InfoRefs(ctx context.Context, repoID string, svc string, w io.Writer) error
	UploadPack(ctx context.Context, repoID string, w io.Writer, r io.Reader) error
	ReceivePack(ctx context.Context, repoID string, w io.Writer, r io.Reader) error
}

// Hooks are optional callbacks invoked by the handler around protocol events.
type Hooks struct {
	// Authorize is called for every request. It must return a non-empty repoID
	// string on success, or an (httpStatus, error) pair on failure. If nil, all
	// requests are allowed and repoID is derived from the URL path.
	Authorize func(r *http.Request, owner, repo string, write bool) (repoID string, status int, err error)
}

// RefUpdate describes a single ref change from a receive-pack push.
type RefUpdate struct {
	Name string
	Old  string
	New  string
}

// Handler implements the Git smart HTTP protocol over HTTP/1.1.
// It handles the three endpoints defined by the protocol:
//
//   - GET  /{owner}/{repo}/info/refs?service=…
//   - POST /{owner}/{repo}/git-upload-pack
//   - POST /{owner}/{repo}/git-receive-pack
type Handler struct {
	backend Backend
	hooks   Hooks
}

// NewHandler creates a new Handler that delegates data operations to backend.
func NewHandler(backend Backend, hooks Hooks) *Handler {
	return &Handler{backend: backend, hooks: hooks}
}

// RegisterRoutes registers the three Git smart HTTP protocol routes on mux.
// All paths are prefixed with the provided prefix (e.g. "/git").
// Pass an empty prefix to register at the root.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, prefix string) {
	prefix = strings.TrimSuffix(prefix, "/")
	mux.HandleFunc(fmt.Sprintf("GET %s/{owner}/{repo}/info/refs", prefix), h.handleInfoRefs)
	mux.HandleFunc(fmt.Sprintf("POST %s/{owner}/{repo}/git-upload-pack", prefix), h.handleUploadPack)
	mux.HandleFunc(fmt.Sprintf("POST %s/{owner}/{repo}/git-receive-pack", prefix), h.handleReceivePack)
}

// GET /{prefix}/{owner}/{repo}/info/refs?service=git-upload-pack|git-receive-pack
func (h *Handler) handleInfoRefs(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("owner")
	repo := strings.TrimSuffix(r.PathValue("repo"), ".git")
	svc := r.URL.Query().Get("service")

	if svc != "git-upload-pack" && svc != "git-receive-pack" {
		http.Error(w, "unsupported service", http.StatusBadRequest)
		return
	}

	repoID, ok := h.authorize(w, r, owner, repo, svc == "git-receive-pack")
	if !ok {
		return
	}

	w.Header().Set("Content-Type", fmt.Sprintf("application/x-%s-advertisement", svc))
	w.Header().Set("Cache-Control", "no-cache")

	// Service announcement preamble — always emitted by the handler.
	w.Write(PktLine(fmt.Sprintf("# service=%s\n", svc)))
	w.Write(PktFlush())

	// Backend writes the capability advertisement + ref list.
	if err := h.backend.InfoRefs(r.Context(), repoID, svc, w); err != nil {
		// Headers are already sent; nothing useful we can do here.
		return
	}
}

// POST /{prefix}/{owner}/{repo}/git-upload-pack
func (h *Handler) handleUploadPack(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("owner")
	repo := strings.TrimSuffix(r.PathValue("repo"), ".git")

	repoID, ok := h.authorize(w, r, owner, repo, false)
	if !ok {
		return
	}

	w.Header().Set("Content-Type", "application/x-git-upload-pack-result")

	// Wrap w so that we can intercept the first Write and prepend WriteHeader
	// if the backend returns an HTTPError before writing anything.
	bw := &uploadPackWriter{w: w}

	if err := h.backend.UploadPack(r.Context(), repoID, bw, r.Body); err != nil {
		var httpErr *HTTPError
		if errors.As(err, &httpErr) && !bw.written {
			w.WriteHeader(httpErr.Status)
			if httpErr.UseSideband {
				_ = WriteSideband(w, 3, []byte(httpErr.Message+"\n"))
				w.Write(PktFlush())
			} else {
				w.Write(PktLine(fmt.Sprintf("ERR %s\n", httpErr.Message)))
			}
		}
		return
	}
}

// uploadPackWriter tracks whether any bytes have been written to the underlying
// ResponseWriter so that the handler can still set a non-200 status on error.
type uploadPackWriter struct {
	w       http.ResponseWriter
	written bool
}

func (u *uploadPackWriter) Write(p []byte) (int, error) {
	u.written = true
	return u.w.Write(p)
}

// POST /{prefix}/{owner}/{repo}/git-receive-pack
func (h *Handler) handleReceivePack(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("owner")
	repo := strings.TrimSuffix(r.PathValue("repo"), ".git")

	repoID, ok := h.authorize(w, r, owner, repo, true)
	if !ok {
		return
	}

	w.Header().Set("Content-Type", "application/x-git-receive-pack-result")

	if err := h.backend.ReceivePack(r.Context(), repoID, w, r.Body); err != nil {
		return
	}
}

// authorize runs the Hooks.Authorize callback (if set) and writes the
// appropriate HTTP error on failure. Returns the repoID and whether to proceed.
func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, owner, repo string, write bool) (string, bool) {
	if h.hooks.Authorize == nil {
		// Default: repoID is "{owner}/{repo}"
		return owner + "/" + repo, true
	}
	repoID, status, err := h.hooks.Authorize(r, owner, repo, write)
	if err != nil {
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		}
		http.Error(w, err.Error(), status)
		return "", false
	}
	return repoID, true
}
