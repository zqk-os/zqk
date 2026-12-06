package demo

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestRunDemoExecution_FlagErrorAndPositionalArg(t *testing.T) {
	// Bare command without registered flags triggers FlagBag error path.
	bare := &cobra.Command{Use: "demo"}
	require.Error(t, runDemoExecution(bare, nil))

	// Positional arg overrides --step flag.
	cmd := NewDemoCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--non-interactive", "--speed", "fast", "ast"})
	require.NoError(t, cmd.Execute())
}
