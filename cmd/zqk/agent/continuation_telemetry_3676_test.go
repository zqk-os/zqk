package agent

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestContinuationHook_RecordsReadyWorkCountAndOperatorEngaged(t *testing.T) {
	t.Cleanup(observer.CloseDefaultStreamTee)
	t.Setenv("ZQK_STREAM_OBSERVER", "1")

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cont_telemetry_3676",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	sec := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	// Seed 2 planned backlog items so ready_work_count == 2.
	for _, id := range []string{"BLI-3676-1", "BLI-3676-2"} {
		require.NoError(t, fs.Create(ctx, sec, map[string]any{
			objects.FieldKeyID:     id,
			objects.FieldKeyKind:   objects.KindBacklogItem,
			objects.FieldKeyTitle:  "Ready item " + id,
			objects.FieldKeyStatus: "planned",
		}))
	}

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		AgentID:     "coordinator",
		Vendor:      "antigravity",
	})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{})
	require.NoError(t, err)

	markerPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, defaultMarkerFilename)

	// 1. Operational Dynamic Proof: operator_engaged=false, ready_work_count=2
	var out bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(ctx, sec, fs, continuationHookOptions{
		ProjectRoot: root,
		Vendor:      "antigravity",
		MarkerPath:  markerPath,
		AgentID:     "coordinator",
		RequireGate: true,
	}, strings.NewReader(`{"session_id":"sess-3676-1"}`), &out))

	// 2. Negative Adversarial Boundary: operator_engaged=true triggers early stop,
	//    but continuation event MUST still stamp operator_engaged=true and ready_work_count=2.
	_, err = gov.StopGate(community.CAPGateStopOptions{OperatorEngaged: true})
	require.NoError(t, err)
	out.Reset()
	require.NoError(t, runContinuationHookWithOptions(ctx, sec, fs, continuationHookOptions{
		ProjectRoot: root,
		Vendor:      "antigravity",
		MarkerPath:  markerPath,
		AgentID:     "coordinator",
		RequireGate: true,
	}, strings.NewReader(`{"session_id":"sess-3676-2"}`), &out))

	// 3. Static Floor / Nil Storage Boundary: sp == nil yields ready_work_count == 0 without panic.
	out.Reset()
	require.NoError(t, runContinuationHookWithOptions(ctx, sec, nil, continuationHookOptions{
		ProjectRoot: root,
		Vendor:      "antigravity",
		MarkerPath:  markerPath,
		AgentID:     "coordinator",
		RequireGate: true,
	}, strings.NewReader(`{"session_id":"sess-3676-3"}`), &out))

	observer.FlushDefaultStreamTee(2 * time.Second)
	observer.CloseDefaultStreamTee()

	events := readAgentHookStreamEvents(t, root)
	require.Len(t, events, 3)

	// Event 0: operator_engaged=false, ready_work_count=2
	assert.Equal(t, observer.StreamHookContinuation, events[0].Hook)
	assert.Equal(t, false, events[0].Metadata["operator_engaged"])
	assert.Equal(t, float64(2), events[0].Metadata["ready_work_count"])

	// Event 1: operator_engaged=true, ready_work_count=2 (early stop)
	assert.Equal(t, observer.StreamHookContinuation, events[1].Hook)
	assert.Equal(t, true, events[1].Metadata["operator_engaged"])
	assert.Equal(t, float64(2), events[1].Metadata["ready_work_count"])
	assert.Equal(t, budgetReasonOperatorEngaged, events[1].Metadata["budget_reason"])

	// Event 2: nil storage -> ready_work_count=0
	assert.Equal(t, observer.StreamHookContinuation, events[2].Hook)
	assert.Equal(t, true, events[2].Metadata["operator_engaged"])
	assert.Equal(t, float64(0), events[2].Metadata["ready_work_count"])
}
