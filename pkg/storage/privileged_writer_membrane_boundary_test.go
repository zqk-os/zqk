package storage

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsGlobalTempSocket_RejectsSiblingPrefix(t *testing.T) {
	t.Parallel()

	assert.True(t, isGlobalTempSocket("/tmp/zqk-pw.sock"))
	assert.True(t, isGlobalTempSocket("/var/tmp/zqk-pw.sock"))
	assert.True(t, isGlobalTempSocket("/private/tmp/zqk-pw.sock"))

	// Sibling directories sharing "/tmp" prefix must not be misclassified as global temp sockets.
	assert.False(t, isGlobalTempSocket("/tmpevil/zqk-pw.sock"))
	assert.False(t, isGlobalTempSocket("/var/tmpevil/zqk-pw.sock"))
	assert.False(t, isGlobalTempSocket("/private/tmpevil/zqk-pw.sock"))
}
