package gotprotocol

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"strconv"
	"strings"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/pkg/grafthttp"
)

func repoLockID(ctx context.Context, owner, repo string) int64 {
	h := fnv.New64a()
	if tenantID, ok := database.TenantIDFromContext(ctx); ok && tenantID != "" {
		_, _ = h.Write([]byte(tenantID))
	}
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.ToLower(owner)))
	_, _ = h.Write([]byte{'/'})
	_, _ = h.Write([]byte(strings.ToLower(repo)))
	id := int64(h.Sum64() & 0x7fffffffffffffff)
	if id == 0 {
		return 1
	}
	return id
}

// Handler is the Orchard-specific adapter for the Graft HTTP protocol.
//
// It keeps the owner/repo URL convention used by the Orchard API while
// delegating all protocol logic to grafthttp.Handler.
type Handler struct {
	getStore      func(owner, repo string) (*gotstore.RepoStore, error)
	getStoreCtx   func(ctx context.Context, owner, repo string) (*gotstore.RepoStore, error)
	authorize     func(r *http.Request, owner, repo string, write bool) (int, error)
	indexCommit   func(ctx context.Context, owner, repo string, commitHash object.Hash) error
	validateRef   func(ctx context.Context, owner, repo, refName string, oldHash, newHash object.Hash) error
	postRefUpdate func(ctx context.Context, owner, repo, refName string, newHash object.Hash)
}

// SetStoreOpenerWithContext registers a context-aware store opener so tenant
// metadata on the request context propagates into RepoService.OpenStore.
func (h *Handler) SetStoreOpenerWithContext(fn func(ctx context.Context, owner, repo string) (*gotstore.RepoStore, error)) {
	h.getStoreCtx = fn
}

func (h *Handler) openStore(ctx context.Context, owner, repo string) (*gotstore.RepoStore, error) {
	if h.getStoreCtx != nil {
		return h.getStoreCtx(ctx, owner, repo)
	}
	return h.getStore(owner, repo)
}

// NewHandler constructs an adapter Handler.
//   - getStore opens a RepoStore by owner/repo name.
//   - authorize checks request authorization (may be nil to allow all requests).
//   - indexCommit indexes a commit after a ref update (may be nil).
func NewHandler(
	getStore func(owner, repo string) (*gotstore.RepoStore, error),
	authorize func(r *http.Request, owner, repo string, write bool) (int, error),
	indexCommit func(ctx context.Context, owner, repo string, commitHash object.Hash) error,
) *Handler {
	return &Handler{getStore: getStore, authorize: authorize, indexCommit: indexCommit}
}

// SetRefUpdateValidator registers a callback that validates each ref update
// before it is applied.  A non-nil error aborts the request with 409.
func (h *Handler) SetRefUpdateValidator(fn func(ctx context.Context, owner, repo, refName string, oldHash, newHash object.Hash) error) {
	h.validateRef = fn
}

// SetPostRefUpdateHook registers a callback invoked after each successful ref update.
func (h *Handler) SetPostRefUpdateHook(fn func(ctx context.Context, owner, repo, refName string, newHash object.Hash)) {
	h.postRefUpdate = fn
}

// RegisterRoutes sets up Graft protocol routes on the given mux.
//
// Routes follow the /graft/{owner}/{repo}/... pattern used by the Orchard API.
// Authorization runs before opening the store; the store is opened lazily via
// the context-backed grafthttp.Store implementation.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	innerMux := http.NewServeMux()

	// lazyStore opens repos lazily from context; no pre-open in the forward handler.
	lazyStore := &ownerRepoStore{open: h.openStore}

	inner := grafthttp.NewHandler(
		lazyStore,
		grafthttp.Hooks{
			AuthorizeWithStatus: func(r *http.Request, write bool) (int64, int, error) {
				owner, repo := ownerRepoFromCtx(r.Context())
				lockID := repoLockID(r.Context(), owner, repo)
				if h.authorize == nil {
					return lockID, http.StatusOK, nil
				}
				status, authErr := h.authorize(r, owner, repo, write)
				if authErr != nil {
					// If the auth layer returns 404, check whether the repo actually
					// exists.  If it does, upgrade to 403 to avoid leaking repo
					// existence information to unauthorized callers.
					if status == http.StatusNotFound {
						if rs, err := h.openStore(r.Context(), owner, repo); err == nil && rs != nil {
							status = http.StatusForbidden
							authErr = errors.New(http.StatusText(http.StatusForbidden))
						}
					}
					return 0, status, authErr
				}
				return lockID, http.StatusOK, nil
			},
			ValidateRef: func(ctx context.Context, _ int64, name string, old, new object.Hash) error {
				if h.validateRef == nil {
					return nil
				}
				owner, repo := ownerRepoFromCtx(ctx)
				return h.validateRef(ctx, owner, repo, name, old, new)
			},
			OnRefsUpdated: func(ctx context.Context, _ int64, updates []grafthttp.RefUpdate) error {
				owner, repo := ownerRepoFromCtx(ctx)
				for _, u := range updates {
					if u.New != "" && h.indexCommit != nil {
						if err := h.indexCommit(ctx, owner, repo, u.New); err != nil {
							return fmt.Errorf("indexing ref %s: %w", u.Name, err)
						}
					}
					if h.postRefUpdate != nil {
						h.postRefUpdate(ctx, owner, repo, u.Name, u.New)
					}
				}
				return nil
			},
		},
	)
	inner.RegisterRoutes(innerMux, "/graft/")

	// forward builds an http.HandlerFunc that attaches owner/repo to context,
	// rewrites the path to use the synthetic repoID, and delegates to the inner mux.
	forward := func(innerSuffix, tailParam string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			owner := r.PathValue("owner")
			repo := r.PathValue("repo")

			ctx := contextWithOwnerRepo(r.Context(), owner, repo)
			r2 := r.Clone(ctx)
			r2.URL.Path = "/graft/" + strconv.FormatInt(syntheticRepoID, 10) + "/" + innerSuffix
			r2.URL.RawPath = ""
			if tailParam != "" {
				// Preserve escaping so the inner mux matches the same single
				// segment, even when its decoded value contains slashes or dots.
				escapedPath := r.URL.EscapedPath()
				r2.URL.RawPath = r2.URL.Path + escapedPath[strings.LastIndexByte(escapedPath, '/'):]
				r2.URL.Path += "/" + r.PathValue(tailParam)
			}
			r2.RequestURI = r2.URL.RequestURI()
			innerMux.ServeHTTP(w, r2)
		}
	}

	mux.HandleFunc("GET /graft/{owner}/{repo}/refs", forward("refs", ""))
	mux.HandleFunc("POST /graft/{owner}/{repo}/objects/batch", forward("objects/batch", ""))
	mux.HandleFunc("GET /graft/{owner}/{repo}/objects/{hash}", forward("objects", "hash"))
	mux.HandleFunc("POST /graft/{owner}/{repo}/objects", forward("objects", ""))
	mux.HandleFunc("POST /graft/{owner}/{repo}/refs", forward("refs", ""))
	mux.HandleFunc("GET /graft/{owner}/{repo}/sidecars", forward("sidecars", ""))
	mux.HandleFunc("GET /graft/{owner}/{repo}/sidecars/{name}", forward("sidecars", "name"))
	mux.HandleFunc("PUT /graft/{owner}/{repo}/sidecars/{name}", forward("sidecars", "name"))
}

