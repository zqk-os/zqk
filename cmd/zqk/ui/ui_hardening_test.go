package ui

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestUICmd_WebRejectsOutOfRangeExplicitPort(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.ui.hardening",
	})

	for _, badPort := range []string{"65536", "70000"} {
		cmd := NewUICmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		cmd.SetArgs([]string{"--web", "--port", badPort})

		err := cmd.Execute()
		require.Error(t, err, "port %s should fail closed", badPort)
		assert.Contains(t, err.Error(), "must be <= 65535")
	}
}
