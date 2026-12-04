package object

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidatePromoteReadbackStatus_NoOpFailsClosed_1506(t *testing.T) {
	t.Parallel()

	// Unchanged status after update must fail closed, never report "from X to X" success.
	err := validatePromoteReadbackStatus("POL-TEST-1506", "originated", "draft", "originated")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not persist")
	assert.Contains(t, err.Error(), "originated")
	assert.Contains(t, err.Error(), "draft")

	// Case-insensitive whitespace-trimmed identity must also fail closed.
	err = validatePromoteReadbackStatus("POL-TEST-1506", "originated", "draft", " ORIGINATED ")
	require.Error(t, err)

	// Genuine forward transition passes cleanly.
	assert.NoError(t, validatePromoteReadbackStatus("POL-TEST-1506", "originated", "draft", "draft"))
	assert.NoError(t, validatePromoteReadbackStatus("POL-TEST-1506", "draft", "under_review", "under_review"))
	assert.NoError(t, validatePromoteReadbackStatus("POL-TEST-1506", "under_review", "active", "active"))
}