// syntheticRepoID is the placeholder numeric repo ID used within a single
// request; the actual store is opened lazily from context by owner/repo name.
const syntheticRepoID = int64(1)

// ---- ownerRepoStore: grafthttp.Store that opens repos lazily via context ----

// ownerRepoStore implements grafthttp.Store.  It reads owner/repo from the
// request context and opens the corresponding RepoStore on demand.
type ownerRepoStore struct {
	open func(ctx context.Context, owner, repo string) (*gotstore.RepoStore, error)
}

func (s *ownerRepoStore) OpenStore(ctx context.Context, _ int64) (grafthttp.ObjectStore, grafthttp.RefStore, error) {
	owner, repo := ownerRepoFromCtx(ctx)
	if owner == "" || repo == "" {
		return nil, nil, fmt.Errorf("repository not found")
	}
	rs, err := s.open(ctx, owner, repo)
	if err != nil {
		return nil, nil, err
	}
	return &objectStoreAdapter{rs.Objects, rs}, &refStoreAdapter{rs.Refs}, nil
}

// ---- objectStoreAdapter wraps *object.Store ----

type objectStoreAdapter struct {
	s *object.Store
	grafthttp.SidecarStore
}

func (a *objectStoreAdapter) Has(hash object.Hash) bool { return a.s.Has(hash) }
func (a *objectStoreAdapter) Read(hash object.Hash) (object.ObjectType, []byte, error) {
	return a.s.Read(hash)
}
func (a *objectStoreAdapter) Write(objType object.ObjectType, data []byte) (object.Hash, error) {
	return a.s.Write(objType, data)
}
func (a *objectStoreAdapter) ReadCommit(hash object.Hash) (*object.CommitObj, error) {
	return a.s.ReadCommit(hash)
}
func (a *objectStoreAdapter) ReadTree(hash object.Hash) (*object.TreeObj, error) {
	return a.s.ReadTree(hash)
}
func (a *objectStoreAdapter) ReadTag(hash object.Hash) (*object.TagObj, error) {
	return a.s.ReadTag(hash)
}
func (a *objectStoreAdapter) ReadEntityList(hash object.Hash) (*object.EntityListObj, error) {
	return a.s.ReadEntityList(hash)
}

// ---- refStoreAdapter wraps *gotstore.Refs ----

type refStoreAdapter struct {
	r *gotstore.Refs
}

func (a *refStoreAdapter) ListAll() (map[string]object.Hash, error) { return a.r.ListAll() }
func (a *refStoreAdapter) Get(name string) (object.Hash, error)     { return a.r.Get(name) }
func (a *refStoreAdapter) Update(name string, expectedOld *object.Hash, newHash *object.Hash) error {
	err := a.r.Update(name, expectedOld, newHash)
	if err == nil {
		return nil
	}
	// Translate gotstore.RefCASMismatchError so the library can detect it via
	// errors.As without importing gotstore.
	var casMismatch *gotstore.RefCASMismatchError
	if errors.As(err, &casMismatch) {
		return &grafthttp.RefCASMismatchError{
			Name:     casMismatch.Name,
			Expected: casMismatch.Expected,
			Actual:   casMismatch.Actual,
		}
	}
	return err
}

// ---- context helpers ----

type ownerRepoCtxKey struct{}

type ownerRepoVal struct{ owner, repo string }

func contextWithOwnerRepo(ctx context.Context, owner, repo string) context.Context {
	return context.WithValue(ctx, ownerRepoCtxKey{}, ownerRepoVal{owner, repo})
}

func ownerRepoFromCtx(ctx context.Context) (owner, repo string) {
	v, _ := ctx.Value(ownerRepoCtxKey{}).(ownerRepoVal)
	return v.owner, v.repo
}
