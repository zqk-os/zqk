package agentclaim

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestTryClaim_Issue3836_ForRefIdempotentAfterOrchestrate(t *testing.T) {
	ctx := context.Background()
	require.NoError(t, objects.GetGlobalLifecycleLoader().EnsureReady(ctx))
	sec := pkgctx.NewSystemSecurityContext()

	store := newClaimMemStore(map[string]any{
		objects.FieldKeyID:                "ATK-3836-001",
		objects.FieldKeyKind:              objects.KindAgentTask,
		objects.FieldKeyTitle:             "Orchestrated Task",
		objects.FieldKeyStatus:            objects.ObjectStatusApproved,
		objects.FieldKeyRelatedObjectRefs: []string{"BLI-3836-001"},
	})

	res, err := TryClaim(ctx, store, sec, "ATK-3836-001", "seat-a", ClaimOptions{
		ForRef: "BLI-3836-001",
	})
	require.NoError(t, err)
	assert.True(t, res.Claimed)

	updated, err := store.Read(ctx, sec, "ATK-3836-001")
	require.NoError(t, err)
	assert.Equal(t, "BLI-3836-001", updated["for_ref"])
	relRefs, _ := updated[objects.FieldKeyRelatedObjectRefs].([]string)
	assert.Empty(t, relRefs)
}
