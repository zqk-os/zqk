package system

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateSafeCommand_RejectsSiblingPrefixPathEscape(t *testing.T) {
	t.Parallel()

	// Sibling directory sharing the projectRoot prefix must be rejected.
	err := ValidateSafeCommand("zqk system check /tmp/proj-evil/target", "/tmp/proj")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "outside project boundary")

	// Exact projectRoot and child paths remain allowed.
	assert.NoError(t, ValidateSafeCommand("zqk system check /tmp/proj", "/tmp/proj"))
	assert.NoError(t, ValidateSafeCommand("zqk system check /tmp/proj/sub", "/tmp/proj"))
}
