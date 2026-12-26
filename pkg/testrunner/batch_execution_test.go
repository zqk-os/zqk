package testrunner_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/policyinterrupt"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/testrunner"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// GH-1003 / BLI-1793942683855970000-dbc844d5: Test Case Runner De-Duplication & Batch Criteria Execution
// Verifies that criteria sharing the same runner script execute in a single batch pass.
func TestBatchCriteriaExecution_SinglePassSuccess(t *testing.T) {
	scriptTmpl := "#!/usr/bin/env bash\necho \"$@\" >> '%s'\nexit 0\n"
	critIDs := []string{"CRIT-BATCH-001", "CRIT-BATCH-002", "CRIT-BATCH-003"}
	proj, logPath := setupBatchTestEnv(t, "run_batch_tests.sh", scriptTmpl, "GOAL-BATCH-001", "REQ-BATCH-001", "TST-BATCH-001", critIDs)

	res, err := testrunner.RunTestCase(context.Background(), proj.FileStorage, proj.Root, "TST-BATCH-001", testrunner.RunOptions{})
	if err != nil {
		t.Fatalf("RunTestCase failed: %v", err)
	}

	if !res.BatchedExecution || res.FallbackTriggered || res.PassedCriteria != 3 || res.FailedCriteria != 0 || res.Status != "passed" {
		t.Errorf("unexpected batch result: %+v", res)
	}

	assertBatchInvocationLog(t, logPath, 1, strings.Join(critIDs, " "))
	assertCriteriaState(t, proj.FileStorage, critIDs, objects.ObjectStatusComplete)
	if !res.TestCaseCompleted {
		t.Errorf("expected test case to be marked completed")
	}
}

// GH-1003 / CRIT-1793942583212716000-f9db3acc: Negative Adversarial Boundary
// Verifies graceful fallback to isolated single-criterion execution upon batch failure.
func TestBatchCriteriaExecution_FallbackOnBatchFailure(t *testing.T) {
	scriptTmpl := `#!/usr/bin/env bash
echo "$#" "$@" >> '%s'
if [ "$#" -gt 1 ]; then
    exit 1
fi
case "$1" in
    *001) exit 0 ;;
    *002) exit 2 ;;
    *003) exit 0 ;;
    *) exit 1 ;;
esac
`
	critIDs := []string{"CRIT-FAIL-001", "CRIT-FAIL-002", "CRIT-FAIL-003"}
	proj, logPath := setupBatchTestEnv(t, "run_fallback_tests.sh", scriptTmpl, "GOAL-FALLBACK-001", "REQ-FALLBACK-001", "TST-FALLBACK-001", critIDs)

	res, err := testrunner.RunTestCase(context.Background(), proj.FileStorage, proj.Root, "TST-FALLBACK-001", testrunner.RunOptions{})
	if err != nil {
		t.Fatalf("RunTestCase failed: %v", err)
	}

	if !res.BatchedExecution || !res.FallbackTriggered || res.FallbackExitCode != 1 || res.PassedCriteria != 2 || res.FailedCriteria != 1 || res.Status != "partial" {
		t.Errorf("unexpected fallback result: %+v", res)
	}

	assertFallbackInvocationLog(t, logPath)
	assertCriteriaState(t, proj.FileStorage, []string{"CRIT-FAIL-001", "CRIT-FAIL-003"}, objects.ObjectStatusComplete)
	assertCriteriaState(t, proj.FileStorage, []string{"CRIT-FAIL-002"}, objects.ObjectStatusAwaitingVerification)
	if res.TestCaseCompleted {
		t.Errorf("expected test case NOT to be complete due to failing criterion")
	}
}

// Verifies NoBatch option skips batch pass and runs isolated single-criterion tests directly.
func TestBatchCriteriaExecution_NoBatchOption(t *testing.T) {
	scriptTmpl := "#!/usr/bin/env bash\necho \"$#\" \"$@\" >> '%s'\nexit 0\n"
	critIDs := []string{"CRIT-NOB-001", "CRIT-NOB-002"}
	proj, logPath := setupBatchTestEnv(t, "run_nobatch_tests.sh", scriptTmpl, "GOAL-NOB-001", "REQ-NOB-001", "TST-NOB-001", critIDs)

	res, err := testrunner.RunTestCase(context.Background(), proj.FileStorage, proj.Root, "TST-NOB-001", testrunner.RunOptions{NoBatch: true})
	if err != nil {
		t.Fatalf("RunTestCase failed: %v", err)
	}

	if res.BatchedExecution || res.PassedCriteria != 2 {
		t.Errorf("unexpected no-batch result: %+v", res)
	}

	assertNoBatchInvocationLog(t, logPath, 2)
}

