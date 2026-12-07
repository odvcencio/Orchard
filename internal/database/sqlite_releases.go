package database

import (
	"context"
	"database/sql"

	"github.com/odvcencio/orchard/internal/models"
)

func (s *SQLiteDB) CreateReleaseAsset(ctx context.Context, asset *models.ReleaseAsset) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO release_assets (
			repo_id, tag_name, name, content_type, size_bytes, sha256, storage_path, created_by_user_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		asset.RepoID,
		asset.TagName,
		asset.Name,
		asset.ContentType,
		asset.Size,
		asset.SHA256,
		asset.StoragePath,
		asset.CreatedByUserID,
	)
	if err != nil {
		return err
	}

	asset.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at FROM release_assets WHERE id = ?`,
		asset.ID,
	).Scan(&asset.CreatedAt)
}

func (s *SQLiteDB) GetReleaseAsset(ctx context.Context, repoID, assetID int64) (*models.ReleaseAsset, error) {
	asset := &models.ReleaseAsset{}
	err := s.db.QueryRowContext(ctx,
		`SELECT ra.id, ra.repo_id, ra.tag_name, ra.name, ra.content_type, ra.size_bytes, ra.sha256, ra.storage_path,
		        ra.created_by_user_id, COALESCE(u.username, ''), ra.created_at
		 FROM release_assets ra
		 LEFT JOIN users u ON u.id = ra.created_by_user_id
		 WHERE ra.repo_id = ? AND ra.id = ?`,
		repoID,
		assetID,
	).Scan(
		&asset.ID,
		&asset.RepoID,
		&asset.TagName,
		&asset.Name,
		&asset.ContentType,
		&asset.Size,
		&asset.SHA256,
		&asset.StoragePath,
		&asset.CreatedByUserID,
		&asset.CreatedByUsername,
		&asset.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return asset, nil
}

func (s *SQLiteDB) ListReleaseAssets(ctx context.Context, repoID int64) ([]models.ReleaseAsset, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT ra.id, ra.repo_id, ra.tag_name, ra.name, ra.content_type, ra.size_bytes, ra.sha256, ra.storage_path,
		        ra.created_by_user_id, COALESCE(u.username, ''), ra.created_at
		 FROM release_assets ra
		 LEFT JOIN users u ON u.id = ra.created_by_user_id
		 WHERE ra.repo_id = ?
		 ORDER BY ra.tag_name ASC, ra.created_at DESC, ra.id DESC`,
		repoID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var assets []models.ReleaseAsset
	for rows.Next() {
		var asset models.ReleaseAsset
		if err := rows.Scan(
			&asset.ID,
			&asset.RepoID,
			&asset.TagName,
			&asset.Name,
			&asset.ContentType,
			&asset.Size,
			&asset.SHA256,
			&asset.StoragePath,
			&asset.CreatedByUserID,
			&asset.CreatedByUsername,
			&asset.CreatedAt,
		); err != nil {
			return nil, err
		}
		assets = append(assets, asset)
	}
	return assets, rows.Err()
}

func (s *SQLiteDB) DeleteReleaseAsset(ctx context.Context, repoID, assetID int64) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM release_assets WHERE repo_id = ? AND id = ?`,
		repoID,
		assetID,
	)
	if err != nil {
		return err
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}
