package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupWaitHookCAPProject(t *testing.T, kind, planID, bliID string) (string, storage.ObjectStorageProvider, string) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            kind,
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", defaultMarkerFilename)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(markerPath), 0o755))
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active\n"), 0o600))

	if planID != "" {
		require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
			objects.FieldKeyKind:          objects.KindPriorityPlan,
			objects.FieldKeyID:            planID,
			objects.FieldKeyTitle:         planID + " Plan",
			objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
			objects.FieldKeySchemaVersion: "2.0.0",
		}))
	}
	if bliID != "" {
		require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
			objects.FieldKeyKind:          objects.KindBacklogItem,
			objects.FieldKeyID:            bliID,
			objects.FieldKeyTitle:         bliID + " BLI",
			objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
			objects.FieldKeySchemaVersion: "2.0.0",
		}))
	}
	return root, fs, markerPath
}

func runWaitHookJSON(t *testing.T, fs storage.ObjectStorageProvider, opts continuationHookOptions) continuationHookOutput {
	t.Helper()
	var out bytes.Buffer
	err := runContinuationHookWithOptions(context.Background(), pkgctx.NewSystemSecurityContext(), fs, opts, strings.NewReader(`{}`), &out)
	require.NoError(t, err)
	var resp continuationHookOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
	return resp
}

func TestContinuationHook_LiveWaitOnlyAllowsStop(t *testing.T) {
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)
	root, fs, markerPath := setupWaitHookCAPProject(t, "hook_wait_test", "PRI-WAIT-HOOK", "BLI-WAIT-HOOK")

	_, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID:        "worker-1",
		ObjectID:      "BLI-WAIT-HOOK",
		ConditionKind: agentfeed.WaitConditionJob,
		ClearedBy:     "ci",
		ExpiresAt:     now.Add(30 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)

	resp := runWaitHookJSON(t, fs, continuationHookOptions{
		ProjectRoot: root,
		Vendor:      vendorGeneric,
		MarkerPath:  markerPath,
		AgentID:     "worker-1",
		Now:         func() time.Time { return now.Add(5 * time.Minute) },
	})
	require.Equal(t, decisionAllow, resp.Decision)
}

func TestContinuationHook_ExpiredWaitResumesContinuation(t *testing.T) {
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)
	root, fs, markerPath := setupWaitHookCAPProject(t, "hook_wait_exp_test", "PRI-WAIT-EXP", "BLI-WAIT-EXP")

	_, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID:        "worker-1",
		ObjectID:      "BLI-WAIT-EXP",
		ConditionKind: agentfeed.WaitConditionDate,
		ClearedBy:     "scheduler",
		ExpiresAt:     now.Add(5 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)

	resp := runWaitHookJSON(t, fs, continuationHookOptions{
		ProjectRoot: root,
		Vendor:      vendorGeneric,
		MarkerPath:  markerPath,
		AgentID:     "worker-1",
		Now:         func() time.Time { return now.Add(10 * time.Minute) },
	})
	require.Equal(t, decisionContinue, resp.Decision)
}

func TestContinuationHook_WaitClearedInboxEventWakesSeat(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

	w, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID:        "worker-1",
		ConditionKind: agentfeed.WaitConditionPerson,
		ClearedBy:     "operator",
		ExpiresAt:     now.Add(30 * time.Minute),
		Subscribers:   []string{"worker-1"},
		Now:           now,
	})
	require.NoError(t, err)

	_, err = agentfeed.ClearWait(root, agentfeed.ClearWaitInput{
		WaitID: w.ID,
		Actor:  "operator",
		Reason: "approved",
		Now:    now.Add(2 * time.Minute),
	})
	require.NoError(t, err)

	resp := runWaitHookJSON(t, nil, continuationHookOptions{
		ProjectRoot: root,
		Vendor:      vendorGeneric,
		AgentID:     "worker-1",
		Now:         func() time.Time { return now.Add(3 * time.Minute) },
	})
	require.Equal(t, decisionContinue, resp.Decision)
}

