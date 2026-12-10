package paths

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsAgentWorktreePath_RejectsSiblingTmpPrefix(t *testing.T) {
	t.Parallel()

	assert.True(t, IsAgentWorktreePath("/tmp/ATK-123"))
	assert.False(t, IsAgentWorktreePath("/tmpevil/ATK-123"))
	assert.False(t, IsAgentWorktreePath("/private/tmpevil/ATK-123"))
	assert.False(t, IsAgentWorktreePath("/var/tmpevil/ATK-123"))
}
