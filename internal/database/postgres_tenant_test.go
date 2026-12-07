package database

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

type tenantExecCall struct {
	query string
	args  []any
}

type fakeTenantExecer struct {
	err   error
	calls []tenantExecCall
}

func (f *fakeTenantExecer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.calls = append(f.calls, tenantExecCall{
		query: query,
		args:  append([]any(nil), args...),
	})
	if f.err != nil {
		return nil, f.err
	}
	return fakeSQLResult{}, nil
}

type fakeSQLResult struct{}

func (fakeSQLResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeSQLResult) RowsAffected() (int64, error) { return 0, nil }

func TestSetPostgresTenantContextNoTenantInContext(t *testing.T) {
	execer := &fakeTenantExecer{}
	if err := setPostgresTenantContext(context.Background(), execer); err != nil {
		t.Fatalf("setPostgresTenantContext() error = %v, want nil", err)
	}
	if len(execer.calls) != 0 {
		t.Fatalf("ExecContext calls = %d, want 0", len(execer.calls))
	}
}

func TestSetPostgresTenantContextSetsAppTenantID(t *testing.T) {
	execer := &fakeTenantExecer{}
	ctx := WithTenantID(context.Background(), "tenant-42")
	if err := setPostgresTenantContext(ctx, execer); err != nil {
		t.Fatalf("setPostgresTenantContext() error = %v, want nil", err)
	}
	if len(execer.calls) != 2 {
		t.Fatalf("ExecContext calls = %d, want 2", len(execer.calls))
	}
	tenantCall := execer.calls[0]
	if tenantCall.query != `SELECT set_config('app.tenant_id', $1, true)` {
		t.Fatalf("tenant query = %q, want set_config query", tenantCall.query)
	}
	if len(tenantCall.args) != 1 {
		t.Fatalf("tenant args len = %d, want 1", len(tenantCall.args))
	}
	if got, ok := tenantCall.args[0].(string); !ok || got != "tenant-42" {
		t.Fatalf("tenant arg[0] = %#v, want %q", tenantCall.args[0], "tenant-42")
	}

	rlsCall := execer.calls[1]
	if rlsCall.query != `SELECT set_config('app.tenant_rls_enabled', 'on', true)` {
		t.Fatalf("rls query = %q, want RLS flag query", rlsCall.query)
	}
	if len(rlsCall.args) != 0 {
		t.Fatalf("rls args len = %d, want 0", len(rlsCall.args))
	}
}

func TestSetPostgresTenantContextReturnsExecError(t *testing.T) {
	execer := &fakeTenantExecer{err: errors.New("boom")}
	ctx := WithTenantID(context.Background(), "tenant-42")
	err := setPostgresTenantContext(ctx, execer)
	if err == nil {
		t.Fatal("setPostgresTenantContext() error = nil, want error")
	}
	if got := err.Error(); got != "set postgres tenant context: boom" {
		t.Fatalf("error = %q, want %q", got, "set postgres tenant context: boom")
	}
}

func TestRepairLegacyTenancyColumnsExecutesExpectedStatements(t *testing.T) {
	execer := &fakeTenantExecer{}
	if err := repairLegacyTenancyColumns(context.Background(), execer); err != nil {
		t.Fatalf("repairLegacyTenancyColumns() error = %v, want nil", err)
	}
	if len(execer.calls) == 0 {
		t.Fatal("repairLegacyTenancyColumns() executed no statements")
	}

	wantFragments := []string{
		`ALTER TABLE org_members ADD COLUMN IF NOT EXISTS tenant_id`,
		`ALTER TABLE collaborators ADD COLUMN IF NOT EXISTS tenant_id`,
		`ALTER TABLE repo_stars ADD COLUMN IF NOT EXISTS tenant_id`,
		`ALTER TABLE notifications ADD COLUMN IF NOT EXISTS tenant_id`,
		`CREATE INDEX IF NOT EXISTS idx_repo_stars_tenant_repo`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_tenant_user_unread`,
		`CREATE OR REPLACE FUNCTION orchard_tenant_rls_match`,
	}
	for _, fragment := range wantFragments {
		found := false
		for _, call := range execer.calls {
			if strings.Contains(call.query, fragment) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected executed statements to contain %q", fragment)
		}
	}
}
