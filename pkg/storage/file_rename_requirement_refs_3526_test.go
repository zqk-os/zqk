package storage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
)

// TestFileRename_UpdateReferences_RewritesRequirementRefs_3526 reproduces GH #3526:
// renaming a requirement with update-references must rewrite requirement_refs on
// every backlog item without any manual reverse-index seeding.
func TestFileRename_UpdateReferences_RewritesRequirementRefs_3526(t *testing.T) {
	env := newWave1TestEnv(t)
	env.withStubValidator(t, &wave1StubValidator{})

	reqObj := map[string]any{
		objects.FieldKeyID:            "REQ-REN-3526",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Requirement to rename",
		objects.FieldKeyDescription:   "Referenced by two backlog items via requirement_refs",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, env.fos.Create(env.cliCtx, env.secCtx, reqObj))

	for _, id := range []string{"BLI-REN-3526A", "BLI-REN-3526B"} {
		bli := map[string]any{
			objects.FieldKeyID:              id,
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Dependent " + id,
			objects.FieldKeyDescription:     "Lists the requirement in requirement_refs",
			objects.FieldKeyStatus:          objects.ObjectStatusOriginated,
			objects.FieldKeyRequirementRefs: []any{"REQ-REN-3526"},
			objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		}
		require.NoError(t, env.fos.Create(env.cliCtx, env.secCtx, bli))
	}

	require.NoError(t, env.fos.Rename(env.cliCtx, env.secCtx, "REQ-REN-3526", "REQ-REN-3526-NEW", true))

	for _, id := range []string{"BLI-REN-3526A", "BLI-REN-3526B"} {
		got, err := env.fos.Read(env.cliCtx, env.secCtx, id)
		require.NoError(t, err)
		refs := requirementRefStrings(got[objects.FieldKeyRequirementRefs])
		assert.Contains(t, refs, "REQ-REN-3526-NEW", "%s must reference the new ID", id)
		assert.NotContains(t, refs, "REQ-REN-3526", "%s must not keep the old ID", id)
	}
}

func requirementRefStrings(v any) []string {
	var out []string
	switch typed := v.(type) {
	case []string:
		out = append(out, typed...)
	case []any:
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}
