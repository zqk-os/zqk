package overseer_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
)

func TestOverseerMultiRootLabelsAndScopedCleanup_1503(t *testing.T) {
	t.Parallel()

	rootA := "/tmp/zqk-project-alpha"
	rootB := "/tmp/zqk-project-beta"

	labelA := overseer.OverseerUnitLabel(rootA)
	labelB := overseer.OverseerUnitLabel(rootB)

	assert.NotEqual(t, labelA, labelB, "distinct project roots must receive distinct overseer unit labels")
	assert.True(t, overseer.IsOverseerLabel(labelA))
	assert.True(t, overseer.IsOverseerLabel(labelB))
	assert.True(t, overseer.IsOverseerLabel(overseer.OverseerLaunchAgentLabel))
	assert.False(t, overseer.IsOverseerLabel("com.zqk.scheduler."+overseer.RootID(rootA)))

	// Overseer units (own or peer) are NEVER cleaned as legacy agents.
	assert.False(t, overseer.ShouldCleanLegacyPlistForRoot(labelA, rootA, rootA))
	assert.False(t, overseer.ShouldCleanLegacyPlistForRoot(labelB, rootB, rootA))
	assert.False(t, overseer.ShouldCleanLegacyPlistForRoot(overseer.OverseerLaunchAgentLabel, rootB, rootA))

	// Legacy scheduler/privileged-writer units for the SAME root are cleaned.
	assert.True(t, overseer.ShouldCleanLegacyPlistForRoot("com.zqk.scheduler."+overseer.RootID(rootA), rootA, rootA))
	assert.True(t, overseer.ShouldCleanLegacyPlistForRoot("com.zqk.privileged-writer."+overseer.RootID(rootA), rootA, rootA))

	// Legacy units belonging to a PEER root are strictly preserved.
	assert.False(t, overseer.ShouldCleanLegacyPlistForRoot("com.zqk.scheduler."+overseer.RootID(rootB), rootB, rootA))
	assert.False(t, overseer.ShouldCleanLegacyPlistForRoot("com.zqk.privileged-writer."+overseer.RootID(rootB), rootB, rootA))
	assert.False(t, overseer.ShouldCleanLegacyPlistForRoot("com.zqk.mesh.seat-worker."+overseer.RootID(rootB)+".peer-1", rootB, rootA))
}
