-- name: CreateOrg :one
INSERT INTO orgs (name, display_name, tenant_id)
VALUES ($1, $2, $3)
RETURNING id;

-- name: GetOrg :one
SELECT id, name, display_name
FROM orgs
WHERE name = $1 AND tenant_id = $2;

-- name: GetOrgByID :one
SELECT id, name, display_name
FROM orgs
WHERE id = $1 AND tenant_id = $2;

-- name: ListUserOrgsPage :many
SELECT o.id, o.name, o.display_name
FROM orgs o
JOIN org_members om ON om.org_id = o.id
WHERE om.user_id = $1 AND o.tenant_id = $2
ORDER BY o.name ASC
LIMIT $3 OFFSET $4;

-- name: DeleteOrg :exec
DELETE FROM orgs
WHERE id = $1 AND tenant_id = $2;

-- name: AddOrgMember :exec
INSERT INTO org_members (org_id, user_id, role)
VALUES ($1, $2, $3)
ON CONFLICT (org_id, user_id) DO UPDATE SET role = EXCLUDED.role;

-- name: GetOrgMember :one
SELECT org_id, user_id, role
FROM org_members
WHERE org_id = $1 AND user_id = $2;

-- name: ListOrgMembersPage :many
SELECT om.org_id, om.user_id, u.username, om.role
FROM org_members om
JOIN users u ON u.id = om.user_id
WHERE om.org_id = $1
ORDER BY om.user_id
LIMIT $2 OFFSET $3;

-- name: RemoveOrgMember :exec
DELETE FROM org_members
WHERE org_id = $1 AND user_id = $2;
