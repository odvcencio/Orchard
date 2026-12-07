package api

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/service"
)

const (
	maxReleaseAssetUploadSize = 512 << 20
	maxReleaseAssetFormMemory = 32 << 20
)

// GET /api/v1/repos/{owner}/{repo}/releases
func (s *Server) handleListReleases(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	enabled := s.repoReleasesEnabled(repo)

	releases := []service.Release{}
	if enabled {
		var err error
		releases, err = s.releaseSvc.List(r.Context(), repo)
		if err != nil {
			slog.Error("list releases", "repo_id", repo.ID, "error", err)
			jsonError(w, "internal error", http.StatusInternalServerError)
			return
		}
		if releases == nil {
			releases = []service.Release{}
		}
	}

	jsonResponse(w, http.StatusOK, struct {
		Releases        []service.Release `json:"releases"`
		Enabled         bool              `json:"enabled"`
		CanManageAssets bool              `json:"can_manage_assets"`
	}{
		Releases:        releases,
		Enabled:         enabled,
		CanManageAssets: enabled && s.viewerCanRepoAction(r.Context(), repo, repoActionPush),
	})
}

// POST /api/v1/repos/{owner}/{repo}/release-assets?tag=...
func (s *Server) handleUploadReleaseAsset(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
	if !ok {
		return
	}
	if !s.repoReleasesEnabled(repo) {
		jsonError(w, "not found", http.StatusNotFound)
		return
	}

	claims := auth.GetClaims(r.Context())
	if claims == nil {
		jsonError(w, "authentication required", http.StatusUnauthorized)
		return
	}

	tagName := strings.TrimSpace(r.URL.Query().Get("tag"))
	if tagName == "" {
		jsonError(w, "tag is required", http.StatusBadRequest)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxReleaseAssetUploadSize)
	if err := r.ParseMultipartForm(maxReleaseAssetFormMemory); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			jsonError(w, "release asset exceeds upload limit", http.StatusRequestEntityTooLarge)
			return
		}
		jsonError(w, "invalid multipart form", http.StatusBadRequest)
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		jsonError(w, "file is required", http.StatusBadRequest)
		return
	}
	defer file.Close()

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = header.Filename
	}

	asset, err := s.releaseSvc.UploadAsset(
		r.Context(),
		repo,
		tagName,
		name,
		header.Header.Get("Content-Type"),
		file,
		claims.UserID,
	)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrReleaseTagNotFound):
			jsonError(w, "tag not found", http.StatusNotFound)
		default:
			slog.Error("upload release asset", "repo_id", repo.ID, "tag", tagName, "error", err)
			jsonError(w, "internal error", http.StatusInternalServerError)
		}
		return
	}

	jsonResponse(w, http.StatusCreated, asset)
}

// GET /api/v1/repos/{owner}/{repo}/release-assets/{id}
func (s *Server) handleGetReleaseAsset(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	if !s.repoReleasesEnabled(repo) {
		jsonError(w, "not found", http.StatusNotFound)
		return
	}

	assetID, ok := parsePathPositiveInt64(w, r, "id", "release asset id")
	if !ok {
		return
	}

	asset, file, err := s.releaseSvc.OpenAsset(r.Context(), repo, assetID)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			jsonError(w, "not found", http.StatusNotFound)
		case errors.Is(err, os.ErrNotExist):
			slog.Error("release asset file missing", "repo_id", repo.ID, "asset_id", assetID, "error", err)
			jsonError(w, "not found", http.StatusNotFound)
		default:
			slog.Error("get release asset", "repo_id", repo.ID, "asset_id", assetID, "error", err)
			jsonError(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	defer file.Close()

	contentType := strings.TrimSpace(asset.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(asset.Name, `"`, "")+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, asset.Name, asset.CreatedAt, file)
}

// DELETE /api/v1/repos/{owner}/{repo}/release-assets/{id}
func (s *Server) handleDeleteReleaseAsset(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionPush)
	if !ok {
		return
	}
	if !s.repoReleasesEnabled(repo) {
		jsonError(w, "not found", http.StatusNotFound)
		return
	}

	assetID, ok := parsePathPositiveInt64(w, r, "id", "release asset id")
	if !ok {
		return
	}

	if err := s.releaseSvc.DeleteAsset(r.Context(), repo, assetID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "not found", http.StatusNotFound)
			return
		}
		slog.Error("delete release asset", "repo_id", repo.ID, "asset_id", assetID, "error", err)
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