// GH-2821: Verifies DryRun reports Status="planned", Passed=false, and accurate batch vs isolated commands without running scripts.
func TestBatchCriteriaExecution_DryRunPlannedNotPassed(t *testing.T) {
	scriptTmpl := "#!/usr/bin/env bash\necho \"$@\" >> '%s'\nexit 0\n"
	critIDs := []string{"CRIT-DRY-001", "CRIT-DRY-002", "CRIT-DRY-003"}
	proj, logPath := setupBatchTestEnv(t, "run_dry_tests.sh", scriptTmpl, "GOAL-DRY-001", "REQ-DRY-001", "TST-DRY-001", critIDs)

	resBatch, err := testrunner.RunTestCase(context.Background(), proj.FileStorage, proj.Root, "TST-DRY-001", testrunner.RunOptions{DryRun: true})
	if err != nil {
		t.Fatalf("DryRun (batch) failed: %v", err)
	}
	if resBatch.Status != "planned" || !resBatch.BatchedExecution || resBatch.PassedCriteria != 0 || resBatch.FailedCriteria != 0 {
		t.Fatalf("unexpected dry-run batch result: %+v", resBatch)
	}
	for _, cr := range resBatch.CriteriaResults {
		if cr.Passed {
			t.Errorf("dry-run criterion %s must not have Passed=true", cr.CriterionID)
		}
		if !cr.Batched {
			t.Errorf("dry-run batch criterion %s expected Batched=true", cr.CriterionID)
		}
		for _, id := range critIDs {
			if !strings.Contains(cr.Command, id) {
				t.Errorf("expected dry-run batch command %q to include %s", cr.Command, id)
			}
		}
	}

	resNoBatch, err := testrunner.RunTestCase(context.Background(), proj.FileStorage, proj.Root, "TST-DRY-001", testrunner.RunOptions{DryRun: true, NoBatch: true})
	if err != nil {
		t.Fatalf("DryRun (no-batch) failed: %v", err)
	}
	if resNoBatch.Status != "planned" || resNoBatch.BatchedExecution {
		t.Fatalf("unexpected dry-run no-batch result: %+v", resNoBatch)
	}
	for _, cr := range resNoBatch.CriteriaResults {
		if cr.Passed || cr.Batched {
			t.Errorf("dry-run no-batch criterion %s expected Passed=false Batched=false, got %+v", cr.CriterionID, cr)
		}
	}

	if _, statErr := fileutil.ReadFile(logPath); statErr == nil {
		t.Errorf("expected dry-run not to execute script or create log file %s", logPath)
	}
}

// setupBatchTestEnv initializes an isolated test project with goals, requirements, criteria, and a runner script.
func setupBatchTestEnv(
	t *testing.T,
	scriptName, scriptTemplate, goalID, reqID, tcID string,
	critIDs []string,
) (testkit.IsolatedTempProject, string) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
	})
	sp := proj.FileStorage
	tempDir := proj.Root
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	logPath := filepath.Join(tempDir, scriptName+".log")
	scriptPath := filepath.Join(tempDir, "scripts", scriptName)
	if err := fileutil.MkdirAll(filepath.Dir(scriptPath), 0755); err != nil {
		t.Fatalf("create script dir: %v", err)
	}
	content := fmt.Sprintf(scriptTemplate, logPath)
	if err := fileutil.WriteFile(scriptPath, []byte(content), 0755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          goalID,
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       goalID + " Title",
		objects.FieldKeyDescription: goalID + " Description",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	}); err != nil {
		t.Fatalf("create goal: %v", err)
	}

	for _, cid := range critIDs {
		if err := sp.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:          cid,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       cid + " Title",
			objects.FieldKeyDescription: cid + " Description",
			objects.FieldKeyCategory:    "functional",
			objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
		}); err != nil {
			t.Fatalf("create criteria %s: %v", cid, err)
		}
	}

	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           reqID,
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyTitle:        reqID + " Title",
		objects.FieldKeyDescription:  reqID + " Description",
		objects.FieldKeyStatus:       objects.ObjectStatusActive,
		objects.FieldKeyGoalRefs:     []string{goalID},
		objects.FieldKeyCriteriaRefs: critIDs,
	}); err != nil {
		t.Fatalf("create requirement: %v", err)
	}

	relScript := filepath.Join("scripts", scriptName)
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:              tcID,
		objects.FieldKeyKind:            objects.KindTestCase,
		objects.FieldKeyTitle:           tcID + " Title",
		objects.FieldKeyDescription:     tcID + " Description",
		objects.FieldKeyStatus:          objects.ObjectStatusActive,
		objects.FieldKeyPathOrID:        relScript,
		objects.FieldKeyRequirementRefs: []string{reqID},
		objects.FieldKeyCriteriaRefs:    critIDs,
	}); err != nil {
		t.Fatalf("create test case: %v", err)
	}

	if err := lifecycle.SeedRemainingOpenCountFromMembers(ctx, sp, tcID, true); err != nil {
		t.Fatalf("seed remaining count: %v", err)
	}

	return proj, logPath
}

