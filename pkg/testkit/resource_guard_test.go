package testkit

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestComputeHostFriendlyProcs(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 1, ComputeHostFriendlyProcs(0))
	assert.Equal(t, 1, ComputeHostFriendlyProcs(1))
	assert.Equal(t, 1, ComputeHostFriendlyProcs(2))
	assert.Equal(t, 2, ComputeHostFriendlyProcs(4))
	assert.Equal(t, 4, ComputeHostFriendlyProcs(8))
	assert.Equal(t, 4, ComputeHostFriendlyProcs(16))
	assert.Equal(t, 4, ComputeHostFriendlyProcs(32))
}
