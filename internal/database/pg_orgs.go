package database

import (
	"context"
	"database/sql"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Organizations ---

func (p *PostgresDB) CreateOrg(ctx context.Context, o *models.Org) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO orgs (name, display_name, tenant_id) VALUES ($1, $2, $3) RETURNING id`,
		o.Name, o.DisplayName, tenantID).Scan(&o.ID)
}

func (p *PostgresDB) GetOrg(ctx context.Context, name string) (*models.Org, error) {
	tenantID := tenantIDForContext(ctx)
	o := &models.Org{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, name, display_name FROM orgs WHERE name = $1 AND tenant_id = $2`, name, tenantID).
		Scan(&o.ID, &o.Name, &o.DisplayName)
	if err != nil {
		return nil, err
	}
	return o, nil
}

func (p *PostgresDB) GetOrgByID(ctx context.Context, id int64) (*models.Org, error) {
	tenantID := tenantIDForContext(ctx)
	o := &models.Org{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, name, display_name FROM orgs WHERE id = $1 AND tenant_id = $2`, id, tenantID).
		Scan(&o.ID, &o.Name, &o.DisplayName)
	if err != nil {
		return nil, err
	}
	return o, nil
}

func (p *PostgresDB) ListUserOrgs(ctx context.Context, userID int64) ([]models.Org, error) {
	return p.ListUserOrgsPage(ctx, userID, 1<<30, 0)
}

func (p *PostgresDB) ListUserOrgsPage(ctx context.Context, userID int64, limit, offset int) ([]models.Org, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT o.id, o.name, o.display_name FROM orgs o
		 JOIN org_members om ON om.org_id = o.id AND om.tenant_id = o.tenant_id
		 WHERE om.user_id = $1 AND om.tenant_id = $2 AND o.tenant_id = $2
		 ORDER BY o.name ASC
		 LIMIT $3 OFFSET $4`, userID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var orgs []models.Org
	for rows.Next() {
		var o models.Org
		if err := rows.Scan(&o.ID, &o.Name, &o.DisplayName); err != nil {
			return nil, err
		}
		orgs = append(orgs, o)
	}
	return orgs, rows.Err()
}

func (p *PostgresDB) DeleteOrg(ctx context.Context, id int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx, `DELETE FROM orgs WHERE id = $1 AND tenant_id = $2`, id, tenantID)
	return err
}

