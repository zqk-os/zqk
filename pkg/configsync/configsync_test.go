package configsync

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type customStubValidator struct {
	name    string
	finding Finding
}

func (c customStubValidator) Name() string         { return c.name }
func (c customStubValidator) ConfigSource() string { return "config/custom.yaml" }
func (c customStubValidator) TruthSource() string  { return "custom registry" }
func (c customStubValidator) Validate(_ context.Context, _ string) ([]Finding, error) {
	return []Finding{c.finding}, nil
}

func TestRegistry_Extensibility(t *testing.T) {
	t.Parallel()

	reg := NewRegistry()
	reg.Register(nil) // nil must be ignored safely
	assert.Empty(t, reg.Validators())

	// Adding a brand-new validator requires only one Register() call and zero runner changes.
	reg.Register(customStubValidator{
		name: "custom_check",
		finding: Finding{
			Kind:    FindingOrphan,
			File:    "config/custom.yaml",
			Line:    12,
			Entry:   "stale_key",
			Message: "stale_key has no target",
		},
	})

	require.Len(t, reg.Validators(), 1)
	findings, err := reg.RunAll(context.Background(), t.TempDir())
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, "custom_check", findings[0].Validator)
	assert.Equal(t, SeverityError, findings[0].Severity)
	assert.True(t, HasErrors(findings))
	assert.Contains(t, findings[0].String(), "config/custom.yaml:12")
}

func TestRegistry_ContextCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	reg := NewRegistry()
	reg.Register(customStubValidator{name: "canceled_check"})
	_, err := reg.RunAll(ctx, t.TempDir())
	assert.ErrorIs(t, err, context.Canceled)
}

func buildTestRootCommand() *cobra.Command {
	root := &cobra.Command{Use: "zqk"}

	sys := &cobra.Command{Use: "system", Short: "System commands"}
	sys.AddCommand(&cobra.Command{Use: "check", Short: "Check system"})
	sys.AddCommand(&cobra.Command{Use: "doctor", Short: "Doctor diagnostics"})

	obj := &cobra.Command{Use: "object", Short: "Object commands"}
	obj.AddCommand(&cobra.Command{Use: "get", Short: "Get object"})
	obj.AddCommand(&cobra.Command{Use: "delete", Short: "Delete object"})
	obj.AddCommand(&cobra.Command{Use: "inspect", Short: "Inspect object"})

	grepCmd := &cobra.Command{Use: "grep", Aliases: []string{"zgrep"}, Short: "Search code"}

	root.AddCommand(sys, obj, grepCmd)
	return root
}

func writeFileInTemp(t *testing.T, root, relPath, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(relPath))
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
	require.NoError(t, fileutil.WriteStandardFile(full, []byte(content)))
}

func TestCommandTimeoutsValidator_OrphanWithFileAndLine(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	timeoutsYAML := `default_max: 4h
rules:
  - pattern: "system check"
    timeout: 2m
  - pattern: "system removed-command"
    timeout: 5m
`
	writeFileInTemp(t, tmp, filepath.Join(paths.ConfigDir, paths.CommandTimeoutsConfigFile), timeoutsYAML)

	v := NewCommandTimeoutsValidator(buildTestRootCommand(), []string{"system check"}, true)
	findings, err := v.Validate(context.Background(), tmp)
	require.NoError(t, err)
	require.Len(t, findings, 1)

	f := findings[0]
	assert.Equal(t, FindingOrphan, f.Kind)
	assert.Equal(t, SeverityError, f.Severity)
	assert.Equal(t, "config/command_timeouts.yaml", f.File)
	assert.Equal(t, 5, f.Line)
	assert.Equal(t, "system removed-command", f.Entry)
	assert.Contains(t, f.String(), "config/command_timeouts.yaml:5")
}

func TestCommandTimeoutsValidator_ShadowedAndDuplicatePatterns(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	timeoutsYAML := `default_max: 4h
rules:
  - pattern: "grep"
    timeout: 2m
  - pattern: "zgrep"
    timeout: 5m
  - pattern: "grep"
    timeout: 3m
`
	writeFileInTemp(t, tmp, filepath.Join(paths.ConfigDir, paths.CommandTimeoutsConfigFile), timeoutsYAML)

	v := NewCommandTimeoutsValidator(buildTestRootCommand(), []string{}, true)
	findings, err := v.Validate(context.Background(), tmp)
	require.NoError(t, err)
	require.Len(t, findings, 2)

	// "zgrep" at line 5 is shadowed by earlier substring pattern "grep" at line 3.
	assert.Equal(t, FindingShadowed, findings[0].Kind)
	assert.Equal(t, SeverityError, findings[0].Severity)
	assert.Equal(t, 5, findings[0].Line)
	assert.Equal(t, "zgrep", findings[0].Entry)
	assert.Contains(t, findings[0].Message, "shadowed")

	// Second "grep" at line 7 is a duplicate of line 3.
	assert.Equal(t, FindingShadowed, findings[1].Kind)
	assert.Equal(t, SeverityError, findings[1].Severity)
	assert.Equal(t, 7, findings[1].Line)
	assert.Equal(t, "grep", findings[1].Entry)
	assert.Contains(t, findings[1].Message, "duplicate")
}