func runWaitHookDecision(t *testing.T, fs storage.ObjectStorageProvider, opts continuationHookOptions) string {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), pkgctx.NewSystemSecurityContext(), fs, opts, strings.NewReader(`{}`), &out))
	var resp continuationHookOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
	return resp.Decision
}

func TestContinuationHook_LiveWaitCheckedBeforeFailingQueries(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)
	_, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID: "worker-1", ConditionKind: agentfeed.WaitConditionJob, ClearedBy: "ci",
		ExpiresAt: now.Add(30 * time.Minute), WatcherPID: os.Getpid(), Now: now,
	})
	require.NoError(t, err)
	got := runWaitHookDecision(t, nil, continuationHookOptions{
		ProjectRoot: root, Vendor: vendorGeneric, AgentID: "worker-1",
		Now: func() time.Time { return now.Add(time.Minute) },
	})
	require.Equal(t, decisionAllow, got)
}

func TestContinuationHook_DeadWatcherPIDResumesContinuation(t *testing.T) {
	root, fs, markerPath := setupWaitHookCAPProject(t, "hook_dead_watcher_test", "", "")
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)
	_, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID: "worker-1", ConditionKind: agentfeed.WaitConditionJob, ClearedBy: "ci",
		ExpiresAt: now.Add(30 * time.Minute), WatcherPID: 99999999, Now: now,
	})
	require.NoError(t, err)
	got := runWaitHookDecision(t, fs, continuationHookOptions{
		ProjectRoot: root, Vendor: vendorGeneric, MarkerPath: markerPath, AgentID: "worker-1",
		Now: func() time.Time { return now.Add(time.Minute) },
	})
	require.Equal(t, decisionContinue, got)
}

func TestContinuationHook_UnchangedIdleStateAllowsStop(t *testing.T) {
	root, fs, markerPath := setupWaitHookCAPProject(t, "hook_unchanged_idle_test", "", "")
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)
	opts := continuationHookOptions{
		ProjectRoot: root, Vendor: vendorGeneric, MarkerPath: markerPath, AgentID: "worker-1",
		Now: func() time.Time { return now },
	}
	require.Equal(t, decisionContinue, runWaitHookDecision(t, fs, opts))
	require.Equal(t, decisionAllow, runWaitHookDecision(t, fs, opts))
}

func TestContinuationHook_LiveWaitClearedResumesOnActivePlan(t *testing.T) {
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)
	root, fs, markerPath := setupWaitHookCAPProject(t, "hook_wait_clear_active_plan", "PRI-WAIT-CLR", "BLI-WAIT-CLR")

	w, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID:        "worker-1",
		ObjectID:      "BLI-WAIT-CLR",
		ConditionKind: agentfeed.WaitConditionPerson,
		ClearedBy:     "operator",
		ExpiresAt:     now.Add(30 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)

	allowResp := runWaitHookJSON(t, fs, continuationHookOptions{
		ProjectRoot: root,
		Vendor:      vendorGeneric,
		MarkerPath:  markerPath,
		AgentID:     "worker-1",
		Now:         func() time.Time { return now.Add(5 * time.Minute) },
	})
	require.Equal(t, decisionAllow, allowResp.Decision)

	_, err = agentfeed.ClearWait(root, agentfeed.ClearWaitInput{
		WaitID: w.ID,
		Actor:  "operator",
		Reason: "approved",
		Now:    now.Add(6 * time.Minute),
	})
	require.NoError(t, err)

	contResp := runWaitHookJSON(t, fs, continuationHookOptions{
		ProjectRoot: root,
		Vendor:      vendorGeneric,
		MarkerPath:  markerPath,
		AgentID:     "worker-1",
		Now:         func() time.Time { return now.Add(7 * time.Minute) },
	})
	require.Equal(t, decisionContinue, contResp.Decision)
}
