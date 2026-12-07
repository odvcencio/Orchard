-- name: CreateRepository :one
INSERT INTO repositories (owner_user_id, owner_org_id, parent_repo_id, name, description, default_branch, is_private, storage_path, tenant_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id, created_at;

-- name: UpdateRepositoryStoragePath :exec
UPDATE repositories
SET storage_path = $1
WHERE id = $2;

-- name: GetRepositoryByUserOwner :one
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       u.username AS owner_name,
       COALESCE(pu.username, po.name, '') AS parent_owner,
       COALESCE(pr.name, '') AS parent_name
FROM repositories r
JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
LEFT JOIN users pu ON pu.id = pr.owner_user_id
LEFT JOIN orgs po ON po.id = pr.owner_org_id
WHERE u.username = $1 AND r.name = $2 AND r.tenant_id = $3;

-- name: GetRepositoryByOrgOwner :one
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       o.name AS owner_name,
       COALESCE(pu.username, po.name, '') AS parent_owner,
       COALESCE(pr.name, '') AS parent_name
FROM repositories r
JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
LEFT JOIN users pu ON pu.id = pr.owner_user_id
LEFT JOIN orgs po ON po.id = pr.owner_org_id
WHERE o.name = $1 AND r.name = $2 AND r.tenant_id = $3;

-- name: GetRepositoryByID :one
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       COALESCE(u.username, o.name, '') AS owner_name,
       COALESCE(pu.username, po.name, '') AS parent_owner,
       COALESCE(pr.name, '') AS parent_name
FROM repositories r
LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
LEFT JOIN users pu ON pu.id = pr.owner_user_id
LEFT JOIN orgs po ON po.id = pr.owner_org_id
WHERE r.id = $1 AND r.tenant_id = $2;

-- name: ListUserOwnedRepositoriesPage :many
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       COALESCE(u.username, o.name, '') AS owner_name,
       COALESCE(pu.username, po.name, '') AS parent_owner,
       COALESCE(pr.name, '') AS parent_name
FROM repositories r
LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
LEFT JOIN users pu ON pu.id = pr.owner_user_id
LEFT JOIN orgs po ON po.id = pr.owner_org_id
WHERE r.owner_user_id = $1 AND r.tenant_id = $2
ORDER BY r.created_at DESC
LIMIT $3 OFFSET $4;

-- name: CountUserOwnedRepositoriesByVisibility :one
SELECT COUNT(*) FROM repositories
WHERE owner_user_id = $1 AND tenant_id = $2 AND is_private = $3;

-- name: ListRepositoryForksPage :many
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       COALESCE(u.username, o.name, '') AS owner_name,
       COALESCE(pu.username, po.name, '') AS parent_owner,
       COALESCE(pr.name, '') AS parent_name
FROM repositories r
LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
LEFT JOIN users pu ON pu.id = pr.owner_user_id
LEFT JOIN orgs po ON po.id = pr.owner_org_id
WHERE r.parent_repo_id = $1 AND r.tenant_id = $2
ORDER BY r.created_at DESC, r.id DESC
LIMIT $3 OFFSET $4;

-- name: ListPublicRepositoriesPageByCreated :many
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       COALESCE(u.username, o.name, '') AS owner_name,
       COALESCE(pu.username, po.name, '') AS parent_owner,
       COALESCE(pr.name, '') AS parent_name,
       (SELECT COUNT(*) FROM repo_stars WHERE repo_id = r.id) AS star_count
FROM repositories r
LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
LEFT JOIN users pu ON pu.id = pr.owner_user_id
LEFT JOIN orgs po ON po.id = pr.owner_org_id
WHERE r.is_private = false AND r.tenant_id = $1
ORDER BY r.created_at DESC, r.id DESC
LIMIT $2 OFFSET $3;

-- name: ListPublicRepositoriesPageByStars :many
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       COALESCE(u.username, o.name, '') AS owner_name,
       COALESCE(pu.username, po.name, '') AS parent_owner,
       COALESCE(pr.name, '') AS parent_name,
       (SELECT COUNT(*) FROM repo_stars WHERE repo_id = r.id) AS star_count
FROM repositories r
LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
LEFT JOIN users pu ON pu.id = pr.owner_user_id
LEFT JOIN orgs po ON po.id = pr.owner_org_id
WHERE r.is_private = false AND r.tenant_id = $1
ORDER BY star_count DESC, r.id DESC
LIMIT $2 OFFSET $3;

-- name: ListPublicRepositoriesByOwner :many
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       COALESCE(u.username, o.name, '') AS owner_name,
       COALESCE(pu.username, po.name, '') AS parent_owner,
       COALESCE(pr.name, '') AS parent_name,
       (SELECT COUNT(*) FROM repo_stars WHERE repo_id = r.id) AS star_count
FROM repositories r
LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
LEFT JOIN users pu ON pu.id = pr.owner_user_id
LEFT JOIN orgs po ON po.id = pr.owner_org_id
WHERE r.is_private = false AND r.tenant_id = $1 AND (u.username = $2 OR o.name = $2)
ORDER BY r.created_at DESC, r.id DESC;

-- name: UpdateRepository :exec
UPDATE repositories
SET description = $1, default_branch = $2, is_private = $3
WHERE id = $4 AND tenant_id = $5;

-- name: DeleteRepository :exec
DELETE FROM repositories
WHERE id = $1 AND tenant_id = $2;

-- name: AddRepoStar :exec
INSERT INTO repo_stars (repo_id, user_id)
VALUES ($1, $2)
ON CONFLICT (repo_id, user_id) DO NOTHING;

-- name: RemoveRepoStar :exec
DELETE FROM repo_stars
WHERE repo_id = $1 AND user_id = $2;

-- name: IsRepoStarred :one
SELECT EXISTS(SELECT 1 FROM repo_stars WHERE repo_id = $1 AND user_id = $2);

-- name: CountRepoStars :one
SELECT COUNT(*) FROM repo_stars WHERE repo_id = $1;

-- name: ListRepoStargazersPage :many
SELECT u.id, u.username, u.email, u.password_hash, u.is_admin, u.created_at
FROM repo_stars rs
JOIN users u ON u.id = rs.user_id
WHERE rs.repo_id = $1
ORDER BY rs.created_at DESC, u.id DESC
LIMIT $2 OFFSET $3;

-- name: ListUserStarredRepositoriesPage :many
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       COALESCE(u.username, o.name, '') AS owner_name
FROM repo_stars rs
JOIN repositories r ON r.id = rs.repo_id
LEFT JOIN users u ON u.id = r.owner_user_id
LEFT JOIN orgs o ON o.id = r.owner_org_id
WHERE rs.user_id = $1
ORDER BY rs.created_at DESC, r.id DESC
LIMIT $2 OFFSET $3;

-- name: AddCollaborator :exec
INSERT INTO collaborators (repo_id, user_id, role)
VALUES ($1, $2, $3)
ON CONFLICT (repo_id, user_id) DO UPDATE SET role = EXCLUDED.role;

-- name: GetCollaborator :one
SELECT repo_id, user_id, role
FROM collaborators
WHERE repo_id = $1 AND user_id = $2;

-- name: ListCollaboratorsPage :many
SELECT repo_id, user_id, role
FROM collaborators
WHERE repo_id = $1
ORDER BY user_id
LIMIT $2 OFFSET $3;

-- name: RemoveCollaborator :exec
DELETE FROM collaborators
WHERE repo_id = $1 AND user_id = $2;

-- name: ListOrgRepositoriesPage :many
SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at,
       o.name AS owner_name
FROM repositories r
JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
WHERE r.owner_org_id = $1 AND r.tenant_id = $2
ORDER BY r.created_at DESC, r.id DESC
LIMIT $3 OFFSET $4;
