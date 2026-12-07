package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

var ErrReleaseTagNotFound = errors.New("release tag not found")

type Release struct {
	Name      string                `json:"name"`
	Hash      string                `json:"hash,omitempty"`
	Tagger    string                `json:"tagger,omitempty"`
	Message   string                `json:"message,omitempty"`
	Date      int64                 `json:"date,omitempty"`
	TagExists bool                  `json:"tag_exists"`
	Assets    []models.ReleaseAsset `json:"assets"`
}

type ReleaseService struct {
	db        database.DB
	repoSvc   *RepoService
	browseSvc *BrowseService
}

func NewReleaseService(db database.DB, repoSvc *RepoService, browseSvc *BrowseService) *ReleaseService {
	return &ReleaseService{
		db:        db,
		repoSvc:   repoSvc,
		browseSvc: browseSvc,
	}
}

func (s *ReleaseService) List(ctx context.Context, repo *models.Repository) ([]Release, error) {
	if repo == nil {
		return nil, errors.New("repository is required")
	}

	tags, err := s.browseSvc.ListTags(ctx, repo.OwnerName, repo.Name)
	if err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	assets, err := s.db.ListReleaseAssets(ctx, repo.ID)
	if err != nil {
		return nil, fmt.Errorf("list release assets: %w", err)
	}

	releaseMap := make(map[string]*Release, len(tags))
	for _, tag := range tags {
		releaseMap[tag.Name] = &Release{
			Name:      tag.Name,
			Hash:      tag.Hash,
			Tagger:    tag.Tagger,
			Message:   tag.Message,
			Date:      tag.Date,
			TagExists: true,
			Assets:    []models.ReleaseAsset{},
		}
	}

	for _, asset := range assets {
		release := releaseMap[asset.TagName]
		if release == nil {
			release = &Release{
				Name:   asset.TagName,
				Assets: []models.ReleaseAsset{},
			}
			releaseMap[asset.TagName] = release
		}
		release.Assets = append(release.Assets, asset)
	}

	releases := make([]Release, 0, len(releaseMap))
	for _, release := range releaseMap {
		if release.Message == "" && len(release.Assets) == 0 {
			continue
		}
		sort.Slice(release.Assets, func(i, j int) bool {
			if !release.Assets[i].CreatedAt.Equal(release.Assets[j].CreatedAt) {
				return release.Assets[i].CreatedAt.After(release.Assets[j].CreatedAt)
			}
			return release.Assets[i].Name < release.Assets[j].Name
		})
		releases = append(releases, *release)
	}

	sort.Slice(releases, func(i, j int) bool {
		leftTime := releaseSortTime(releases[i])
		rightTime := releaseSortTime(releases[j])
		if leftTime != rightTime {
			return leftTime > rightTime
		}
		return releases[i].Name < releases[j].Name
	})

	return releases, nil
}

func (s *ReleaseService) UploadAsset(
	ctx context.Context,
	repo *models.Repository,
	tagName string,
	filename string,
	contentType string,
	content io.Reader,
	createdByUserID int64,
) (*models.ReleaseAsset, error) {
	if repo == nil {
		return nil, errors.New("repository is required")
	}

	tagName = strings.TrimSpace(tagName)
	if tagName == "" {
		return nil, fmt.Errorf("%w: empty tag", ErrReleaseTagNotFound)
	}
	if _, err := s.browseSvc.ResolveRef(ctx, repo.OwnerName, repo.Name, tagName); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrReleaseTagNotFound, tagName)
	}

	root := s.repoSvc.StoragePathForRepo(ctx, repo)
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("repository storage path unavailable")
	}

	assetRoot := filepath.Join(root, ".orchard", "release-assets")
	tagDir := filepath.Join(assetRoot, shortTextHash(tagName))
	if err := os.MkdirAll(tagDir, 0o755); err != nil {
		return nil, fmt.Errorf("create release asset directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(tagDir, ".upload-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary release asset: %w", err)
	}
	defer func() {
		_ = os.Remove(tmpFile.Name())
	}()

	hasher := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmpFile, hasher), content)
	if err != nil {
		_ = tmpFile.Close()
		return nil, fmt.Errorf("write release asset: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return nil, fmt.Errorf("close temporary release asset: %w", err)
	}

	name := sanitizeReleaseAssetName(filename)
	suffix, err := randomHex(6)
	if err != nil {
		return nil, fmt.Errorf("generate release asset suffix: %w", err)
	}

	finalPath := filepath.Join(tagDir, suffix+"-"+name)
	if err := os.Rename(tmpFile.Name(), finalPath); err != nil {
		return nil, fmt.Errorf("persist release asset: %w", err)
	}

	relPath, err := filepath.Rel(root, finalPath)
	if err != nil {
		_ = os.Remove(finalPath)
		return nil, fmt.Errorf("derive release asset path: %w", err)
	}
	if isEscapingRelativePath(relPath) {
		_ = os.Remove(finalPath)
		return nil, errors.New("invalid release asset path")
	}

	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}

	asset := &models.ReleaseAsset{
		RepoID:          repo.ID,
		TagName:         tagName,
		Name:            name,
		ContentType:     contentType,
		Size:            size,
		SHA256:          hex.EncodeToString(hasher.Sum(nil)),
		StoragePath:     filepath.ToSlash(relPath),
		CreatedByUserID: createdByUserID,
	}
	if err := s.db.CreateReleaseAsset(ctx, asset); err != nil {
		_ = os.Remove(finalPath)
		return nil, fmt.Errorf("create release asset metadata: %w", err)
	}

	stored, err := s.db.GetReleaseAsset(ctx, repo.ID, asset.ID)
	if err != nil {
		return nil, fmt.Errorf("reload release asset metadata: %w", err)
	}
	return stored, nil
}

