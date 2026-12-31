package scheduler

import (
	"context"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestPlan371Group03_ResolveConvergenceRoutingForCLI_Boundaries(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	cases := []struct {
		name         string
		sessionID    string
		flagPhase    string
		flagFlow     string
		skipCtx      bool
		attachCLI    bool
		nilCLI       bool
		wantErr      bool
		wantNilMeta  bool
		wantReadOK   *bool
		wantSkipMeta bool
		wantPhase    string
		wantFlow     string
	}{
		{name: "blank session id returns flags directly", sessionID: "   ", flagPhase: "c1_scope", flagFlow: "default", wantNilMeta: true, wantPhase: "c1_scope", wantFlow: "default"},
		{name: "nil cli context returns processor error", sessionID: "CVS-NO-CTX", flagPhase: "c1_scope", flagFlow: "default", nilCLI: true, wantErr: true},
		{name: "skip session context bypasses storage read", sessionID: "CVS-SKIP", flagPhase: "c2_triage", flagFlow: "fast", skipCtx: true, attachCLI: true, wantSkipMeta: true, wantPhase: "c2_triage", wantFlow: "fast"},
		{name: "missing session records read failure in meta", sessionID: "CVS-MISSING", flagPhase: "c3_order", flagFlow: "std", attachCLI: true, wantReadOK: new(false), wantPhase: "c3_order", wantFlow: "std"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cobra.Command{Use: "routing"}
			if tc.nilCLI {
				cli.SetContext(cmd, nil)
			} else if tc.attachCLI {
				cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
			}
			phase, flow, meta, before, preds, thresh, err := resolveConvergenceRoutingForCLI(cmd, tc.sessionID, tc.flagPhase, tc.flagFlow, tc.skipCtx)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantPhase, phase)
			assert.Equal(t, tc.wantFlow, flow)
			assert.Nil(t, before)
			assert.Nil(t, preds)
			assert.Nil(t, thresh)
			if tc.wantNilMeta {
				assert.Nil(t, meta)
				return
			}
			require.NotNil(t, meta)
			assert.Equal(t, tc.wantSkipMeta, meta["skip_session_context"] == true)
			if tc.wantReadOK != nil {
				assert.Equal(t, *tc.wantReadOK, meta["read_ok"])
				assert.NotEmpty(t, meta["read_error"])
			}
		})
	}
}

func TestPlan371Group03_ResolveConvergenceRoutingForCLI_PersistedSession(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	sp, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(context.Background(), proj.Root)
	require.NoError(t, err)
	sec := pkgctx.NewTestSecurityContext()
	const sessionID = "CVS-PLAN371-03"
	require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
		objects.FieldKeyID:              sessionID,
		objects.FieldKeyKind:            objects.KindConvergenceSession,
		objects.FieldKeyTitle:           "Plan 371 routing session",
		objects.FieldKeyDescription:     "Verifies persisted session resolution through CLI helper",
		objects.FieldKeyStatus:          "active",
		objects.FieldKeyCurrentPhase:    "c4_act",
		objects.FieldKeyFlowVariant:     "thorough",
		objects.FieldKeyHypothesis:      "Persisted fields load when flags are empty",
		objects.FieldKeyDesiredEndState: "Routing resolves phase and snapshots",
		"before_state_snapshot":         map[string]any{"fail_count": 3},
		objects.FieldKeyPredictions:     map[string]any{"eta_min": 5},
		"thresholds":                    map[string]any{"max_failures": 1},
	}))

	cases := []struct {
		name      string
		flagPhase string
		flagFlow  string
		wantPhase string
		wantFlow  string
	}{
		{name: "uses persisted session fields when flags empty", wantPhase: "c4_act", wantFlow: "thorough"},
		{name: "flags override persisted session fields", flagPhase: "c5_verify", flagFlow: "override", wantPhase: "c5_verify", wantFlow: "override"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cobra.Command{Use: "routing"}
			cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
			phase, flow, meta, before, preds, thresh, rerr := resolveConvergenceRoutingForCLI(cmd, sessionID, tc.flagPhase, tc.flagFlow, false)
			require.NoError(t, rerr)
			assert.Equal(t, tc.wantPhase, phase)
			assert.Equal(t, tc.wantFlow, flow)
			assert.Equal(t, true, meta["read_ok"])
			assert.Equal(t, objects.KindConvergenceSession, meta["object_kind"])
			assert.Equal(t, 3, before["fail_count"])
			assert.Equal(t, 5, preds["eta_min"])
			assert.Equal(t, 1, thresh["max_failures"])
		})
	}
}
