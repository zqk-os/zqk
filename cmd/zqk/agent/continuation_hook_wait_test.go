package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestContinuationHook_LiveWaitOnlyAllowsStop(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_wait_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", defaultMarkerFilename)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(markerPath), 0o755))
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active\n"), 0o600))

	_, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID:        "worker-1",
		ObjectID:      "BLI-WAIT-HOOK",
		ConditionKind: agentfeed.WaitConditionJob,
		ClearedBy:     "ci",
		ExpiresAt:     now.Add(30 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)

	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyID:            "PRI-WAIT-HOOK",
		objects.FieldKeyTitle:         "Wait Hook Plan",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))
	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyID:            "BLI-WAIT-HOOK",
		objects.FieldKeyTitle:         "Waiting BLI",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	var out bytes.Buffer
	err = runContinuationHookWithOptions(
		context.Background(),
		secCtx,
		fs,
		continuationHookOptions{
			ProjectRoot: root,
			Vendor:      vendorGeneric,
			MarkerPath:  markerPath,
			AgentID:     "worker-1",
			Now:         func() time.Time { return now.Add(5 * time.Minute) },
		},
		strings.NewReader(`{}`),
		&out,
	)
	require.NoError(t, err)

	var resp continuationHookOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
	require.Equal(t, decisionAllow, resp.Decision)
}

func TestContinuationHook_ExpiredWaitResumesContinuation(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_wait_exp_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", defaultMarkerFilename)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(markerPath), 0o755))
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active\n"), 0o600))

	_, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID:        "worker-1",
		ObjectID:      "BLI-WAIT-EXP",
		ConditionKind: agentfeed.WaitConditionDate,
		ClearedBy:     "scheduler",
		ExpiresAt:     now.Add(5 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)

	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyID:            "PRI-WAIT-EXP",
		objects.FieldKeyTitle:         "Expired Wait Plan",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))
	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyID:            "BLI-WAIT-EXP",
		objects.FieldKeyTitle:         "Expired Waiting BLI",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	var out bytes.Buffer
	err = runContinuationHookWithOptions(
		context.Background(),
		secCtx,
		fs,
		continuationHookOptions{
			ProjectRoot: root,
			Vendor:      vendorGeneric,
			MarkerPath:  markerPath,
			AgentID:     "worker-1",
			Now:         func() time.Time { return now.Add(10 * time.Minute) },
		},
		strings.NewReader(`{}`),
		&out,
	)
	require.NoError(t, err)

	var resp continuationHookOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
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

	var out bytes.Buffer
	err = runContinuationHookWithOptions(
		context.Background(),
		pkgctx.NewSystemSecurityContext(),
		nil,
		continuationHookOptions{
			ProjectRoot: root,
			Vendor:      vendorGeneric,
			AgentID:     "worker-1",
			Now:         func() time.Time { return now.Add(3 * time.Minute) },
		},
		strings.NewReader(`{}`),
		&out,
	)
	require.NoError(t, err)

	var resp continuationHookOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
	require.Equal(t, decisionContinue, resp.Decision)
}
