package object

import (
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestNewDemoteCmd_HasToAndDryRunFlags(t *testing.T) {
	t.Parallel()
	cmd := NewDemoteCmd()
	if f := cmd.Flags().Lookup(demoteFlagTo); f == nil {
		t.Fatalf("expected --%s flag on object demote command", demoteFlagTo)
	}
	if f := cmd.Flags().Lookup(demoteFlagDryRun); f == nil {
		t.Fatalf("expected --%s flag on object demote command", demoteFlagDryRun)
	} else if f.DefValue != "false" {
		t.Fatalf("expected --%s default 'false', got %q", demoteFlagDryRun, f.DefValue)
	}
}

func setupImplementedPersonaForDemoteTest(t *testing.T, testEnv *TestEnvironment, personaID string) {
	t.Helper()

	fieldRegistry := objects.GetGlobalFieldRegistry()
	if err := fieldRegistry.LoadFields(); err != nil {
		t.Fatalf("failed to load field registry: %v", err)
	}
	personaFields, err := fieldRegistry.GetFieldsForKind(objects.KindPersona)
	if err != nil {
		t.Fatalf("failed to get persona fields: %v", err)
	}

	fs, err := storage.NewFileObjectStorage(testEnv.GetTestRoot())
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, testEnv.GetTestRoot(), fs)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storage.WithCLIOperation(ctx)

	skillFields, err := fieldRegistry.GetFieldsForKind(objects.KindAgentSkill)
	if err != nil {
		t.Fatalf("failed to get agent_skill fields: %v", err)
	}
	skillID := "ASK-1571-TEST"
	skillObj := createTestObject(objects.KindAgentSkill, skillID, skillFields, 0)
	skillObj[objects.FieldKeyStatus] = objects.ObjectStatusApproved
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, skillObj, objects.ObjectStatusApproved)

	perObj := createTestObject(objects.KindPersona, personaID, personaFields, 0)
	perObj[objects.FieldKeyStatus] = objects.ObjectStatusImplemented
	perObj[objects.FieldKeyAgentSkillRefs] = []any{skillID}
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, perObj, objects.ObjectStatusImplemented)

	flushCtx, cancelFlush := storage.DurabilityFlushContext()
	defer cancelFlush()
	if err := fs.EnsureCLIObjectMutationVisible(flushCtx, []string{objects.KindAgentSkill, objects.KindPersona}); err != nil {
		t.Fatalf("ensure visible: %v", err)
	}
}

func readObjectStatusForDemoteTest(t *testing.T, testEnv *TestEnvironment, objectID string) string {
	t.Helper()
	fs, err := storage.NewFileObjectStorage(testEnv.GetTestRoot())
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, testEnv.GetTestRoot(), fs)
	got, err := fs.Read(storage.WithCLIOperation(pkgctx.NewSystemContext()), pkgctx.NewSystemSecurityContext(), objectID)
	if err != nil {
		t.Fatalf("read %s: %v", objectID, err)
	}
	st, _ := got[objects.FieldKeyStatus].(string)
	return st
}

func TestObjectDemotePersona_OneStepDefault(t *testing.T) {
	testEnv := SetupTestEnvironment(t)
	personaID := "PER-1571-STEP"
	setupImplementedPersonaForDemoteTest(t, testEnv, personaID)

	cmd := testEnv.CreateCLICommand("object", "demote", personaID, "--allow-degraded")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("demote persona failed: %v, output=%s", err, string(out))
	}
	if !strings.Contains(string(out), "implemented") || !strings.Contains(string(out), "approved") {
		t.Errorf("expected output to report implemented -> approved, got: %s", string(out))
	}
	if gotStatus := readObjectStatusForDemoteTest(t, testEnv, personaID); gotStatus != objects.ObjectStatusApproved {
		t.Fatalf("expected status %q after one-step demote, got %q", objects.ObjectStatusApproved, gotStatus)
	}
}

func TestObjectDemotePersona_ExplicitTargetAndDryRun(t *testing.T) {
	testEnv := SetupTestEnvironment(t)
	personaID := "PER-1571-TO"
	setupImplementedPersonaForDemoteTest(t, testEnv, personaID)

	// Dry-run with --to proposed must preview multi-hop path without mutating storage.
	dryCmd := testEnv.CreateCLICommand("object", "demote", personaID, "--to", objects.ObjectStatusProposed, "--dry-run", "--allow-degraded")
	dryOut, err := dryCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("demote --dry-run failed: %v, output=%s", err, string(dryOut))
	}
	dryStr := string(dryOut)
	if !strings.Contains(dryStr, "Demote Dry-Run Preview") || !strings.Contains(dryStr, "approved -> proposed") {
		t.Errorf("expected dry-run preview with approved -> proposed path, got: %s", dryStr)
	}
	if gotStatus := readObjectStatusForDemoteTest(t, testEnv, personaID); gotStatus != objects.ObjectStatusImplemented {
		t.Fatalf("dry-run must not mutate storage: expected %q, got %q", objects.ObjectStatusImplemented, gotStatus)
	}

	// Execute --to proposed.
	execCmd := testEnv.CreateCLICommand("object", "demote", personaID, "--to", objects.ObjectStatusProposed, "--allow-degraded")
	execOut, err := execCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("demote --to proposed failed: %v, output=%s", err, string(execOut))
	}
	if gotStatus := readObjectStatusForDemoteTest(t, testEnv, personaID); gotStatus != objects.ObjectStatusProposed {
		t.Fatalf("expected status %q after --to proposed, got %q", objects.ObjectStatusProposed, gotStatus)
	}
}