func TestCommandTimeoutsValidator_MissingRequiredModelCommand(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	timeoutsYAML := `default_max: 4h
rules:
  - pattern: "system check"
    timeout: 2m
`
	writeFileInTemp(t, tmp, filepath.Join(paths.ConfigDir, paths.CommandTimeoutsConfigFile), timeoutsYAML)

	root := buildTestRootCommand()
	// Add a brand-new model-calling command with no timeout rule and no built-in default.
	modelCmd := &cobra.Command{
		Use:   "ask-llm",
		Short: "Invoke an LLM directly",
		Annotations: map[string]string{
			AnnotationTimeoutClass: "model",
		},
	}
	root.AddCommand(modelCmd)

	v := NewCommandTimeoutsValidator(root, []string{"system check"}, true)
	findings, err := v.Validate(context.Background(), tmp)
	require.NoError(t, err)
	require.Len(t, findings, 1)

	f := findings[0]
	assert.Equal(t, FindingMissing, f.Kind)
	assert.Equal(t, SeverityError, f.Severity)
	assert.Equal(t, "ask-llm", f.Entry)
	assert.Contains(t, f.Message, "no timeout rule")
}

func TestCommandTimeoutsValidator_MissingFileWhenRequired(t *testing.T) {
	t.Parallel()

	v := NewCommandTimeoutsValidator(buildTestRootCommand(), []string{}, true)
	findings, err := v.Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, FindingMissing, findings[0].Kind)
	assert.Equal(t, SeverityError, findings[0].Severity)
}

func TestSchedulerJobTypesValidator_OrphanMissingAndDuplicate(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	specYAML := `fields:
  job_type:
    validation:
      enum:
        - maintenance
        - maintenance
        - nonexistent_bogus_job
`
	relSpec := filepath.Join(paths.ProcessInternalObjectSpecsDir, "kernel", "scheduler_job.yaml")
	writeFileInTemp(t, tmp, relSpec, specYAML)

	v := NewSchedulerJobTypesValidator(true)
	findings, err := v.Validate(context.Background(), tmp)
	require.NoError(t, err)

	var sawDup, sawOrphan, sawMissing bool
	for _, f := range findings {
		switch {
		case f.Kind == FindingShadowed && f.Entry == "maintenance" && f.Line == 6:
			sawDup = true
		case f.Kind == FindingOrphan && f.Entry == "nonexistent_bogus_job" && f.Line == 7:
			sawOrphan = true
		case f.Kind == FindingMissing && f.Entry == "run_wrapper":
			sawMissing = true
		}
	}
	assert.True(t, sawDup, "expected duplicate job_type finding at line 6")
	assert.True(t, sawOrphan, "expected orphan job_type finding at line 7")
	assert.True(t, sawMissing, "expected missing compiled job_type finding")
}

func TestProviderPresetsValidator_OrphanConfigReference(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	cfgYAML := `project:
  name: test
llm:
  provider: unknown-ghost-provider
`
	writeFileInTemp(t, tmp, filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName), cfgYAML)

	v := NewProviderPresetsValidator()
	findings, err := v.Validate(context.Background(), tmp)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, FindingOrphan, findings[0].Kind)
	assert.Equal(t, 4, findings[0].Line)
	assert.Equal(t, "unknown-ghost-provider", findings[0].Entry)
}

func TestMatrixDimensionsValidator_WithAndWithoutPolicies(t *testing.T) {
	t.Parallel()

	// Empty project with no policy dir -> 0 warnings, 0 errors.
	v := NewMatrixDimensionsValidator(false)
	findings, err := v.Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	assert.Empty(t, findings)

	// Project with scripts/default_policies containing all 6 matrix policies -> 0 findings.
	tmp := t.TempDir()
	for _, id := range []string{
		"POL-CODE-HARDCODING-001",
		"POL-CODE-EFFPERF-001",
		"POL-CODE-ERRHYG-001",
		"POL-CODE-CONCURRENCY-001",
		"POL-CODE-SECOBS-001",
		"POL-CODE-DOCSIG-001",
	} {
		writeFileInTemp(t, tmp, filepath.Join("scripts", "default_policies", strings.ToLower(id)+".yaml"), "id: "+id+"\n")
	}
	findings, err = v.Validate(context.Background(), tmp)
	require.NoError(t, err)
	assert.Empty(t, findings)
}

func TestCommandHelpValidator_UnregisteredGroupAndMissingShort(t *testing.T) {
	t.Parallel()

	root := &cobra.Command{Use: "zqk"}
	root.AddCommand(&cobra.Command{Use: "orphan-group", GroupID: "missing_group", Short: "bad group"})
	root.AddCommand(&cobra.Command{Use: "no-help"})

	v := NewCommandHelpValidator(root)
	findings, err := v.Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	require.Len(t, findings, 2)

	// Cobra sorts subcommands alphabetically: "no-help" before "orphan-group".
	assert.Equal(t, FindingMissing, findings[0].Kind)
	assert.Equal(t, SeverityWarn, findings[0].Severity)
	assert.Equal(t, FindingOrphan, findings[1].Kind)
	assert.Equal(t, SeverityError, findings[1].Severity)
}

func TestMCPExposureValidator_OrphanAndShadowed(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	mcpYAML := `mcp_server:
  exposed_commands:
    - "object *"
    - "object get"
    - "system nonexistent"
`
	relMCP := filepath.Join(paths.ProjectDataDir, paths.MCPDir, paths.MCPConfigFile)
	writeFileInTemp(t, tmp, relMCP, mcpYAML)

	v := NewMCPExposureValidator(buildTestRootCommand(), true)
	findings, err := v.Validate(context.Background(), tmp)
	require.NoError(t, err)
	require.Len(t, findings, 2)

	assert.Equal(t, FindingShadowed, findings[0].Kind)
	assert.Equal(t, 4, findings[0].Line)
	assert.Equal(t, "object get", findings[0].Entry)

	assert.Equal(t, FindingOrphan, findings[1].Kind)
	assert.Equal(t, 5, findings[1].Line)
	assert.Equal(t, "system nonexistent", findings[1].Entry)
}
