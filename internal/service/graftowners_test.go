package service

import (
	"context"
	"reflect"
	"testing"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

func TestParseGotOwnersResolvesTeamOwners(t *testing.T) {
	cfg, err := parseGraftOwners([]byte(`
# team definitions
team backend @alice @bob

# rules
func:ProcessOrder @team/backend
`))
	if err != nil {
		t.Fatal(err)
	}

	change := ownerEntityChange{
		Path:     "main.go",
		Key:      "decl:function_definition::ProcessOrder",
		Name:     "ProcessOrder",
		DeclKind: "function_definition",
	}

	owners := cfg.ownersForChange(change)
	users, unresolved, err := cfg.resolveOwners(context.Background(), nil, nil, owners)
	if err != nil {
		t.Fatal(err)
	}
	if len(unresolved) != 0 {
		t.Fatalf("expected no unresolved teams, got %v", unresolved)
	}

	wantUsers := []string{"alice", "bob"}
	if !reflect.DeepEqual(users, wantUsers) {
		t.Fatalf("unexpected users: got %v want %v", users, wantUsers)
	}
}

func TestParseGotOwnersFallsBackToOrgTeamOwners(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	db, err := database.OpenSQLite(tmpDir + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	owner := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	member := &models.User{Username: "bob", Email: "bob@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, member); err != nil {
		t.Fatal(err)
	}
	org := &models.Org{Name: "acme", DisplayName: "Acme"}
	if err := db.CreateOrg(ctx, org); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(ctx, &models.OrgMember{OrgID: org.ID, UserID: owner.ID, Role: "owner"}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(ctx, &models.OrgMember{OrgID: org.ID, UserID: member.ID, Role: "member"}); err != nil {
		t.Fatal(err)
	}
	team := &models.OrgTeam{OrgID: org.ID, Slug: "platform", Name: "Platform"}
	if err := db.CreateOrgTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgTeamMember(ctx, team.ID, member.ID); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "repo",
		DefaultBranch: "main",
		IsPrivate:     true,
		StoragePath:   tmpDir + "/repo",
	}
	if err := db.CreateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}

	cfg, err := parseGraftOwners([]byte("func:ProcessOrder @team/platform\n"))
	if err != nil {
		t.Fatal(err)
	}

	owners := cfg.ownersForChange(ownerEntityChange{
		Path:     "main.go",
		Key:      "decl:function_definition::ProcessOrder",
		Name:     "ProcessOrder",
		DeclKind: "function_definition",
	})
	users, unresolved, err := cfg.resolveOwners(ctx, db, repo, owners)
	if err != nil {
		t.Fatal(err)
	}
	if len(unresolved) != 0 {
		t.Fatalf("expected no unresolved teams, got %v", unresolved)
	}
	wantUsers := []string{"bob"}
	if !reflect.DeepEqual(users, wantUsers) {
		t.Fatalf("unexpected users: got %v want %v", users, wantUsers)
	}
}

func TestSelectorMatchesPathAndKinds(t *testing.T) {
	funcChange := ownerEntityChange{
		Path:     "pkg/order/main.go",
		Key:      "decl:function_definition::ProcessOrder",
		Name:     "ProcessOrder",
		DeclKind: "function_definition",
	}
	typeChange := ownerEntityChange{
		Path:     "pkg/order/types.go",
		Key:      "decl:type_definition::Order",
		Name:     "Order",
		DeclKind: "type_definition",
	}
	methodChange := ownerEntityChange{
		Path:     "pkg/order/service.go",
		Key:      "decl:method_definition:Service:Process",
		Name:     "Process",
		DeclKind: "method_definition",
		Receiver: "Service",
	}

	if !selectorMatches("pkg/order/*.go#func:Process*", funcChange) {
		t.Fatal("expected path-scoped func selector to match")
	}
	if selectorMatches("pkg/order/*.go#func:Process*", methodChange) {
		t.Fatal("did not expect method to match func selector")
	}
	if !selectorMatches("type:Ord*", typeChange) {
		t.Fatal("expected type selector to match")
	}
	if !selectorMatches("method:Service.Process", methodChange) {
		t.Fatal("expected method selector to match")
	}
}