func (s *ReleaseService) OpenAsset(ctx context.Context, repo *models.Repository, assetID int64) (*models.ReleaseAsset, *os.File, error) {
	if repo == nil {
		return nil, nil, errors.New("repository is required")
	}

	asset, err := s.db.GetReleaseAsset(ctx, repo.ID, assetID)
	if err != nil {
		return nil, nil, err
	}

	root := s.repoSvc.StoragePathForRepo(ctx, repo)
	path, err := resolveReleaseAssetPath(root, asset.StoragePath)
	if err != nil {
		return nil, nil, err
	}

	file, err := os.Open(path)
	if err != nil {
		return asset, nil, err
	}
	return asset, file, nil
}

func (s *ReleaseService) DeleteAsset(ctx context.Context, repo *models.Repository, assetID int64) error {
	if repo == nil {
		return errors.New("repository is required")
	}

	asset, err := s.db.GetReleaseAsset(ctx, repo.ID, assetID)
	if err != nil {
		return err
	}
	if err := s.db.DeleteReleaseAsset(ctx, repo.ID, assetID); err != nil {
		return err
	}

	root := s.repoSvc.StoragePathForRepo(ctx, repo)
	if path, pathErr := resolveReleaseAssetPath(root, asset.StoragePath); pathErr == nil {
		if err := os.Remove(path); err == nil || errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(filepath.Dir(path))
		}
	}
	return nil
}

func releaseSortTime(release Release) int64 {
	if release.Date > 0 {
		return release.Date
	}
	if len(release.Assets) > 0 {
		return release.Assets[0].CreatedAt.Unix()
	}
	return 0
}

func sanitizeReleaseAssetName(name string) string {
	name = strings.TrimSpace(filepath.Base(name))
	name = strings.Map(func(r rune) rune {
		switch {
		case r == '/', r == '\\', r == 0:
			return '-'
		case r < 32:
			return -1
		default:
			return r
		}
	}, name)
	name = strings.Trim(name, ". ")
	if name == "" {
		return "asset"
	}
	return name
}

func resolveReleaseAssetPath(root, relativePath string) (string, error) {
	root = filepath.Clean(root)
	if root == "." || strings.TrimSpace(root) == "" {
		return "", errors.New("repository storage path unavailable")
	}

	relativePath = filepath.Clean(filepath.FromSlash(relativePath))
	if relativePath == "." || filepath.IsAbs(relativePath) || isEscapingRelativePath(relativePath) {
		return "", errors.New("invalid release asset path")
	}

	absPath := filepath.Clean(filepath.Join(root, relativePath))
	if absPath != root && !strings.HasPrefix(absPath, root+string(os.PathSeparator)) {
		return "", errors.New("invalid release asset path")
	}
	return absPath, nil
}

func isEscapingRelativePath(path string) bool {
	return path == ".." || strings.HasPrefix(path, ".."+string(os.PathSeparator))
}

func shortTextHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:8])
}

func randomHex(byteCount int) (string, error) {
	buf := make([]byte, byteCount)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
