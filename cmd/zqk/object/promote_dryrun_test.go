package object

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestFormatPromoteDryRunText_SummaryAndBlockers(t *testing.T) {
	t.Parallel()

	report := PromoteDryRunReport{
		DryRun:                  true,
		Cascade:                 true,
		TargetStatus:            "planned",
		OrderedIDs:              []string{"BLI-001", "BLI-002", "PRI-001"},
		CyclesBroken:            []string{"BLI-001"},
		AffectedDependents:      []string{"EPIC-001", "PRI-001"},
		TotalObjects:            3,
		ReadyCount:              1,
		AlreadyAtTargetCount:    1,
		BlockedCount:            1,
		TotalAffectedDependents: 2,
		Steps: []PromoteDryRunStep{
			{
				Order:           1,
				ID:              "BLI-001",
				Kind:            "backlog_item",
				CurrentStatus:   "originated",
				NextStatus:      "planned",
				PlannedHops:     []string{"planned"},
				Action:          promoteDryRunActionPromote,
				Dependents:      []string{"PRI-001"},
				DependentsCount: 1,
			},
			{
				Order:           2,
				ID:              "BLI-002",
				Kind:            "backlog_item",
				CurrentStatus:   "planned",
				NextStatus:      "planned",
				Action:          promoteDryRunActionAlreadyAtTarget,
				DependentsCount: 0,
			},
			{
				Order:           3,
				ID:              "PRI-001",
				Kind:            "priority_plan",
				CurrentStatus:   "grooming",
				Action:          promoteDryRunActionBlocked,
				Blockers:        []string{"in_progress: missing required field milestone_ref"},
				FixHints:        []string{"populate required field 'milestone_ref' via 'zqk object update PRI-001 --set milestone_ref=<value>'"},
				Dependents:      []string{"EPIC-001"},
				DependentsCount: 1,
			},
		},
	}

	txt := formatPromoteDryRunText(report)
	assert.Contains(t, txt, "Promote Dry-Run Preview (no storage mutations)")
	assert.Contains(t, txt, "Target status: planned")
	assert.Contains(t, txt, "Cascade: enabled (family draft dependencies expanded)")
	assert.Contains(t, txt, "Topological order: BLI-001 -> BLI-002 -> PRI-001")
	assert.Contains(t, txt, "Cycle guard: broke cycle(s) via ontological rank at BLI-001")
	assert.Contains(t, txt, "Summary: total=3 ready=1 already_at_target=1 blocked=1 affected_dependents=2")
	assert.Contains(t, txt, "Blast radius dependents: EPIC-001, PRI-001")
	assert.Contains(t, txt, "1. [READY] BLI-001 (backlog_item): originated -> planned (dependents: 1)")
	assert.Contains(t, txt, "2. [NOOP]  BLI-002 (backlog_item): already 'planned' (dependents: 0)")
	assert.Contains(t, txt, "3. [BLOCKED] PRI-001 (priority_plan): stuck at 'grooming' (dependents: 1)")
	assert.Contains(t, txt, "in_progress: missing required field milestone_ref")
	assert.Contains(t, txt, "fix: populate required field 'milestone_ref'")
}

func TestNewPromoteCmd_HasDryRunFlag(t *testing.T) {
	t.Parallel()
	cmd := NewPromoteCmd()
	f := cmd.Flags().Lookup("dry-run")
	require.NotNil(t, f, "expected --dry-run flag on object promote command")
	assert.Equal(t, "false", f.DefValue)
}

