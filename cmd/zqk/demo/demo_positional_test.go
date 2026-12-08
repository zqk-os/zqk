package demo

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	demopkg "github.com/zqk-os/zqk/pkg/demo"
)

func TestDemoCmd_PositionalStepArgOverridesFlag(t *testing.T) {
	cmd := NewDemoCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{"ast", "--non-interactive", "--speed=instant"})

	err := cmd.Execute()
	require.NoError(t, err)

	output := outBuf.String()
	assert.Contains(t, output, demopkg.SceneNameAST)
	assert.NotContains(t, output, demopkg.SceneNameVDS)
}

func TestRunDemoExecution_MissingFlagsReturnsError(t *testing.T) {
	bareCmd := &cobra.Command{Use: "demo"}
	err := runDemoExecution(bareCmd, nil)
	require.Error(t, err)
}
