package service

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

func (c *graftOwnersConfig) resolveOwners(ctx context.Context, db database.OrgStore, repo *models.Repository, owners []ownerRef) (resolvedUsers []string, unresolvedTeams []string, err error) {
	userSet := make(map[string]struct{}, len(owners))
	teamSet := make(map[string]struct{})

	for _, owner := range owners {
		switch owner.kind {
		case ownerUser:
			userSet[owner.value] = struct{}{}
		case ownerTeam:
			members, resolved, resolveErr := c.resolveTeamMembers(ctx, db, repo, owner.value)
			if resolveErr != nil {
				return nil, nil, resolveErr
			}
			if !resolved || len(members) == 0 {
				teamSet[owner.value] = struct{}{}
				continue
			}
			for _, member := range members {
				userSet[member] = struct{}{}
			}
		}
	}

	resolvedUsers = make([]string, 0, len(userSet))
	for user := range userSet {
		resolvedUsers = append(resolvedUsers, user)
	}
	sort.Strings(resolvedUsers)

	unresolvedTeams = make([]string, 0, len(teamSet))
	for team := range teamSet {
		unresolvedTeams = append(unresolvedTeams, team)
	}
	sort.Strings(unresolvedTeams)

	return resolvedUsers, unresolvedTeams, nil
}

func (c *graftOwnersConfig) resolveTeamMembers(ctx context.Context, db database.OrgStore, repo *models.Repository, teamSlug string) ([]string, bool, error) {
	if members, ok := c.teams[teamSlug]; ok {
		out := make([]string, 0, len(members))
		seen := make(map[string]struct{}, len(members))
		for _, member := range members {
			normalized := normalizeOwnerName(member)
			if normalized == "" {
				continue
			}
			if _, exists := seen[normalized]; exists {
				continue
			}
			seen[normalized] = struct{}{}
			out = append(out, normalized)
		}
		sort.Strings(out)
		return out, true, nil
	}

	if db == nil || repo == nil || repo.OwnerOrgID == nil {
		return nil, false, nil
	}

	team, err := db.GetOrgTeam(ctx, *repo.OwnerOrgID, teamSlug)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}

	members, err := db.ListOrgTeamMembers(ctx, team.ID)
	if err != nil {
		return nil, false, err
	}
	out := make([]string, 0, len(members))
	seen := make(map[string]struct{}, len(members))
	for _, member := range members {
		normalized := normalizeOwnerName(member.Username)
		if normalized == "" {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	sort.Strings(out)
	return out, true, nil
}
