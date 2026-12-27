package agentprompt

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func intentObject(id, kind, status, title string, fields map[string]any) map[string]any {
	obj := map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          kind,
		objects.FieldKeyTitle:         title,
		objects.FieldKeyStatus:        status,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	for k, v := range fields {
		obj[k] = v
	}
	return obj
}

func TestLoadProjectIntentSection(t *testing.T) {
	longNarrative := strings.Repeat("intent ", 60)
	cases := []struct {
		name    string
		seed    []map[string]any
		want    []string
		notWant []string
	}{
		{
			name: "nothing active renders no section",
			seed: []map[string]any{
				intentObject("VIS-INTENT-001", objects.KindVision, objects.ObjectStatusDraft, "Draft vision", nil),
			},
		},
		{
			name: "vision narrative and mission statement",
			seed: []map[string]any{
				intentObject("VIS-INTENT-001", objects.KindVision, objects.ObjectStatusActive, "Verifiable delivery",
					map[string]any{objects.FieldKeyNarrative: "Every worker\n  starts from intent.", objects.FieldKeyDescription: "unused"}),
				intentObject("MIS-INTENT-001", objects.KindMission, objects.ObjectStatusActive, "Ground workers",
					map[string]any{objects.FieldKeyMissionStatement: "Deliver context to the worker."}),
			},
			want: []string{
				"## Project Intent\n",
				"- Vision `VIS-INTENT-001`: Verifiable delivery — Every worker starts from intent.",
				"- Mission `MIS-INTENT-001`: Ground workers — Deliver context to the worker.",
			},
			notWant: []string{"unused"},
		},
		{
			name: "description fallback and long narrative is truncated",
			seed: []map[string]any{
				intentObject("VIS-INTENT-002", objects.KindVision, objects.ObjectStatusActive, "Long vision",
					map[string]any{objects.FieldKeyNarrative: longNarrative}),
				intentObject("MIS-INTENT-002", objects.KindMission, objects.ObjectStatusActive, "Fallback mission",
					map[string]any{objects.FieldKeyDescription: "Mission from description."}),
				intentObject("MIS-INTENT-003", objects.KindMission, objects.ObjectStatusArchived, "Retired mission", nil),
			},
			want:    []string{"Long vision — intent intent", "...", "Fallback mission — Mission from description."},
			notWant: []string{longNarrative, "Retired mission"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "project_intent", SeedSchemaPlane: true})
			sec := pkgctx.NewSystemSecurityContext()
			for _, obj := range tc.seed {
				require.NoError(t, proj.FileStorage.Create(context.Background(), sec, obj))
			}
			section := LoadProjectIntentSection(context.Background(), proj.FileStorage, sec)
			if len(tc.want) == 0 {
				assert.Empty(t, section)
				return
			}
			for _, want := range tc.want {
				assert.Contains(t, section, want)
			}
			for _, notWant := range tc.notWant {
				assert.NotContains(t, section, notWant)
			}
		})
	}

	t.Run("nil storage", func(t *testing.T) {
		assert.Empty(t, LoadProjectIntentSection(context.Background(), nil, pkgctx.NewSystemSecurityContext()))
	})
}