func (p *PostgresDB) AddOrgMember(ctx context.Context, m *models.OrgMember) error {
	tenantID := tenantIDForContext(ctx)
	result, err := p.db.ExecContext(ctx,
		`INSERT INTO org_members (org_id, user_id, role, tenant_id)
		 SELECT o.id, u.id, $3, $4
		 FROM orgs o
		 JOIN users u ON u.id = $2 AND u.tenant_id = $4
		 WHERE o.id = $1 AND o.tenant_id = $4
		 ON CONFLICT (org_id, user_id) DO UPDATE SET role = EXCLUDED.role`,
		m.OrgID, m.UserID, m.Role, tenantID)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (p *PostgresDB) GetOrgMember(ctx context.Context, orgID, userID int64) (*models.OrgMember, error) {
	tenantID := tenantIDForContext(ctx)
	m := &models.OrgMember{}
	err := p.db.QueryRowContext(ctx,
		`SELECT org_id, user_id, role FROM org_members WHERE org_id = $1 AND user_id = $2 AND tenant_id = $3`, orgID, userID, tenantID).
		Scan(&m.OrgID, &m.UserID, &m.Role)
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (p *PostgresDB) ListOrgMembers(ctx context.Context, orgID int64) ([]models.OrgMember, error) {
	return p.ListOrgMembersPage(ctx, orgID, 1<<30, 0)
}

func (p *PostgresDB) ListOrgMembersPage(ctx context.Context, orgID int64, limit, offset int) ([]models.OrgMember, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT om.org_id, om.user_id, u.username, om.role
		 FROM org_members om
		 JOIN users u ON u.id = om.user_id AND u.tenant_id = om.tenant_id
		 WHERE om.org_id = $1 AND om.tenant_id = $2
		 ORDER BY om.user_id
		 LIMIT $3 OFFSET $4`, orgID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []models.OrgMember
	for rows.Next() {
		var m models.OrgMember
		if err := rows.Scan(&m.OrgID, &m.UserID, &m.Username, &m.Role); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

func (p *PostgresDB) RemoveOrgMember(ctx context.Context, orgID, userID int64) error {
	tenantID := tenantIDForContext(ctx)
	if _, err := p.db.ExecContext(ctx,
		`DELETE FROM org_team_members tm
		 USING org_teams t
		 WHERE tm.team_id = t.id
		   AND tm.user_id = $1
		   AND t.org_id = $2
		   AND tm.tenant_id = $3
		   AND t.tenant_id = $3`,
		userID, orgID, tenantID,
	); err != nil {
		return err
	}
	_, err := p.db.ExecContext(ctx, `DELETE FROM org_members WHERE org_id = $1 AND user_id = $2 AND tenant_id = $3`, orgID, userID, tenantID)
	return err
}

func (p *PostgresDB) CreateOrgTeam(ctx context.Context, team *models.OrgTeam) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO org_teams (org_id, slug, name, description, tenant_id)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING id, created_at`,
		team.OrgID, team.Slug, team.Name, team.Description, tenantID,
	).Scan(&team.ID, &team.CreatedAt)
}

func (p *PostgresDB) GetOrgTeam(ctx context.Context, orgID int64, slug string) (*models.OrgTeam, error) {
	tenantID := tenantIDForContext(ctx)
	team := &models.OrgTeam{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, org_id, slug, name, description, created_at
		 FROM org_teams
		 WHERE org_id = $1 AND slug = $2 AND tenant_id = $3`,
		orgID, slug, tenantID,
	).Scan(&team.ID, &team.OrgID, &team.Slug, &team.Name, &team.Description, &team.CreatedAt)
	if err != nil {
		return nil, err
	}
	return team, nil
}

func (p *PostgresDB) GetOrgTeamByID(ctx context.Context, teamID int64) (*models.OrgTeam, error) {
	tenantID := tenantIDForContext(ctx)
	team := &models.OrgTeam{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, org_id, slug, name, description, created_at
		 FROM org_teams
		 WHERE id = $1 AND tenant_id = $2`,
		teamID, tenantID,
	).Scan(&team.ID, &team.OrgID, &team.Slug, &team.Name, &team.Description, &team.CreatedAt)
	if err != nil {
		return nil, err
	}
	return team, nil
}

func (p *PostgresDB) ListOrgTeams(ctx context.Context, orgID int64) ([]models.OrgTeam, error) {
	return p.ListOrgTeamsPage(ctx, orgID, 1<<30, 0)
}

func (p *PostgresDB) ListOrgTeamsPage(ctx context.Context, orgID int64, limit, offset int) ([]models.OrgTeam, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, org_id, slug, name, description, created_at
		 FROM org_teams
		 WHERE org_id = $1 AND tenant_id = $2
		 ORDER BY name ASC, id ASC
		 LIMIT $3 OFFSET $4`,
		orgID, tenantID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var teams []models.OrgTeam
	for rows.Next() {
		var team models.OrgTeam
		if err := rows.Scan(&team.ID, &team.OrgID, &team.Slug, &team.Name, &team.Description, &team.CreatedAt); err != nil {
			return nil, err
		}
		teams = append(teams, team)
	}
	return teams, rows.Err()
}

func (p *PostgresDB) DeleteOrgTeam(ctx context.Context, orgID, teamID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx, `DELETE FROM org_teams WHERE org_id = $1 AND id = $2 AND tenant_id = $3`, orgID, teamID, tenantID)
	return err
}

func (p *PostgresDB) AddOrgTeamMember(ctx context.Context, teamID, userID int64) error {
	tenantID := tenantIDForContext(ctx)
	result, err := p.db.ExecContext(ctx,
		`INSERT INTO org_team_members (team_id, user_id, tenant_id)
		 SELECT t.id, u.id, $3
		 FROM org_teams t
		 JOIN users u ON u.id = $2 AND u.tenant_id = $3
		 JOIN org_members om ON om.org_id = t.org_id AND om.user_id = u.id AND om.tenant_id = $3
		 WHERE t.id = $1 AND t.tenant_id = $3
		 ON CONFLICT (team_id, user_id) DO NOTHING`,
		teamID, userID, tenantID,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (p *PostgresDB) ListOrgTeamMembers(ctx context.Context, teamID int64) ([]models.OrgTeamMember, error) {
	return p.ListOrgTeamMembersPage(ctx, teamID, 1<<30, 0)
}

func (p *PostgresDB) ListOrgTeamMembersPage(ctx context.Context, teamID int64, limit, offset int) ([]models.OrgTeamMember, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT tm.team_id, tm.user_id, u.username, t.slug, t.name, t.org_id
		 FROM org_team_members tm
		 JOIN users u ON u.id = tm.user_id AND u.tenant_id = tm.tenant_id
		 JOIN org_teams t ON t.id = tm.team_id AND t.tenant_id = tm.tenant_id
		 WHERE tm.team_id = $1 AND tm.tenant_id = $2
		 ORDER BY u.username ASC
		 LIMIT $3 OFFSET $4`,
		teamID, tenantID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []models.OrgTeamMember
	for rows.Next() {
		var member models.OrgTeamMember
		if err := rows.Scan(&member.TeamID, &member.UserID, &member.Username, &member.TeamSlug, &member.TeamName, &member.OrgID); err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, rows.Err()
}

func (p *PostgresDB) RemoveOrgTeamMember(ctx context.Context, teamID, userID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx, `DELETE FROM org_team_members WHERE team_id = $1 AND user_id = $2 AND tenant_id = $3`, teamID, userID, tenantID)
	return err
}

func (p *PostgresDB) ListOrgRepositories(ctx context.Context, orgID int64) ([]models.Repository, error) {
	return p.ListOrgRepositoriesPage(ctx, orgID, 1<<30, 0)
}

func (p *PostgresDB) ListOrgRepositoriesPage(ctx context.Context, orgID int64, limit, offset int) ([]models.Repository, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at, o.name
		 FROM repositories r
		 JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		 WHERE r.owner_org_id = $1 AND r.tenant_id = $2
		 ORDER BY r.created_at DESC, r.id DESC
		 LIMIT $3 OFFSET $4`, orgID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var repos []models.Repository
	for rows.Next() {
		var r models.Repository
		if err := rows.Scan(&r.ID, &r.OwnerUserID, &r.OwnerOrgID, &r.ParentRepoID, &r.Name, &r.Description, &r.DefaultBranch, &r.IsPrivate, &r.StoragePath, &r.CreatedAt, &r.OwnerName); err != nil {
			return nil, err
		}
		repos = append(repos, r)
	}
	return repos, rows.Err()
}
