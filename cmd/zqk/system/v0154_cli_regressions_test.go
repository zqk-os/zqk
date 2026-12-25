package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/entitlements"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func runIsolatedSystemCmd(t *testing.T, root string, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs(args)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	err := cmd.ExecuteContext(ctx)
	return buf.String(), err
}

func useCommunityEntitlementsForTest(t *testing.T) {
	t.Helper()
	prior := entitlements.CurrentCheckerForTest()
	t.Cleanup(func() {
		entitlements.RegisterChecker(prior)
	})
	t.Setenv(brand.DefaultEnvPrefix+"_LICENSE_KEY", "")
	t.Setenv("HOME", t.TempDir())
	entitlements.RegisterChecker(&entitlements.CommunityChecker{})
}

func prepareIsolatedEvolveProject(t *testing.T, kind string) string {
	t.Helper()
	useCommunityEntitlementsForTest(t)

	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            kind,
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() {
		assert.NoError(t, projecttemp.RunIsolatedRootStrip(project.Root))
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	t.Chdir(project.Root)
	return project.Root
}

func setupTempProjectEnvRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	return root
}

func setupTempStandardConfigRoot(t *testing.T, projectName string) string {
	t.Helper()
	root := setupTempProjectEnvRoot(t)
	dataDir := filepath.Join(root, paths.ProjectDataDir)
	require.NoError(t, fileutil.MkdirAll(dataDir, paths.DirPerm755))
	require.NoError(t, writeProjectConfigFiles(dataDir, projectName, "standard", true))
	return root
}

func TestEvolveCmd_RegistersFlagsAndRunsOnFreshProject(t *testing.T) {
	root := prepareIsolatedEvolveProject(t, "cmd.system.evolve.fresh")

	cmd := NewEvolveCmd()
	expectedDefaults := map[string]string{
		"max-complexity": "15",
		"limit":          "3",
		"dry-run":        "false",
		"systems-only":   "false",
		"brand-only":     "false",
		"autonomous":     "false",
		"output-path":    "",
	}
	for name, wantDef := range expectedDefaults {
		flag := cmd.Flags().Lookup(name)
		require.NotNilf(t, flag, "expected flag %q to be registered on system evolve", name)
		assert.Equalf(t, wantDef, flag.DefValue, "unexpected default for flag %q", name)
	}

	out, err := runIsolatedSystemCmd(t, root, NewEvolveCmd(), "--dry-run")
	require.NoError(t, err, "system evolve --dry-run must succeed on fresh community project: %s", out)
	assert.Contains(t, out, "Scanning codebase for AST entities with complexity > 15")
	assert.True(t, strings.Contains(out, "Dry run complete") || strings.Contains(out, "No evolution candidates found"),
		"unexpected evolve --dry-run output:\n%s", out)
	if strings.Contains(out, "Selection limit:") {
		assert.Contains(t, out, "Selection limit: 3")
	}
}

func TestEvolveCmd_InvalidFlagFailsClosed(t *testing.T) {
	root := prepareIsolatedEvolveProject(t, "cmd.system.evolve.negative")

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "unknown_flag",
			args:    []string{"--nonexistent-flag"},
			wantErr: "unknown flag",
		},
		{
			name:    "non_integer_limit",
			args:    []string{"--limit", "notanint"},
			wantErr: "invalid argument",
		},
		{
			name:    "zero_limit",
			args:    []string{"--limit", "0", "--dry-run"},
			wantErr: "--limit must be greater than 0",
		},
		{
			name:    "negative_limit",
			args:    []string{"--limit", "-2", "--dry-run"},
			wantErr: "--limit must be greater than 0",
		},
		{
			name:    "negative_max_complexity",
			args:    []string{"--max-complexity", "-1", "--dry-run"},
			wantErr: "--max-complexity must be >= 0",
		},
		{
			name:    "community_entitlement_exceeded",
			args:    []string{"--limit", "4", "--dry-run"},
			wantErr: "community tier is limited to 3",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runIsolatedSystemCmd(t, root, NewEvolveCmd(), tc.args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestConfigGet_FreshProjectErrorLogOutput(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{
			name: "standard_init_config",
			setup: func(t *testing.T) string {
				return setupTempStandardConfigRoot(t, "fresh-standard")
			},
		},
		{
			name: "lite_init_config",
			setup: func(t *testing.T) string {
				root := setupTempProjectEnvRoot(t)
				written, err := ensureLiteProjectConfig(root, true)
				require.NoError(t, err)
				require.True(t, written)
				return root
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.setup(t)
			out, err := runIsolatedSystemCmd(t, root, NewConfigGetCmd(), "logging.error_log_output")
			require.NoError(t, err, "config-get logging.error_log_output failed: %s", out)
			assert.Equal(t, "combined", strings.TrimSpace(out))
		})
	}
}

func TestConfigGet_NegativeBoundaries(t *testing.T) {
	t.Run("fresh_project_bad_keys_and_arity", func(t *testing.T) {
		root := setupTempStandardConfigRoot(t, "fresh-neg")

		cases := []struct {
			name    string
			args    []string
			wantErr string
		}{
			{
				name:    "unknown_key",
				args:    []string{"logging.missing_setting"},
				wantErr: "key not found or not a string",
			},
			{
				name:    "non_string_map_key",
				args:    []string{"logging"},
				wantErr: "key not found or not a string",
			},
			{
				name:    "non_string_bool_key",
				args:    []string{"cache.enabled"},
				wantErr: "key not found or not a string",
			},
			{
				name:    "missing_arg",
				args:    nil,
				wantErr: "usage: config-get <key>",
			},
			{
				name:    "extra_args",
				args:    []string{"logging.error_log_output", "extra"},
				wantErr: "usage: config-get <key>",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := runIsolatedSystemCmd(t, root, NewConfigGetCmd(), tc.args...)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			})
		}
	})

	t.Run("missing_project_config_file", func(t *testing.T) {
		emptyRoot := setupTempProjectEnvRoot(t)

		_, err := runIsolatedSystemCmd(t, emptyRoot, NewConfigGetCmd(), "logging.error_log_output")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no project config file found")
	})
}
