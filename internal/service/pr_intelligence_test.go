package service

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/models"
	"m31labs.dev/canopy/pkg/xref"
)

func TestPRIntelligence(t *testing.T) {
	ctx, svc, store, repo := setupPRMergeTestService(t)
	browse := NewBrowseService(svc.repoSvc)
	svc.SetCodeIntelService(NewCodeIntelService(svc.db, svc.repoSvc, browse))

	var chain strings.Builder
	chain.WriteString("package sample\nfunc Caller01() int { return Apply(1) }\n")
	for i := 2; i <= 12; i++ {
		fmt.Fprintf(&chain, "func Caller%02d() int { return Caller%02d() }\n", i, i-1)
	}
	const original = `package auth
func CheckToken(token string) bool {
	normalizedToken := normalizeAuthorizationHeader(token)
	accountIdentity := lookupAccountIdentity(normalizedToken)
	validSignature := verifyCryptographicSignature(normalizedToken, accountIdentity)
	return validSignature && accountIdentity.isActive()
}
`
	baseFiles := map[string]string{
		"sample/apply.go":   "package sample\nfunc Apply(n int) int { if n > 1 { return Apply(n-1) }; return n }\n",
		"sample/callers.go": chain.String(),
		"sample/old.go":     "package sample\nfunc Relocate(value int) int { return value * 2 }\nfunc PureMove() string { return \"transferred\" }\n",
		"sample/types.go":   "package sample\ntype (\nKept = string\nObsolete struct { LegacyValue string }\n)\n",
		"auth/verify.go":    original,
	}
	base := writeCodeIntelIncrementalCommit(t, store, baseFiles, nil, "base", 1702200000)

	headFiles := cloneCodeIntelIncrementalFiles(baseFiles)
	headFiles["sample/apply.go"] = "package sample\nfunc Apply(n, scale int) int { if n > 1 { return Apply(n-1, scale) }; return n * scale }\n"
	headFiles["sample/callers.go"] = strings.Replace(chain.String(), "Apply(1)", "Apply(1, 2)", 1)
	delete(headFiles, "sample/old.go")
	headFiles["sample/new.go"] = "package sample\nfunc Relocate(value int) int { return value * 3 }\nfunc PureMove() string { return \"transferred\" }\n"
	headFiles["sample/types.go"] = "package sample\ntype (\nKept = string\nReplacement struct { NewValue float64 }\n)\n"
	headFiles["auth/copy.go"] = strings.Replace(original, "CheckToken", "CheckCredential", 1)
	headFiles["web/script.ts"] = "export function RenderStatus() { return 'ready'; }\n"
	head := writeCodeIntelIncrementalCommit(t, store, headFiles, []object.Hash{base}, "head", 1702200001)

	targetFiles := cloneCodeIntelIncrementalFiles(baseFiles)
	targetFiles["sample/target.go"] = "package sample\nfunc TargetOnly() {}\n"
	target := writeCodeIntelIncrementalCommit(t, store, targetFiles, []object.Hash{base}, "target", 1702200002)
	for name, hash := range map[string]object.Hash{"heads/main": target, "heads/feature": head} {
		if err := store.Refs.Set(name, hash); err != nil {
			t.Fatal(err)
		}
	}

	pr, err := svc.Create(ctx, repo.ID, *repo.OwnerUserID, "PR intelligence", "", "feature", "main", false)
	if err != nil {
		t.Fatal(err)
	}
	report, err := svc.AnalyzePRIntelligence(ctx, "alice", "repo", pr.Number)
	if err != nil {
		t.Fatal(err)
	}
	if report.Base != string(base) || report.Head != string(head) || report.Number != pr.Number || len(report.Changes) != 8 {
		t.Fatalf("unexpected report: %+v", report)
	}
	changes := make(map[string]PREntityChange)
	for _, change := range report.Changes {
		if change.After != nil {
			changes[change.After.Name] = change
		} else {
			changes[change.Before.Name] = change
		}
	}
	if change := changes["Apply"]; change.Type != "modified" || !change.SignatureChanged ||
		change.BlastRadius == nil || change.BlastRadius.Risk != "high" || change.BlastRadius.CallerCount != 12 ||
		!slices.ContainsFunc(change.BlastRadius.Callers, func(def xref.Definition) bool { return def.Name == "Caller12" }) {
		t.Fatalf("missing transitive blast radius: %+v", change)
	}
	if change := changes["Apply"]; slices.ContainsFunc(change.Duplicates, func(duplicate PRSemanticDuplicate) bool {
		return duplicate.Path == "sample/apply.go" && duplicate.Name == "Apply"
	}) {
		t.Fatalf("included self match: %+v", change.Duplicates)
	}
	if change := changes["Relocate"]; change.Type != "moved" || !change.MoveAndEdit ||
		change.Before.Path != "sample/old.go" || change.After.Path != "sample/new.go" {
		t.Fatalf("missing move and edit: %+v", change)
	}
	if change := changes["PureMove"]; change.Type != "moved" || change.MoveAndEdit {
		t.Fatalf("expected unchanged move: %+v", change)
	}
	if changes["Obsolete"].Type != "deleted" || changes["Replacement"].Type != "added" {
		t.Fatalf("missing type changes: %+v", changes)
	}
	if changes["RenderStatus"].Type != "added" {
		t.Fatalf("missing exported function: %+v", changes)
	}
	if !slices.ContainsFunc(changes["CheckCredential"].Duplicates, func(duplicate PRSemanticDuplicate) bool {
		return duplicate.Path == "auth/verify.go" && duplicate.Name == "CheckToken" && duplicate.Similarity >= 0.85
	}) {
		t.Fatalf("missing semantic duplicate: %+v", changes["CheckCredential"])
	}
	for _, text := range []string{"Moved and edited Relocate", "Potential semantic duplicate of auth/verify.go:CheckToken", "High blast-radius change: 12 downstream callers"} {
		if !slices.ContainsFunc(report.Highlights, func(highlight string) bool { return strings.Contains(highlight, text) }) {
			t.Fatalf("missing %q in %+v", text, report.Highlights)
		}
	}

	pr.State = models.PullRequestStateMerged
	pr.SourceCommit, pr.TargetCommit = string(head), string(target)
	if err := svc.db.UpdatePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Delete("heads/feature"); err != nil {
		t.Fatal(err)
	}
	repeated, err := svc.AnalyzePRIntelligence(ctx, "alice", "repo", pr.Number)
	if err != nil || !reflect.DeepEqual(report, repeated) {
		t.Fatalf("recorded PR commits returned a different report: %+v, %v", repeated, err)
	}
}

func TestPRIntelligenceMissingPR(t *testing.T) {
	ctx, svc, _, _ := setupPRMergeTestService(t)
	if _, err := svc.AnalyzePRIntelligence(ctx, "alice", "repo", 999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing PR error = %v", err)
	}
}
