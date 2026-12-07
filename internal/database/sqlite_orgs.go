package database

import (
	"context"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Organizations ---

func (s *SQLiteDB) CreateOrg(ctx context.Context, o *models.Org) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO orgs (name, display_name) VALUES (?, ?)`,
		o.Name, o.DisplayName)
	if err != nil {
		return err
	}
	o.ID, _ = res.LastInsertId()
	return nil
}

func (s *SQLiteDB) GetOrg(ctx context.Context, name string) (*models.Org, error) {
	o := &models.Org{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, display_name FROM orgs WHERE name = ?`, name).
		Scan(&o.ID, &o.Name, &o.DisplayName)
	if err != nil {
		return nil, err
	}
	return o, nil
}

func (s *SQLiteDB) GetOrgByID(ctx context.Context, id int64) (*models.Org, error) {
	o := &models.Org{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, display_name FROM orgs WHERE id = ?`, id).
		Scan(&o.ID, &o.Name, &o.DisplayName)
	if err != nil {
		return nil, err
	}
	return o, nil
}

func (s *SQLiteDB) ListUserOrgs(ctx context.Context, userID int64) ([]models.Org, error) {
	return s.ListUserOrgsPage(ctx, userID, 1<<30, 0)
}

func (s *SQLiteDB) ListUserOrgsPage(ctx context.Context, userID int64, limit, offset int) ([]models.Org, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT o.id, o.name, o.display_name FROM orgs o
		 JOIN org_members om ON om.org_id = o.id
		 WHERE om.user_id = ?
		 ORDER BY o.name ASC
		 LIMIT ? OFFSET ?`, userID, limit, offset)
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

func (s *SQLiteDB) DeleteOrg(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM orgs WHERE id = ?`, id)
	return err
}

func (s *SQLiteDB) AddOrgMember(ctx context.Context, m *models.OrgMember) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO org_members (org_id, user_id, role) VALUES (?, ?, ?)`,
		m.OrgID, m.UserID, m.Role)
	return err
}

func (s *SQLiteDB) GetOrgMember(ctx context.Context, orgID, userID int64) (*models.OrgMember, error) {
	m := &models.OrgMember{}
	err := s.db.QueryRowContext(ctx,
		`SELECT org_id, user_id, role FROM org_members WHERE org_id = ? AND user_id = ?`, orgID, userID).
		Scan(&m.OrgID, &m.UserID, &m.Role)
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (s *SQLiteDB) ListOrgMembers(ctx context.Context, orgID int64) ([]models.OrgMember, error) {
	return s.ListOrgMembersPage(ctx, orgID, 1<<30, 0)
}

func (s *SQLiteDB) ListOrgMembersPage(ctx context.Context, orgID int64, limit, offset int) ([]models.OrgMember, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT om.org_id, om.user_id, u.username, om.role
		 FROM org_members om
		 JOIN users u ON u.id = om.user_id
		 WHERE om.org_id = ?
		 ORDER BY om.user_id
		 LIMIT ? OFFSET ?`, orgID, limit, offset)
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

func (s *SQLiteDB) RemoveOrgMember(ctx context.Context, orgID, userID int64) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM org_team_members
		 WHERE user_id = ?
		   AND team_id IN (SELECT id FROM org_teams WHERE org_id = ?)`,
		userID, orgID,
	); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM org_members WHERE org_id = ? AND user_id = ?`, orgID, userID)
	return err
}

func (s *SQLiteDB) CreateOrgTeam(ctx context.Context, team *models.OrgTeam) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO org_teams (org_id, slug, name, description) VALUES (?, ?, ?, ?)`,
		team.OrgID, team.Slug, team.Name, team.Description,
	)
	if err != nil {
		return err
	}
	team.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at FROM org_teams WHERE id = ?`,
		team.ID,
	).Scan(&team.CreatedAt)
}

func (s *SQLiteDB) GetOrgTeam(ctx context.Context, orgID int64, slug string) (*models.OrgTeam, error) {
	team := &models.OrgTeam{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, org_id, slug, name, description, created_at
		 FROM org_teams
		 WHERE org_id = ? AND slug = ?`,
		orgID, slug,
	).Scan(&team.ID, &team.OrgID, &team.Slug, &team.Name, &team.Description, &team.CreatedAt)
	if err != nil {
		return nil, err
	}
	return team, nil
}

func (s *SQLiteDB) GetOrgTeamByID(ctx context.Context, teamID int64) (*models.OrgTeam, error) {
	team := &models.OrgTeam{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, org_id, slug, name, description, created_at
		 FROM org_teams
		 WHERE id = ?`,
		teamID,
	).Scan(&team.ID, &team.OrgID, &team.Slug, &team.Name, &team.Description, &team.CreatedAt)
	if err != nil {
		return nil, err
	}
	return team, nil
}

func (s *SQLiteDB) ListOrgTeams(ctx context.Context, orgID int64) ([]models.OrgTeam, error) {
	return s.ListOrgTeamsPage(ctx, orgID, 1<<30, 0)
}

func (s *SQLiteDB) ListOrgTeamsPage(ctx context.Context, orgID int64, limit, offset int) ([]models.OrgTeam, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, org_id, slug, name, description, created_at
		 FROM org_teams
		 WHERE org_id = ?
		 ORDER BY name ASC, id ASC
		 LIMIT ? OFFSET ?`,
		orgID, limit, offset,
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

func (s *SQLiteDB) DeleteOrgTeam(ctx context.Context, orgID, teamID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM org_teams WHERE org_id = ? AND id = ?`, orgID, teamID)
	return err
}

func (s *SQLiteDB) AddOrgTeamMember(ctx context.Context, teamID, userID int64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO org_team_members (team_id, user_id) VALUES (?, ?)`,
		teamID, userID,
	)
	return err
}

func (s *SQLiteDB) ListOrgTeamMembers(ctx context.Context, teamID int64) ([]models.OrgTeamMember, error) {
	return s.ListOrgTeamMembersPage(ctx, teamID, 1<<30, 0)
}

func (s *SQLiteDB) ListOrgTeamMembersPage(ctx context.Context, teamID int64, limit, offset int) ([]models.OrgTeamMember, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT tm.team_id, tm.user_id, u.username, t.slug, t.name, t.org_id
		 FROM org_team_members tm
		 JOIN users u ON u.id = tm.user_id
		 JOIN org_teams t ON t.id = tm.team_id
		 WHERE tm.team_id = ?
		 ORDER BY u.username ASC
		 LIMIT ? OFFSET ?`,
		teamID, limit, offset,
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

func (s *SQLiteDB) RemoveOrgTeamMember(ctx context.Context, teamID, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM org_team_members WHERE team_id = ? AND user_id = ?`, teamID, userID)
	return err
}

func (s *SQLiteDB) ListOrgRepositories(ctx context.Context, orgID int64) ([]models.Repository, error) {
	return s.ListOrgRepositoriesPage(ctx, orgID, 1<<30, 0)
}

func (s *SQLiteDB) ListOrgRepositoriesPage(ctx context.Context, orgID int64, limit, offset int) ([]models.Repository, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.is_private, r.storage_path, r.created_at, o.name
		 FROM repositories r
		 JOIN orgs o ON o.id = r.owner_org_id
		 WHERE r.owner_org_id = ?
		 ORDER BY r.created_at DESC, r.id DESC
		 LIMIT ? OFFSET ?`, orgID, limit, offset)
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
