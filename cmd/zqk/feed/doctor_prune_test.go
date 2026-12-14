package feed

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewDoctorCmd_ExposesStaleAwaitExpiryFlags(t *testing.T) {
	cmd := NewDoctorCmd()
	assert.NotNil(t, cmd.Flags().Lookup("prune-stale-awaits"))
	assert.NotNil(t, cmd.Flags().Lookup("auto-expire"))
	assert.NotNil(t, cmd.Flags().Lookup("stale-threshold"))
	assert.NotNil(t, cmd.Flags().Lookup("auto-expire-ttl"))
	assert.NotNil(t, cmd.Flags().Lookup("dry-run"))
}
