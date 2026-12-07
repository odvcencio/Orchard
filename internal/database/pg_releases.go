package database

import (
	"context"
	"database/sql"

	"github.com/odvcencio/orchard/internal/models"
)

func (p *PostgresDB) CreateReleaseAsset(ctx context.Context, asset *models.ReleaseAsset) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO release_assets (
			repo_id, tag_name, name, content_type, size_bytes, sha256, storage_path, created_by_user_id, tenant_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, created_at`,
		asset.RepoID,
		asset.TagName,
		asset.Name,
		asset.ContentType,
		asset.Size,
		asset.SHA256,
		asset.StoragePath,
		asset.CreatedByUserID,
		tenantID,
	).Scan(&asset.ID, &asset.CreatedAt)
}

func (p *PostgresDB) GetReleaseAsset(ctx context.Context, repoID, assetID int64) (*models.ReleaseAsset, error) {
	tenantID := tenantIDForContext(ctx)
	asset := &models.ReleaseAsset{}
	err := p.db.QueryRowContext(ctx,
		`SELECT ra.id, ra.repo_id, ra.tag_name, ra.name, ra.content_type, ra.size_bytes, ra.sha256, ra.storage_path,
		        ra.created_by_user_id, COALESCE(u.username, ''), ra.created_at
		 FROM release_assets ra
		 LEFT JOIN users u ON u.id = ra.created_by_user_id AND u.tenant_id = ra.tenant_id
		 WHERE ra.repo_id = $1 AND ra.id = $2 AND ra.tenant_id = $3`,
		repoID,
		assetID,
		tenantID,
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

func (p *PostgresDB) ListReleaseAssets(ctx context.Context, repoID int64) ([]models.ReleaseAsset, error) {
	tenantID := tenantIDForContext(ctx)
	rows, err := p.db.QueryContext(ctx,
		`SELECT ra.id, ra.repo_id, ra.tag_name, ra.name, ra.content_type, ra.size_bytes, ra.sha256, ra.storage_path,
		        ra.created_by_user_id, COALESCE(u.username, ''), ra.created_at
		 FROM release_assets ra
		 LEFT JOIN users u ON u.id = ra.created_by_user_id AND u.tenant_id = ra.tenant_id
		 WHERE ra.repo_id = $1 AND ra.tenant_id = $2
		 ORDER BY ra.tag_name ASC, ra.created_at DESC, ra.id DESC`,
		repoID,
		tenantID,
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

func (p *PostgresDB) DeleteReleaseAsset(ctx context.Context, repoID, assetID int64) error {
	tenantID := tenantIDForContext(ctx)
	res, err := p.db.ExecContext(ctx,
		`DELETE FROM release_assets WHERE repo_id = $1 AND id = $2 AND tenant_id = $3`,
		repoID,
		assetID,
		tenantID,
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
