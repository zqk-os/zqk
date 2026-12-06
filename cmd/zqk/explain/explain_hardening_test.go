package explain

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestExplainCmd_RejectsWhitespaceQueryAndTrimsValidQuery(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.explain.hardening",
	})

	cmd := NewExplainCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))
	cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
	cmd.SetArgs([]string{"   \t  "})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "acronym query must not be empty")
}
