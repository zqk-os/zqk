package system

import (
	stdcontext "context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestCheckPolicyWithStorage_ReportsAutomatedOverlayFailure(t *testing.T) {
	ctx := storage.WithCLIOperation(stdcontext.Background())
	secCtx := pkgctx.NewSystemSecurityContext()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "system.check_policy_3840",
	})
	factory, err := storage.NewStorageFactory(ctx, proj.Root)
	require.NoError(t, err)
	sp := factory.GetStorage()

	polID := "POL-WORKFLOW-3840-CHECK"
	storage.CreateCASVisible(t, sp, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            polID,
		objects.FieldKeyKind:          objects.KindPolicy,
		objects.FieldKeyTitle:         "System Check Policy Overlay",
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
			"automated": true,
			"severity":  "critical",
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

	obj := &parser.ParsedObject{
		ID:     "GOAL-3840-1",
		Kind:   objects.KindGoal,
		Status: objects.ObjectStatusOriginated,
	}
	objMap := map[string]any{
		objects.FieldKeyID:     obj.ID,
		objects.FieldKeyKind:   obj.Kind,
		objects.FieldKeyStatus: obj.Status,
	}

	issues := checkPolicyWithStorage(ctx, sp, obj, objMap, objects.KindGoal)
	require.Len(t, issues, 1)
	assert.Equal(t, 1, issues[0].Tier)
	assert.Equal(t, "policy_compliance", issues[0].Category)
	assert.Contains(t, issues[0].Message, polID)
	assert.Contains(t, issues[0].Message, "probe-overlay")
}
