package explain

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestAuditExplainFiles(t *testing.T) {
	auditor := qa.NewASTAuditor()
	violations, err := auditor.AuditFile("explain.go")
	require.NoError(t, err)
	for _, v := range violations {
		if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
			t.Errorf("explain.go prohibited violation [%s] %s at line %d: %s",
				v.Severity, v.Type, v.Pos.Line, v.Message)
		}
	}

	raw, readErr := fileutil.ReadFile("explain.go")
	require.NoError(t, readErr)
	assert.NotContains(t, string(raw), "'zqk explain'",
		"explain.go must use paths.CLIUsage instead of hardcoded CLI executable literals")
}

func TestExplainCmd_FailClosedDiagnosticsWithCLIUsage(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})

	cases := []struct {
		name      string
		args      []string
		wantError string
		wantHint  string
	}{
		{
			name:      "invalid format",
			args:      []string{"--format", "xml"},
			wantError: `unsupported --format "xml"`,
			wantHint:  paths.CLIUsage("explain", "--format", "json"),
		},
		{
			name:      "unknown vocabulary scheme",
			args:      []string{"--scheme", "VOC-DOES-NOT-EXIST"},
			wantError: `unknown vocabulary scheme "VOC-DOES-NOT-EXIST"`,
			wantHint:  paths.CLIUsage("explain"),
		},
		{
			name:      "empty whitespace query",
			args:      []string{"   "},
			wantError: "acronym query must not be empty",
			wantHint:  paths.CLIUsage("explain", "<acronym>"),
		},
		{
			name:      "unknown acronym",
			args:      []string{"TOTALLY_UNKNOWN_XYZ"},
			wantError: `unknown kernel acronym "TOTALLY_UNKNOWN_XYZ"`,
			wantHint:  paths.CLIUsage("explain"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewExplainCmd()
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			baseCtx := pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
			baseCtx = pkgctx.WithSecurityContext(baseCtx, pkgctx.NewSystemSecurityContext())
			cmd.SetContext(cli.WithStorageProvider(baseCtx, proj.FileStorage))
			cctx := cli.ContextForProjectRoot(proj.Root)
			cli.SetContext(cmd, cctx)
			cmd.SetArgs(tc.args)

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantError)
			assert.Contains(t, err.Error(), tc.wantHint)
			assert.Empty(t, stdout.String(), "fail-closed error must not emit partial stdout")
		})
	}
}
