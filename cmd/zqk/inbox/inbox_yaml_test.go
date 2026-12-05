package inbox

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	clictx "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"gopkg.in/yaml.v3"
)

func TestInboxList_YAMLFormat(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	mockStore := &cycle102MockStorageProvider{
		listFunc: func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{
				Objects: []map[string]any{
					{
						objects.FieldKeyID:            "AGI-YAML-001",
						objects.FieldKeyStatus:        "pending",
						objects.FieldKeyTargetPersona: "PER-COMMUNITY-TPM",
						objects.FieldKeySourceSession: "sess-yaml-1",
						objects.FieldKeyInstruction:   "Verify YAML output parity",
						objects.FieldKeyCreatedAt:     "2026-12-05T20:00:00Z",
					},
				},
			}, nil
		},
	}

	cmd := NewListCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)

	cliCtx := &cli.Context{
		Context: &clictx.Context{
			ProjectRoot: proj.Root,
			Profile:     "debug",
			Format:      string(cli.FormatYAML),
		},
		Format: cli.FormatYAML,
	}
	cli.SetContext(cmd, cliCtx)

	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	ctx = cli.WithStorageProvider(ctx, mockStore)
	cmd.SetContext(ctx)

	require.NoError(t, cmd.RunE(cmd, []string{}))

	var parsed []map[string]any
	require.NoError(t, yaml.Unmarshal(buf.Bytes(), &parsed))
	require.Len(t, parsed, 1)
	assert.Equal(t, "AGI-YAML-001", parsed[0][objects.FieldKeyID])
	assert.Equal(t, "pending", parsed[0][objects.FieldKeyStatus])
}