func TestPromoteDryRun_FamilyTopologicalOrderBlastRadiusAndZeroMutation(t *testing.T) {
	_ = SetupTestEnvironment(t)

	ctx := context.Background()
	cmd := NewPromoteCmd()
	require.NoError(t, cmd.Flags().Set("dry-run", "true"))
	require.NoError(t, cmd.Flags().Set("family", "true"))
	require.NoError(t, cmd.Flags().Set("format", "json"))
	var outBuf bytes.Buffer
	ctx = pkgctx.WithCommandOutputWriter(ctx, &outBuf)
	cmd.SetOut(&outBuf)
	cmd.SetContext(ctx)

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	secCtx := proc.SecurityContext()

	criID := "CRI-DR-FAM-001"
	reqID := "REQ-DR-FAM-001"
	bliID := "BLI-DR-FAM-001"

	seedObjs := []map[string]any{
		{
			objects.FieldKeyID:          criID,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       "Dry-run Family Criteria",
			objects.FieldKeyStatus:      "conceptual",
			objects.FieldKeyCategory:    "acceptance",
			objects.FieldKeyDescription: "Acceptance criterion for topological dry-run blast-radius proof.",
		},
		{
			objects.FieldKeyID:           reqID,
			objects.FieldKeyKind:         objects.KindRequirement,
			objects.FieldKeyTitle:        "Dry-run Family Requirement",
			objects.FieldKeyStatus:       "conceptual",
			objects.FieldKeyDescription:  "Requirement referencing draft criterion for dry-run preview.",
			objects.FieldKeyPriority:     "p1",
			objects.FieldKeyCriteriaRefs: []string{criID},
		},
		{
			objects.FieldKeyID:              bliID,
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Dry-run Family Backlog Item",
			objects.FieldKeyDescription:     "Backlog item referencing draft requirement and criterion.",
			objects.FieldKeyStatus:          "conceptual",
			objects.FieldKeyRequirementRefs: []string{reqID},
			objects.FieldKeyCriteriaRefs:    []string{criID},
		},
	}
	for _, obj := range seedObjs {
		require.NoError(t, proc.Storage().Create(ctx, secCtx, obj))
	}

	// Start from leaf BLI with --family --dry-run -f json; must expand to CRI -> REQ -> BLI.
	require.NoError(t, promoteObjectIDs(cmd, proc, []string{bliID}))

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &report), "raw output: %s", outBuf.String())

	assert.True(t, report.DryRun)
	assert.True(t, report.Cascade)
	assert.Equal(t, []string{criID, reqID, bliID}, report.OrderedIDs)
	assert.Equal(t, 3, report.TotalObjects)
	assert.Equal(t, 3, report.ReadyCount)
	assert.Equal(t, 0, report.BlockedCount)
	require.Len(t, report.Steps, 3)

	assert.Equal(t, criID, report.Steps[0].ID)
	assert.Equal(t, "conceptual", report.Steps[0].CurrentStatus)
	assert.Equal(t, "originated", report.Steps[0].NextStatus)
	assert.Equal(t, []string{"originated"}, report.Steps[0].PlannedHops)
	assert.Equal(t, promoteDryRunActionPromote, report.Steps[0].Action)

	assert.Equal(t, reqID, report.Steps[1].ID)
	assert.Equal(t, "originated", report.Steps[1].NextStatus)

	assert.Equal(t, bliID, report.Steps[2].ID)
	assert.Equal(t, "originated", report.Steps[2].NextStatus)

	// Zero-mutation proof: all 3 objects must remain untouched on the draft plane.
	for _, id := range []string{criID, reqID, bliID} {
		obj, readErr := proc.Storage().Read(ctx, secCtx, id)
		require.NoError(t, readErr)
		assert.Equal(t, "conceptual", obj[objects.FieldKeyStatus], "dry-run must not mutate %s", id)
		assert.True(t, storage.IsDraftPlaneOnly(proc.ProjectRoot(), "", id), "dry-run must keep %s on draft plane", id)
	}
}

func TestPromoteDryRun_MissingIDAndBlockedPreconditionsShowFixHints(t *testing.T) {
	_ = SetupTestEnvironment(t)

	ctx := context.Background()
	cmd := NewPromoteCmd()
	require.NoError(t, cmd.Flags().Set("dry-run", "true"))
	require.NoError(t, cmd.Flags().Set("format", "json"))
	var outBuf bytes.Buffer
	ctx = pkgctx.WithCommandOutputWriter(ctx, &outBuf)
	cmd.SetOut(&outBuf)
	cmd.SetContext(ctx)

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	secCtx := proc.SecurityContext()

	// Create a draft criterion + draft requirement referencing it; promoting ONLY the requirement
	// (without --family) must be blocked by cross-plane membrane validation with a --family fix hint.
	draftCriID := "CRI-DR-BLK-001"
	blockedReqID := "REQ-DR-BLK-001"
	missingID := "BLI-DR-MISSING-999"
	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          draftCriID,
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyTitle:       "Unpromoted Draft Criterion",
		objects.FieldKeyStatus:      "conceptual",
		objects.FieldKeyCategory:    "acceptance",
		objects.FieldKeyDescription: "Draft criterion intentionally omitted from promote args.",
	}))
	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           blockedReqID,
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyTitle:        "Blocked Requirement",
		objects.FieldKeyStatus:       "conceptual",
		objects.FieldKeyDescription:  "Requirement referencing unpromoted draft criterion.",
		objects.FieldKeyPriority:     "p1",
		objects.FieldKeyCriteriaRefs: []string{draftCriID},
	}))

	require.NoError(t, promoteObjectIDs(cmd, proc, []string{blockedReqID, missingID}))

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &report), "raw output: %s", outBuf.String())

	assert.True(t, report.DryRun)
	assert.Equal(t, 2, report.TotalObjects)
	assert.Equal(t, 2, report.BlockedCount)
	require.Len(t, report.Steps, 2)

	for _, step := range report.Steps {
		assert.Equal(t, promoteDryRunActionBlocked, step.Action)
		assert.NotEmpty(t, step.Blockers, "expected blockers for %s", step.ID)
		assert.NotEmpty(t, step.FixHints, "expected actionable fix hints for %s", step.ID)
	}

	// Verify text format renders fix: lines and YAML format marshals cleanly.
	require.NoError(t, cmd.Flags().Set("format", "text"))
	outBuf.Reset()
	require.NoError(t, promoteObjectIDs(cmd, proc, []string{blockedReqID, missingID}))
	assert.Contains(t, outBuf.String(), "fix:")
	assert.Contains(t, outBuf.String(), "Topological order:")

	require.NoError(t, cmd.Flags().Set("format", "yaml"))
	outBuf.Reset()
	require.NoError(t, promoteObjectIDs(cmd, proc, []string{missingID}))
	assert.Contains(t, outBuf.String(), "dry_run: true")
	assert.Contains(t, outBuf.String(), "fix_hints:")

	// Confirm zero mutation on the blocked requirement.
	obj, readErr := proc.Storage().Read(ctx, secCtx, blockedReqID)
	require.NoError(t, readErr)
	assert.Equal(t, "conceptual", obj[objects.FieldKeyStatus])
}

