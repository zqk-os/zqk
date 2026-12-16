package object

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func seedCompleteRequirementForDemoteTest(t *testing.T, provider storage.ObjectStorageProvider, reqID string) {
	t.Helper()
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	goalID := "GOAL-TERM-" + reqID
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            goalID,
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Terminal Demote Test Goal",
		objects.FieldKeyDescription:   "Goal anchoring terminal demote CLI regression test.",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTarget:        "100",
		objects.FieldKeyMetric:        "percent",
	}, objects.ObjectStatusActive)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            reqID,
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Terminal Demote Test Requirement",
		objects.FieldKeyDescription:   "Requirement seeded at terminal complete status to test audited demotion.",
		objects.FieldKeyStatus:        objects.ObjectStatusComplete,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyGoalRefs:      []any{goalID},
	}, objects.ObjectStatusComplete)
}

func TestObjectDemoteTerminal_RequiresReasonAndRecoversWithAudit(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	reqID := "REQ-2996-TERM-001"
	seedCompleteRequirementForDemoteTest(t, provider, reqID)

	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Demote out of terminal complete WITHOUT --reason must fail closed with actionable error.
	outNoReason, errNoReason := executeObjectCommand(t, tempDir, provider, "demote", reqID, "--to", objects.ObjectStatusActive)
	if errNoReason == nil {
		t.Fatalf("expected terminal demote without --reason to fail, got success: %s", outNoReason)
	}
	errMsg := errNoReason.Error() + "\n" + outNoReason
	if !strings.Contains(errMsg, "--reason") || !strings.Contains(errMsg, "active") {
		t.Errorf("expected actionable error mentioning --reason and valid target 'active', got: %s", errMsg)
	}
	obj, err := provider.Read(ctx, secCtx, reqID)
	require.NoError(t, err)
	require.Equal(t, objects.ObjectStatusComplete, objects.GetString(obj, objects.FieldKeyStatus), "failed terminal demote must not mutate status")

	// 2. Dry-run WITH --reason must preview complete -> active without mutating storage.
	reasonText := "Reopening requirement: linked test cases were still originated (GH-2996)"
	outDry, errDry := executeObjectCommand(t, tempDir, provider, "demote", reqID, "--to", objects.ObjectStatusActive, "--reason", reasonText, "--dry-run")
	require.NoError(t, errDry, "dry-run output: %s", outDry)
	require.Contains(t, outDry, "Demote Dry-Run Preview")
	require.Contains(t, outDry, "complete -> active")
	obj, err = provider.Read(ctx, secCtx, reqID)
	require.NoError(t, err)
	require.Equal(t, objects.ObjectStatusComplete, objects.GetString(obj, objects.FieldKeyStatus), "dry-run must not mutate storage")

	// 3. Audited terminal demote WITH --to active --reason must succeed and report the reason.
	outOK, errOK := executeObjectCommand(t, tempDir, provider, "demote", reqID, "--to", objects.ObjectStatusActive, "--reason", reasonText)
	require.NoError(t, errOK, "audited terminal demote failed: %s", outOK)
	require.Contains(t, outOK, "complete")
	require.Contains(t, outOK, "active")
	require.Contains(t, outOK, reasonText)

	obj, err = provider.Read(ctx, secCtx, reqID)
	require.NoError(t, err)
	require.Equal(t, objects.ObjectStatusActive, objects.GetString(obj, objects.FieldKeyStatus))
}

func TestObjectDemoteTerminal_RejectsInvalidTargetsAndPromoteToSuggestsAuditedDemote(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	reqID := "REQ-2996-TERM-002"
	seedCompleteRequirementForDemoteTest(t, provider, reqID)

	// 1. Invalid target (e.g. archived or bogus status) from terminal complete must fail closed.
	outBadTarget, errBadTarget := executeObjectCommand(t, tempDir, provider, "demote", reqID, "--to", objects.ObjectStatusArchived, "--reason", "invalid target test")
	if errBadTarget == nil {
		t.Fatalf("expected terminal demote to archived to fail, got success: %s", outBadTarget)
	}
	badMsg := errBadTarget.Error() + "\n" + outBadTarget
	require.Contains(t, badMsg, "invalid demote target")
	require.Contains(t, badMsg, "active")

	// 2. Missing --to when demoting out of terminal complete with --reason must fail closed.
	outNoTo, errNoTo := executeObjectCommand(t, tempDir, provider, "demote", reqID, "--reason", "missing target test")
	if errNoTo == nil {
		t.Fatalf("expected terminal demote without --to to fail, got success: %s", outNoTo)
	}
	noToMsg := errNoTo.Error() + "\n" + outNoTo
	require.Contains(t, noToMsg, "--to")
	require.Contains(t, noToMsg, "active")

	// 3. `promote --to active` on terminal complete must fail closed and suggest audited `demote --to active --reason`.
	outProm, errProm := executeObjectCommand(t, tempDir, provider, "promote", reqID, "--to", objects.ObjectStatusActive)
	if errProm == nil {
		t.Fatalf("expected promote --to active from terminal complete to fail, got success: %s", outProm)
	}
	promMsg := errProm.Error() + "\n" + outProm
	require.Contains(t, promMsg, "demote")
	require.Contains(t, promMsg, "--to active")
	require.Contains(t, promMsg, "--reason")
}

func TestObjectDemoteTerminal_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	files := []string{
		filepath.Join(repoRoot, "cmd", "zqk", "object", "demote.go"),
		filepath.Join(repoRoot, "cmd", "zqk", "object", "demote_dryrun.go"),
		filepath.Join(repoRoot, "pkg", "objects", "lifecycle_promote.go"),
		filepath.Join(repoRoot, "pkg", "cli", "bldr_cli_cmd_v1", "object_demote_command_builder.go"),
		filepath.Join(repoRoot, "pkg", "cli", "bldr_cli_cmd_v1", "object_promote_command_builder.go"),
	}

	auditor := qa.NewASTAuditor()
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		require.NoError(t, err, "AuditFile(%s)", f)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", f, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