func assertBatchInvocationLog(t *testing.T, logPath string, expectedCount int, expectedArgs string) {
	t.Helper()
	data, err := fileutil.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read invocation log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != expectedCount {
		t.Fatalf("expected %d invocations, got %d: %v", expectedCount, len(lines), lines)
	}
	if !strings.Contains(lines[0], expectedArgs) {
		t.Errorf("expected '%s' in line, got: %s", expectedArgs, lines[0])
	}
}

func assertFallbackInvocationLog(t *testing.T, logPath string) {
	t.Helper()
	data, err := fileutil.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read fallback log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 invocations (1 batch + 3 fallback), got %d: %v", len(lines), lines)
	}
	if !strings.HasPrefix(lines[0], "3 ") {
		t.Errorf("expected batch 3 args, got: %s", lines[0])
	}
	for i := 1; i <= 3; i++ {
		if !strings.HasPrefix(lines[i], "1 ") {
			t.Errorf("expected line %d to be 1 arg, got: %s", i+1, lines[i])
		}
	}
}

func assertNoBatchInvocationLog(t *testing.T, logPath string, expectedCount int) {
	t.Helper()
	data, err := fileutil.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read nobatch log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != expectedCount {
		t.Fatalf("expected %d invocations, got %d: %v", expectedCount, len(lines), lines)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "1 ") {
			t.Errorf("expected 1-arg line, got: %s", l)
		}
	}
}

func assertCriteriaState(t *testing.T, sp storage.ObjectStorageProvider, critIDs []string, expectedStatus string) {
	t.Helper()
	secCtx := pkgctx.NewSystemSecurityContext()
	for _, cid := range critIDs {
		cObj, err := sp.Read(context.Background(), secCtx, cid)
		if err != nil {
			t.Fatalf("read %s: %v", cid, err)
		}
		if cObj[objects.FieldKeyStatus] != expectedStatus {
			t.Errorf("expected %s to have status %s, got %v", cid, expectedStatus, cObj[objects.FieldKeyStatus])
		}
	}
}

func readTestRunnerAckRecords(t *testing.T, projectRoot string) []policyinterrupt.AckRecord {
	t.Helper()
	ackPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir, "policy_interrupt_acks.wal")
	var records []policyinterrupt.AckRecord
	if _, err := fileutil.Stat(ackPath); fileutil.IsNotExist(err) {
		return records
	}
	err := policyinterrupt.ReplayFrom[policyinterrupt.AckRecord](ackPath, 0, func(line []byte) (*policyinterrupt.AckRecord, error) {
		var rec policyinterrupt.AckRecord
		if uErr := json.Unmarshal(line, &rec); uErr != nil {
			return nil, uErr
		}
		return &rec, nil
	}, func(rec *policyinterrupt.AckRecord) error {
		records = append(records, *rec)
		return nil
	})
	if err != nil {
		t.Fatalf("replay ack WAL: %v", err)
	}
	return records
}

func seedAutoAckCriterionAndTestCase(
	t *testing.T,
	sp storage.ObjectStorageProvider,
	goalID, reqID, tcID, critID, cmdStr string,
) {
	t.Helper()
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	for _, obj := range []map[string]any{
		{
			objects.FieldKeyID:          critID,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       critID + " Title",
			objects.FieldKeyDescription: critID + " Description",
			objects.FieldKeyCategory:    "functional",
			objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
		},
		{
			objects.FieldKeyID:           reqID,
			objects.FieldKeyKind:         objects.KindRequirement,
			objects.FieldKeyTitle:        reqID + " Title",
			objects.FieldKeyDescription:  reqID + " Description",
			objects.FieldKeyStatus:       objects.ObjectStatusActive,
			objects.FieldKeyGoalRefs:     []string{goalID},
			objects.FieldKeyCriteriaRefs: []string{critID},
		},
		{
			objects.FieldKeyID:                 tcID,
			objects.FieldKeyKind:               objects.KindTestCase,
			objects.FieldKeyTitle:              tcID + " Title",
			objects.FieldKeyDescription:        tcID + " Description",
			objects.FieldKeyStatus:             objects.ObjectStatusActive,
			objects.FieldKeyRequirementRefs:    []string{reqID},
			objects.FieldKeyCriteriaRefs:       []string{critID},
			objects.FieldKeyVerificationSuites: []string{critID + ": " + cmdStr},
		},
	} {
		if err := sp.Create(ctx, secCtx, obj); err != nil {
			t.Fatalf("create %v: %v", obj[objects.FieldKeyID], err)
		}
	}
}