func TestPromoteDryRun_CycleGuardReportsBrokenCycles(t *testing.T) {
	_ = SetupTestEnvironment(t)

	ctx := context.Background()
	cmd := NewPromoteCmd()
	require.NoError(t, cmd.Flags().Set("dry-run", "true"))
	require.NoError(t, cmd.Flags().Set("format", "json"))
	var outBuf bytes.Buffer
	ctx = pkgctx.WithCommandOutputWriter(ctx, &outBuf)
	cmd.SetOut(&outBuf)
	cmd.SetContext(ctx)

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	secCtx := proc.SecurityContext()

	criID := "CRI-DR-CYC-001"
	reqID := "REQ-DR-CYC-001"
	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:                criID,
		objects.FieldKeyKind:              objects.KindCriteria,
		objects.FieldKeyTitle:             "Cycle Dry-Run Criteria",
		objects.FieldKeyStatus:            "conceptual",
		objects.FieldKeyCategory:          "acceptance",
		objects.FieldKeyDescription:       "Criteria participating in mutual reference cycle.",
		objects.FieldKeyRelatedObjectRefs: []string{reqID},
	}))
	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           reqID,
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyTitle:        "Cycle Dry-Run Requirement",
		objects.FieldKeyStatus:       "conceptual",
		objects.FieldKeyDescription:  "Requirement participating in mutual reference cycle.",
		objects.FieldKeyPriority:     "p1",
		objects.FieldKeyCriteriaRefs: []string{criID},
	}))

	require.NoError(t, promoteObjectIDs(cmd, proc, []string{reqID, criID}))

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &report), "raw output: %s", outBuf.String())

	assert.Equal(t, []string{criID, reqID}, report.OrderedIDs)
	assert.Equal(t, []string{criID}, report.CyclesBroken)

	// Zero mutation proof on cycled objects.
	for _, id := range []string{criID, reqID} {
		obj, readErr := proc.Storage().Read(ctx, secCtx, id)
		require.NoError(t, readErr)
		assert.Equal(t, "conceptual", obj[objects.FieldKeyStatus])
	}
}

func TestBuildPromoteFixHints_AllBranches(t *testing.T) {
	t.Parallel()

	hints := buildPromoteFixHints("REQ-100", objects.KindRequirement, "originated",
		[]string{
			"complete: qa_success verification failed: missing test",
			"originated: cross-plane reference prohibited",
			"planned: object not found",
			"active: missing required field priority",
		},
		[]validation.ValidationError{
			{Field: "criteria_refs", Rule: "required", Message: "criteria_refs is required"},
			{Field: "description", Rule: "min_length", Message: "too short"},
			{Field: "goal_refs", Rule: "membrane_check", Message: "references draft object"},
		},
	)
	joined := strings.Join(hints, "\n")
	assert.Contains(t, joined, `populate required field "criteria_refs"`)
	assert.Contains(t, joined, `update field "description"`)
	assert.Contains(t, joined, "--family")
	assert.Contains(t, joined, "qa verify REQ-100")
	assert.Contains(t, joined, "object list")

	fallback := buildPromoteFixHints("BLI-200", objects.KindBacklogItem, "planned", []string{"custom blocker"}, nil)
	require.Len(t, fallback, 1)
	assert.Contains(t, fallback[0], "object requirements BLI-200")
}

func TestPromoteErgonomics_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	files := []string{
		filepath.Join(repoRoot, "cmd", "zqk", "object", "promote_dryrun.go"),
		filepath.Join(repoRoot, "cmd", "zqk", "object", "promote_topo.go"),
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
