package eval

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func createGH3574Session(t *testing.T, store storage.ObjectStorageProvider, id string, promote bool) {
	t.Helper()
	ctx := pkgctx.NewSystemContext()
	if promote {
		ctx = pkgctx.WithPromoteOnCreate(ctx)
	}
	if err := store.Create(ctx, pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:           id,
		objects.FieldKeyKind:         objects.KindConvergenceSession,
		objects.FieldKeyTitle:        "GH-3574 eval matrix session " + id,
		objects.FieldKeyDescription:  "Session that zqk object get resolves and eval matrix must resolve too.",
		objects.FieldKeyCurrentPhase: "c1_scope",
		"outcome_character":          "pending",
	}); err != nil {
		t.Fatalf("create %s: %v", id, err)
	}
}

// TestEvalMatrix_ResolvesSessionsLikeObjectGet_GH3574 reproduces GH-3574: `zqk eval matrix --session-id` reported
// "object not found" for a session that `zqk object get` shows, because the read-only lookup only checked
// plain .zqk/process YAML and missed the draft plane and CAS-backed objects.
func TestEvalMatrix_ResolvesSessionsLikeObjectGet_GH3574(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	root := proj.Root
	t.Setenv(zqkenv.ProjectRoot().Name(), root)

	const draftID, casID = "CVS-GH3574-DRAFT", "CVS-GH3574-CAS"
	createGH3574Session(t, proj.FileStorage, draftID, false)
	createGH3574Session(t, proj.FileStorage, casID, true)
	if !storage.ObjectDraftPlaneExists(root, objects.KindConvergenceSession, draftID) {
		t.Fatalf("precondition: %s should live on the draft plane", draftID)
	}
	if !storage.CasBackedObjectID(root, objects.KindConvergenceSession, casID) {
		t.Fatalf("precondition: %s should be CAS-backed", casID)
	}

	failingProvider := newCmdWithStorage(&stubEvalStorage{objs: map[string]map[string]any{}})
	for _, id := range []string{draftID, casID} {
		if !sessionExistsReadOnlyOnDisk(root, id) {
			t.Errorf("read-only lookup missed %s, which object get resolves", id)
		}
		if err := validateMatrixSessionExists(&cobra.Command{Use: "matrix"}, root, id); err != nil {
			t.Errorf("validateMatrixSessionExists(%s) without storage: %v", id, err)
		}
		if err := validateMatrixSessionExists(failingProvider, root, id); err != nil {
			t.Errorf("validateMatrixSessionExists(%s) with a provider that misses it: %v", id, err)
		}
	}

	err := validateMatrixSessionExists(failingProvider, root, "CVS-GH3574-NOPE")
	if err == nil || !strings.Contains(err.Error(), "object not found") {
		t.Fatalf("unknown session must fail closed with object not found, got %v", err)
	}
}

func TestEvalGH3574TouchedFiles_ASTAuditorZeroViolations(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"eval.go", "eval_matrix_gh3574_test.go"} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", file, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
