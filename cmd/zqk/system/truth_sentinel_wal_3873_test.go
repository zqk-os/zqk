package system

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupTruthSentinelWALFixture(t *testing.T, bliID string) (string, storage.ObjectStorageProvider, *lifecycle.LifecycleEventWAL) {
	t.Helper()
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.TraySigningKey().Name(), "")

	projectRoot := isolatedOnboardProjectWithSchema(t, true)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	t.Cleanup(func() {
		require.NoError(t, lifecycle.CloseLifecycleWAL(projectRoot))
		lifecycle.InvalidateWALStatusCache(projectRoot)
	})

	deliverablePath := filepath.Join(projectRoot, "pkg_clean_deliverable.go")
	require.NoError(t, fileutil.WriteSecureFile(deliverablePath, []byte("package main\n\nfunc cleanDeliverable() int { return 42 }\n")))
	runGit := func(args ...string) string {
		t.Helper()
		c := testkit.ManagedCommand(t, t.Context(), "git", args...)
		c.Dir = projectRoot
		out, gErr := c.CombinedOutput()
		require.NoError(t, gErr, "git %v: %s", args, string(out))
		return strings.TrimSpace(string(out))
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	runGit("add", "pkg_clean_deliverable.go")
	runGit("commit", "-m", "["+bliID+"] clean deliverable")
	commitSHA := runGit("rev-parse", "HEAD")

	fs, cleanup, err := openStorageProvider(context.Background(), projectRoot)
	require.NoError(t, err)
	t.Cleanup(cleanup)

	seedTruthSentinelWALObjects(t, fs, projectRoot, bliID, deliverablePath, commitSHA)
	lifecycle.AppendStatusTransition(projectRoot, objects.KindBacklogItem, bliID, objects.ObjectStatusPlanned, objects.ObjectStatusInProgress)

	wal, err := lifecycle.GetOrCreateLifecycleWAL(projectRoot)
	require.NoError(t, err)
	return projectRoot, fs, wal
}

func seedTruthSentinelWALObjects(t *testing.T, fs storage.ObjectStorageProvider, projectRoot, bliID, deliverablePath, commitSHA string) {
	t.Helper()
	sysSec := pkgctx.NewSystemSecurityContext()
	createCtx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())

	const (
		goalID = "GOAL-3873-001"
		milID  = "MIL-3873-001"
		planID = "PRI-3873-001"
		critID = "CRIT-3873-001"
	)

	objs := []map[string]any{
		{
			objects.FieldKeyID:          goalID,
			objects.FieldKeyKind:        objects.KindGoal,
			objects.FieldKeyTitle:       "Goal for #3873",
			objects.FieldKeyDescription: "Parent goal for #3873 regression test",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
		},
		{
			objects.FieldKeyID:          milID,
			objects.FieldKeyKind:        objects.KindMilestone,
			objects.FieldKeyTitle:       "Milestone for #3873",
			objects.FieldKeyDescription: "Parent milestone for #3873 regression test",
			objects.FieldKeyStatus:      objects.ObjectStatusInProgress,
			objects.FieldKeyGoalRefs:    []any{goalID},
		},
		{
			objects.FieldKeyID:          planID,
			objects.FieldKeyKind:        objects.KindPriorityPlan,
			objects.FieldKeyTitle:       "Priority plan for #3873",
			objects.FieldKeyDescription: "Parent priority plan for #3873 regression test",
			objects.FieldKeyStatus:      objects.ObjectStatusInProgress,
			objects.FieldKeyGoalRefs:    []any{goalID},
		},
		{
			objects.FieldKeyID:          critID,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       "Validated criterion for #3873",
			objects.FieldKeyDescription: "Criterion satisfied before truth-sentinel runs",
			objects.FieldKeyCategory:    "acceptance",
			objects.FieldKeyStatus:      objects.ObjectStatusValidated,
		},
		{
			objects.FieldKeyID:              bliID,
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "In-progress BLI for #3873",
			objects.FieldKeyDescription:     "Backlog item already in_progress with validated criteria and clean deliverable",
			objects.FieldKeyPriority:        "high",
			objects.FieldKeyEstimatedEffort: "1h",
			objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
			objects.FieldKeyGoalRefs:        []any{goalID},
			objects.FieldKeyMilestoneRefs:   []any{milID},
			objects.FieldKeyPriorityPlanRef: planID,
			objects.FieldKeyCriteriaRefs:    []any{critID},
			objects.FieldKeyCommitHashes:    []any{commitSHA},
			objects.FieldKeyArtifacts:       []any{deliverablePath},
		},
	}
	for _, obj := range objs {
		require.NoError(t, fs.Create(createCtx, sysSec, obj))
	}
	require.NoError(t, storage.EnsureCLIObjectMutationVisibleForProvider(context.Background(), fs, projectRoot, []string{
		objects.KindGoal,
		objects.KindMilestone,
		objects.KindPriorityPlan,
		objects.KindCriteria,
		objects.KindBacklogItem,
	}))
}

