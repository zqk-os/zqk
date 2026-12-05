package explain

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/acronyms"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/testkit"
	"gopkg.in/yaml.v3"
)

func TestExplainCmd_YAMLFormat(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	secCtx := pkgctx.NewSystemSecurityContext()
	synced, err := acronyms.SyncToKernel(t.Context(), secCtx, proj.FileStorage)
	require.NoError(t, err)
	require.Greater(t, synced, 0)

	t.Run("single acronym YAML", func(t *testing.T) {
		cmd := NewExplainCmd()
		var buf bytes.Buffer
		ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
		cmd.SetArgs([]string{"BLI", "--format", "yaml"})

		require.NoError(t, cmd.ExecuteContext(ctx))

		var got acronyms.Acronym
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &got))
		assert.Equal(t, "BLI", got.Code)
		assert.Equal(t, "Backlog Item", got.FullName)
	})

	t.Run("list all acronyms YAML", func(t *testing.T) {
		cmd := NewExplainCmd()
		var buf bytes.Buffer
		ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
		cmd.SetArgs([]string{"--format", "yml"})

		require.NoError(t, cmd.ExecuteContext(ctx))

		var got []acronyms.Acronym
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &got))
		assert.NotEmpty(t, got)
	})
}