func TestObjectDemotePersona_InvalidTargetError(t *testing.T) {
	testEnv := SetupTestEnvironment(t)
	personaID := "PER-1571-NEG"
	setupImplementedPersonaForDemoteTest(t, testEnv, personaID)

	cmd := testEnv.CreateCLICommand("object", "demote", personaID, "--to", "conceptual", "--allow-degraded")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected error for invalid demote target 'conceptual', got success: %s", string(out))
	}
	outStr := string(out)
	if !strings.Contains(outStr, "invalid demote target 'conceptual'") {
		t.Errorf("expected clear invalid target error, got: %s", outStr)
	}
	if !strings.Contains(outStr, "valid demote targets:") || !strings.Contains(outStr, objects.ObjectStatusApproved) {
		t.Errorf("expected actionable list of valid demote targets containing 'approved', got: %s", outStr)
	}
	if gotStatus := readObjectStatusForDemoteTest(t, testEnv, personaID); gotStatus != objects.ObjectStatusImplemented {
		t.Fatalf("failed demote must not mutate storage: expected %q, got %q", objects.ObjectStatusImplemented, gotStatus)
	}
}

func TestObjectDemoteCommand(t *testing.T) {
	testEnv := SetupTestEnvironment(t)

	fieldRegistry := objects.GetGlobalFieldRegistry()
	if err := fieldRegistry.LoadFields(); err != nil {
		t.Fatalf("failed to load field registry: %v", err)
	}

	bliFields, err := fieldRegistry.GetFieldsForKind("backlog_item")
	if err != nil {
		t.Fatalf("failed to get backlog_item fields: %v", err)
	}

	fs, err := storage.NewFileObjectStorage(testEnv.GetTestRoot())
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, testEnv.GetTestRoot(), fs)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storage.WithCLIOperation(ctx)

	seedGoalG123(t, fs, secCtx)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:     "MIL-11111",
		objects.FieldKeyKind:   objects.KindMilestone,
		objects.FieldKeyTitle:  "Demote Test Milestone",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
	}, objects.ObjectStatusInProgress)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:     "PRI-TEST-PLAN",
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyTitle:  "Demote Test Priority Plan",
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}, objects.ObjectStatusActive)

	bliID := "BLI-88888"
	bliObj := createTestObject("backlog_item", bliID, bliFields, 0)
	// planned→validated is the primary backlog demote edge (shovel_ready back to realign).
	bliObj[objects.FieldKeyStatus] = "planned"
	bliObj[objects.FieldKeyProblemStatement] = "This is a valid problem statement of sufficient length."
	bliObj[objects.FieldKeyDescription] = "This is a valid problem statement/description of sufficient length."
	bliObj[objects.FieldKeyAcceptanceConsiderations] = "Narrative only; gates are criteria_refs."
	bliObj[objects.FieldKeyPriority] = "high"
	bliObj[objects.FieldKeyPriorityTier] = "P1"
	bliObj[objects.FieldKeyPriorityPlanRef] = "PRI-TEST-PLAN"
	bliObj[objects.FieldKeyMilestoneRefs] = []any{"MIL-11111"}

	// Create in CAS with planned status for demote testing.
	// draft-plane create / promote membrane.
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, bliObj, objects.ObjectStatusPlanned)

	flushCtx, cancelFlush := storage.DurabilityFlushContext()
	defer cancelFlush()
	if err := fs.EnsureCLIObjectMutationVisible(flushCtx, []string{"backlog_item"}); err != nil {
		t.Fatalf("ensure visible: %v", err)
	}

	cmd1 := testEnv.CreateCLICommand("object", "demote", bliID, "--allow-degraded")
	out1, err := cmd1.CombinedOutput()
	if err != nil {
		t.Fatalf("demote command failed: %v, output=%s", err, string(out1))
	}
	t.Logf("demote output 1: %s", string(out1))

	fs, err = storage.NewFileObjectStorage(testEnv.GetTestRoot())
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, testEnv.GetTestRoot(), fs)
	got1, err := fs.Read(cliCtx, secCtx, bliID)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got1[objects.FieldKeyStatus] != "validated" {
		t.Errorf("expected status 'validated', got '%v'", got1[objects.FieldKeyStatus])
	}
}