func TestQADisparityAutoAck_CriteriaTestRunner(t *testing.T) {
	const policyProfile = "policy"
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
	})
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	const goalID = "GOAL-AA-1"
	if err := proj.FileStorage.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          goalID,
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       goalID + " Title",
		objects.FieldKeyDescription: goalID + " Description",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	}); err != nil {
		t.Fatalf("create goal: %v", err)
	}

	const (
		critNoInt = "CRIT-AUTOACK-NOINT-001"
		critFail  = "CRIT-AUTOACK-FAIL-001"
		critPass  = "CRIT-AUTOACK-PASS-001"
	)
	seedAutoAckCriterionAndTestCase(t, proj.FileStorage, goalID, "REQ-AA-NOINT", "TST-AA-NOINT", critNoInt, "true")
	seedAutoAckCriterionAndTestCase(t, proj.FileStorage, goalID, "REQ-AA-FAIL", "TST-AA-FAIL", critFail, "false")
	seedAutoAckCriterionAndTestCase(t, proj.FileStorage, goalID, "REQ-AA-PASS", "TST-AA-PASS", critPass, "true")

	// 1. Idempotency: passing criteria with no pending interrupt writes zero spurious acks.
	resNoInt, err := testrunner.RunTestCase(context.Background(), proj.FileStorage, proj.Root, "TST-AA-NOINT", testrunner.RunOptions{})
	if err != nil || resNoInt.Status != "passed" {
		t.Fatalf("no-interrupt RunTestCase: res=%+v err=%v", resNoInt, err)
	}
	if acks := readTestRunnerAckRecords(t, proj.Root); len(acks) != 0 {
		t.Fatalf("expected 0 spurious acks when no interrupt existed, got %d", len(acks))
	}

	// 2. Negative boundary: failing criteria test never auto-acks pending qa-disparity interrupt.
	emitter := qa.NewInterruptEmitter(proj.Root)
	if err := emitter.EmitDisparityInterrupt(context.Background(), critFail, "missing test proof"); err != nil {
		t.Fatalf("emit fail disparity: %v", err)
	}
	resFail, err := testrunner.RunTestCase(context.Background(), proj.FileStorage, proj.Root, "TST-AA-FAIL", testrunner.RunOptions{})
	if err != nil || resFail.Status != "failed" || resFail.FailedCriteria != 1 {
		t.Fatalf("failing RunTestCase: res=%+v err=%v", resFail, err)
	}
	if pending, pErr := policyinterrupt.HasPendingCriticalInterrupt(proj.Root, policyProfile, qa.DisparityDedupeKey(critFail)); pErr != nil || !pending {
		t.Fatalf("failing test must preserve pending qa-disparity-%s, pending=%v err=%v", critFail, pending, pErr)
	}

	// 3. Operational proof: passing criteria test auto-acks ONLY its pending qa-disparity interrupt.
	if err := emitter.EmitDisparityInterrupt(context.Background(), critPass, "missing test proof"); err != nil {
		t.Fatalf("emit pass disparity: %v", err)
	}
	resPass, err := testrunner.RunTestCase(context.Background(), proj.FileStorage, proj.Root, "TST-AA-PASS", testrunner.RunOptions{})
	if err != nil || resPass.Status != "passed" || resPass.PassedCriteria != 1 {
		t.Fatalf("passing RunTestCase: res=%+v err=%v", resPass, err)
	}
	assertCriteriaState(t, proj.FileStorage, []string{critPass}, objects.ObjectStatusComplete)
	if pending, pErr := policyinterrupt.HasPendingCriticalInterrupt(proj.Root, policyProfile, qa.DisparityDedupeKey(critPass)); pErr != nil || pending {
		t.Fatalf("passing test must clear pending qa-disparity-%s, pending=%v err=%v", critPass, pending, pErr)
	}
	if pending, pErr := policyinterrupt.HasPendingCriticalInterrupt(proj.Root, policyProfile, qa.DisparityDedupeKey(critFail)); pErr != nil || !pending {
		t.Fatalf("passing test for %s must not clear unrelated pending %s", critPass, critFail)
	}
	acks := readTestRunnerAckRecords(t, proj.Root)
	if len(acks) != 1 || acks[0].SteeringAction != "auto-resolved on verified proof" {
		t.Fatalf("expected 1 verified auto-ack record, got: %+v", acks)
	}
}
