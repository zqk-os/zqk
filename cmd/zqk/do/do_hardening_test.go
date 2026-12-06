package do

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

func TestRenderDoSummary_NilResultIsNoOp(t *testing.T) {
	t.Parallel()

	cmd := &cobra.Command{}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	renderDoSummary(cmd, nil)
	assert.Empty(t, buf.String())
}