func runTruthSentinelOnceForTest(t *testing.T, projectRoot string, fs storage.ObjectStorageProvider, wal *lifecycle.LifecycleEventWAL, bliID string) {
	t.Helper()
	auditorCtx := pkgctx.NewSecurityContext("ACC-AUDITOR-3873", []string{"ROL-AUDITOR"}, []string{"read:*", "write:*"})
	var stdout, stderr bytes.Buffer
	cmd := bldr_cli_cmd_v1.NewSystemTruthSentinelCommandBuilder()
	cmd.Flags().String("format", "json", "")
	require.NoError(t, cmd.Flags().Set("format", "json"))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetContext(cli.WithStorageProvider(pkgctx.WithSecurityContext(context.Background(), auditorCtx), fs))

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	signer, err := qa.NewAuditorSigner(qa.ResolveAuditorPrivKeyPath(projectRoot))
	require.NoError(t, err)

	gate := qa.NewAuditorGateForProject(fs, projectRoot)
	emitter := qa.NewInterruptEmitter(projectRoot)
	rt := &truthSentinelRuntime{
		proc:        proc,
		projectRoot: projectRoot,
		svc:         qa.NewAuditorService(wal, fs, signer, emitter, qa.NewGuidanceEngine(), gate),
		gate:        gate,
		emitter:     emitter,
	}

	oldStdout := os.Stdout
	rOut, wOut, pipeErr := os.Pipe()
	require.NoError(t, pipeErr)
	os.Stdout = wOut
	runErr := runTruthSentinelOnce(cmd, rt, []string{bliID})
	require.NoError(t, wOut.Close())
	os.Stdout = oldStdout
	require.NoError(t, runErr)
	stdoutBytes, readErr := io.ReadAll(rOut)
	require.NoError(t, readErr)
	require.NoError(t, rOut.Close())

	var report truthSentinelOnceReport
	require.NoError(t, json.Unmarshal(stdoutBytes, &report))
	require.Equal(t, 1, report.Issued)
	require.NoError(t, rt.gate.VerifyQASuccess(context.Background(), bliID))
}

func TestTruthSentinel_InProgressBacklogItemAutoComplete_AppendsLifecycleWAL(t *testing.T) {
	const bliID = "BLI-3873-001"
	projectRoot, fs, wal := setupTruthSentinelWALFixture(t, bliID)

	runTruthSentinelOnceForTest(t, projectRoot, fs, wal, bliID)

	// Simulate auto-completion without cmd/zqk/app lifecycle hook registered.
	storage.SetLifecycleHookHandler(nil)
	getStorage := func(string) (storage.ObjectStorageProvider, bool) { return fs, true }
	lifecycle.TryEmitAllAcceptanceCriteriaMetForBacklogItem(context.Background(), projectRoot, bliID, getStorage)

	listenerCtx, cancelListener := context.WithCancel(context.Background())
	stopListener := lifecycle.RunListenerAndUpdater(listenerCtx, projectRoot, wal, getStorage)
	defer func() {
		cancelListener()
		stopListener()
	}()

	sysSec := pkgctx.NewSystemSecurityContext()
	if !assert.Eventually(t, func() bool {
		obj, rErr := fs.Read(context.Background(), sysSec, bliID)
		if rErr != nil || obj == nil {
			return false
		}
		st, _ := obj[objects.FieldKeyStatus].(string)
		return st == objects.ObjectStatusComplete
	}, 5*time.Second, 25*time.Millisecond, "expected backlog_item to auto-complete") {
		walBytes, walReadErr := fileutil.ReadFile(filepath.Join(projectRoot, ".zqk", "wal", "lifecycle_events.wal"))
		ckptBytes, ckptReadErr := fileutil.ReadFile(wal.CheckpointPath())
		t.Fatalf("did not auto-complete (walReadErr=%v ckptReadErr=%v)\nckpt=%q\nwal=%s", walReadErr, ckptReadErr, string(ckptBytes), string(walBytes))
	}

	// Verify lifecycle WAL has in_progress -> complete and system check reports zero Layer 0 mismatch blockers.
	require.Eventually(t, func() bool {
		lifecycle.InvalidateWALStatusCache(projectRoot)
		walState, found, walErr := lifecycle.LookupLatestWALState(projectRoot, objects.KindBacklogItem, bliID)
		return walErr == nil && found && walState.Status == objects.ObjectStatusComplete
	}, 5*time.Second, 25*time.Millisecond, "expected lifecycle WAL to record complete")

	issues := checkLifecycleWALConsistencyWithProvider(projectRoot, nil, objects.KindBacklogItem, bliID, "", "", nil, nil, fs)
	assert.Empty(t, issues, "expected zero Layer 0 WAL mismatch blockers after auto-completion")
}
