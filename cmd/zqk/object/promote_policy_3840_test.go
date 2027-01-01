package object

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestPromote_BlockedByActiveAutomatedPolicyValidationOverlay(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "object.promote_policy_3840",
	})
	projRoot := proj.Root
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	factory, err := storage.NewStorageFactory(ctx, projRoot)
	require.NoError(t, err)
	sp := factory.GetStorage()

	polID := "POL-WORKFLOW-3840-BLOCK"
	storage.CreateCASVisible(t, sp, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            polID,
		objects.FieldKeyKind:          objects.KindPolicy,
		objects.FieldKeyTitle:         "Block Goal Promotion",
		objects.FieldKeyDescription:   "Automated policy overlay for #3840.",
		objects.FieldKeyBody:          "Policy body text for automated overlay verification.",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyPolicyType:    "standard",
		objects.FieldKeyCategory:      "workflow",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyApplicability: map[string]any{
			"object_types": []any{objects.KindGoal},
		},
		objects.FieldKeyEnforcement: map[string]any{
			"automated":       true,
			"review_required": true,
			"severity":        "critical",
		},
		objects.FieldKeyValidationOverlays: []any{
			map[string]any{
				"id":          "probe-overlay",
				"description": "always fails",
				"type":        "command",
				"command":     "false",
			},
		},
	}, objects.ObjectStatusActive)

	goalID := "GOAL-3840-PROBE"
	storage.CreateCASVisible(t, sp, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            goalID,
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Probe Goal",
		objects.FieldKeyDescription:   "An object to test the policy.",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTarget:        "100",
		objects.FieldKeyMetric:        "percent",
	}, objects.ObjectStatusOriginated)

	cmd := NewPromoteCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(cli.WithStorageProvider(pkgctx.NewSystemContext(), sp))
	cli.SetContext(cmd, cli.ContextForProjectRoot(projRoot))
	cmd.SetArgs([]string{goalID})

	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), polID)
	assert.Contains(t, err.Error(), "probe-overlay")

	// Verify status remained originated.
	got, readErr := sp.Read(ctx, secCtx, goalID)
	require.NoError(t, readErr)
	assert.Equal(t, objects.ObjectStatusOriginated, got[objects.FieldKeyStatus])
}
