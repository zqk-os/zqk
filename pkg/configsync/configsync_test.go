package configsync

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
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

type failingStubValidator struct {
	name string
	err  error
}

func (f failingStubValidator) Name() string         { return f.name }
func (f failingStubValidator) ConfigSource() string { return "config/fail.yaml" }
func (f failingStubValidator) TruthSource() string  { return "stub" }
func (f failingStubValidator) Validate(_ context.Context, _ string) ([]Finding, error) {
	return nil, f.err
}

func TestRegistry_NilAndDefaultAndGutCheckRegistries(t *testing.T) {
	t.Parallel()

	var nilReg *Registry
	nilReg.Register(customStubValidator{name: "ignored"})
	assert.Nil(t, nilReg.Validators())
	_, err := nilReg.RunAll(context.Background(), t.TempDir())
	require.Error(t, err)

	// RunAll with nil context should default to Background and propagate validator error.
	reg := NewRegistry()
	boom := errors.New("boom")
	reg.Register(failingStubValidator{name: "boom_validator", err: boom})
	//nolint:staticcheck // SA1012: explicitly verifying nil-context fallback behavior in RunAll.
	_, err = reg.RunAll(nil, t.TempDir())
	require.ErrorIs(t, err, boom)
	assert.Contains(t, err.Error(), "boom_validator")

	assert.False(t, HasErrors(nil))
	assert.False(t, HasErrors([]Finding{{Severity: SeverityWarn, Message: "advisory"}}))

	// Finding.String formatting without File and with File without Line.
	noFile := Finding{Validator: "v", Kind: FindingMissing, Severity: SeverityWarn, Message: "msg"}
	assert.Equal(t, "[WARN] (v/missing): msg", noFile.String())
	fileOnly := Finding{Validator: "v", Kind: FindingOrphan, Severity: SeverityError, File: "a.yaml", Message: "m"}
	assert.Equal(t, "[ERROR] a.yaml (v/orphan): m", fileOnly.String())

	// Default and InitGutCheck registries wire all 7 adapters with non-empty metadata.
	root := buildTestRootCommand()
	defReg := NewDefaultRegistry(Options{RootCommand: root})
	require.Len(t, defReg.Validators(), 7)
	for _, v := range defReg.Validators() {
		assert.NotEmpty(t, v.Name())
		assert.NotEmpty(t, v.ConfigSource())
		assert.NotEmpty(t, v.TruthSource())
	}

	gutReg := NewInitGutCheckRegistry(Options{RootCommand: root})
	require.Len(t, gutReg.Validators(), 7)
	findings, err := gutReg.RunAll(context.Background(), t.TempDir())
	require.NoError(t, err)
	assert.True(t, HasErrors(findings))
}

func TestYAMLHelpers_ErrorAndBoundaryPaths(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	// Optional missing returns nil, nil, nil.
	data, findings, err := readConfigOrMissing(tmp, "config/absent.yaml", "test", "cfg", false)
	require.NoError(t, err)
	assert.Nil(t, data)
	assert.Nil(t, findings)

	// Directory in place of file triggers non-NotExist read error.
	dirRel := "config/is_dir.yaml"
	require.NoError(t, fileutil.EnsureDir(filepath.Join(tmp, filepath.FromSlash(dirRel))))
	_, _, err = readConfigOrMissing(tmp, dirRel, "test", "cfg", true)
	require.Error(t, err)

	// parseYAMLRootNode: invalid YAML returns error, empty YAML returns nil, nil.
	_, err = parseYAMLRootNode([]byte(":::invalid: [yaml"))
	require.Error(t, err)
	root, err := parseYAMLRootNode([]byte(""))
	require.NoError(t, err)
	assert.Nil(t, root)

	// findYAMLMappingValue: nil node, non-mapping node, missing key.
	assert.Nil(t, findYAMLMappingValue(nil, "k"))
	seqNode := &yaml.Node{Kind: yaml.SequenceNode}
	assert.Nil(t, findYAMLMappingValue(seqNode, "k"))
	mapRoot, err := parseYAMLRootNode([]byte("a: 1\n"))
	require.NoError(t, err)
	assert.Nil(t, findYAMLMappingValue(mapRoot, "missing"))
	assert.NotNil(t, findYAMLMappingValue(mapRoot, "a"))
}

func TestCommandHelpValidator_CollisionsGroupsNilAndCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewCommandHelpValidator(buildTestRootCommand()).Validate(ctx, t.TempDir())
	require.ErrorIs(t, err, context.Canceled)

	findings, err := NewCommandHelpValidator(nil).Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	assert.Empty(t, findings)

	root := &cobra.Command{Use: "zqk"}
	root.AddGroup(&cobra.Group{ID: "core", Title: "Core"})
	// "alpha" has alias "beta" and "shared" -> later "beta" collides with alias "beta".
	root.AddCommand(&cobra.Command{
		Use:     "alpha",
		Aliases: []string{"beta", "shared"},
		GroupID: "core",
		Long:    "Long help suffices when Short is empty",
	})
	// "beta" collides with earlier alias "beta", and its alias "alpha" collides with seenNames["alpha"],
	// and its alias "shared" collides with seenAliases["shared"].
	root.AddCommand(&cobra.Command{
		Use:     "beta",
		Aliases: []string{"alpha", "shared"},
		GroupID: "core",
		Short:   "Beta command",
	})
	// Duplicate subcommand name "dup" twice.
	root.AddCommand(&cobra.Command{Use: "dup", Short: "first dup"})
	root.AddCommand(&cobra.Command{Use: "dup", Short: "second dup"})
	// Hidden command with no Short/Long should produce zero missing-help findings.
	root.AddCommand(&cobra.Command{Use: "secret", Hidden: true})

	findings, err = NewCommandHelpValidator(root).Validate(context.Background(), t.TempDir())
	require.NoError(t, err)

	var sawDupName, sawNameAlias, sawAliasName, sawAliasAlias bool
	for _, f := range findings {
		switch {
		case f.Kind == FindingShadowed && strings.Contains(f.Message, "duplicate subcommand name"):
			sawDupName = true
		case f.Kind == FindingShadowed && strings.Contains(f.Message, "collides with alias on"):
			if strings.HasPrefix(f.Message, "command name") {
				sawNameAlias = true
			} else if strings.HasPrefix(f.Message, "alias") {
				sawAliasAlias = true
			}
		case f.Kind == FindingShadowed && strings.Contains(f.Message, "collides with subcommand"):
			sawAliasName = true
		}
	}
	assert.True(t, sawDupName, "expected duplicate subcommand finding")
	assert.True(t, sawNameAlias, "expected command-name vs alias collision finding")
	assert.True(t, sawAliasName, "expected alias vs subcommand-name collision finding")
	assert.True(t, sawAliasAlias, "expected alias vs alias collision finding")
}

func TestCommandSpecsValidator_BaselineMissingAndOrphan(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	specsRel := filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir)
	writeFileInTemp(t, tmp, filepath.Join(specsRel, "orphan_cmd.yaml"), "name: orphan_cmd\ncommand: orphan-cmd\n")

	baseline := clipkg.CommandSpecCoverageBaseline{
		CommandsWithoutSpecs: []string{},
		SpecsWithoutCommands: []string{},
	}
	rawBaseline, err := json.Marshal(baseline)
	require.NoError(t, err)
	writeFileInTemp(t, tmp, filepath.Join(paths.ProjectDataDir, "cli", "command_spec_coverage_baseline.json"), string(rawBaseline))

	root := &cobra.Command{Use: "zqk"}
	root.AddCommand(&cobra.Command{Use: "live-cmd", Short: "Live command"})

	v := NewCommandSpecsValidator(root, false)
	findings, err := v.Validate(context.Background(), tmp)
	require.NoError(t, err)

	var sawMissing, sawOrphan bool
	for _, f := range findings {
		if f.Kind == FindingMissing && f.Entry == "live-cmd" {
			sawMissing = true
		}
		if f.Kind == FindingOrphan && strings.Contains(f.Entry, "orphan_cmd.yaml") {
			sawOrphan = true
		}
	}
	assert.True(t, sawMissing, "expected missing spec finding for live-cmd, got %+v", findings)
	assert.True(t, sawOrphan, "expected orphan spec finding for orphan-cmd, got %+v", findings)
}

func TestCommandTimeoutsValidator_PlaceholdersBuiltinsAndFailClosed(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewCommandTimeoutsValidator(nil, nil, false).Validate(ctx, t.TempDir())
	require.ErrorIs(t, err, context.Canceled)

	// Optional missing file returns nil, nil; default required commands populated when nil.
	vDefault := NewCommandTimeoutsValidator(nil, nil, false)
	assert.Equal(t, DefaultRequiredTimeoutCommands(), vDefault.requiredCommands)
	findings, err := vDefault.Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	assert.Empty(t, findings)

	// Invalid YAML returns parse error.
	tmpBad := t.TempDir()
	relTimeouts := filepath.Join(paths.ConfigDir, paths.CommandTimeoutsConfigFile)
	writeFileInTemp(t, tmpBad, relTimeouts, "rules: [broken\n")
	_, err = NewCommandTimeoutsValidator(nil, []string{}, true).Validate(context.Background(), tmpBad)
	require.Error(t, err)

	// Empty YAML / non-sequence rules / non-mapping items / empty pattern / nil rootCmd.
	tmpEdge := t.TempDir()
	writeFileInTemp(t, tmpEdge, relTimeouts, "rules:\n  - not_a_map\n  - pattern: \"\"\n  - pattern: \"foo\"\n  - pattern: \"foo\"\n")
	findings, err = NewCommandTimeoutsValidator(nil, []string{}, true).Validate(context.Background(), tmpEdge)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, FindingShadowed, findings[0].Kind)

	// Full tree with aliases, subcommand matching rootName, AnnotationRequiresTimeoutRule,
	// builtin coverage, and <arg> placeholder patterns.
	root := buildTestRootCommand()
	root.AddCommand(&cobra.Command{Use: "zqk"}) // same name as root with no children -> skipped
	obj, _, err := root.Find([]string{"object"})
	require.NoError(t, err)
	obj.AddCommand(&cobra.Command{
		Use:     "write-result",
		Aliases: []string{"wr"},
		Short:   "Write result",
		Annotations: map[string]string{
			AnnotationRequiresTimeoutRule: "true",
		},
	})
	// Add a command covered by built-in patterns from pkg/cli.
	var builtinCmdPath string
	for _, bp := range clipkg.BuiltinCommandTimeoutPatterns() {
		fields := strings.Fields(bp)
		if len(fields) == 2 {
			parent := &cobra.Command{Use: fields[0], Short: "builtin parent"}
			parent.AddCommand(&cobra.Command{Use: fields[1], Short: "builtin child"})
			root.AddCommand(parent)
			builtinCmdPath = fields[0] + " " + fields[1]
			break
		}
	}
	require.NotEmpty(t, builtinCmdPath, "expected at least one 2-token builtin timeout pattern")

	tmpFull := t.TempDir()
	timeoutsYAML := `rules:
  - pattern: "<arg> write-result"
  - pattern: "<arg> wr"
  - pattern: "zgrep"
  - pattern: "<arg> no-such-target"
  - pattern: "<arg>system"
`
	writeFileInTemp(t, tmpFull, relTimeouts, timeoutsYAML)

	vFull := NewCommandTimeoutsValidator(root, []string{builtinCmdPath, "   "}, true)
	findings, err = vFull.Validate(context.Background(), tmpFull)
	require.NoError(t, err)
	var orphans []string
	var missing []string
	for _, f := range findings {
		if f.Kind == FindingOrphan {
			orphans = append(orphans, f.Entry)
		}
		if f.Kind == FindingMissing {
			missing = append(missing, f.Entry)
		}
	}
	assert.Contains(t, orphans, "<arg> no-such-target")
	assert.Contains(t, orphans, "<arg>system")
	assert.NotContains(t, orphans, "<arg> write-result")
	assert.NotContains(t, orphans, "<arg> wr")
	assert.NotContains(t, orphans, "zgrep")
	assert.Contains(t, missing, "object write-result")
	assert.NotContains(t, missing, builtinCmdPath, "covered by builtin patterns")

	// Direct unit checks for matchWithArgPlaceholder empty parts & multi-segment placeholders.
	assert.True(t, matchWithArgPlaceholder([]string{"object ", ""}, "object inspect"))
	assert.False(t, matchWithArgPlaceholder([]string{"", "grep"}, "grep"))
}

func TestMatrixDimensionsValidator_CanceledAndPartialPolicies(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v := NewMatrixDimensionsValidator(true)
	_, err := v.Validate(ctx, t.TempDir())
	require.ErrorIs(t, err, context.Canceled)

	tmp := t.TempDir()
	// Create scripts/default_policies with 1 valid policy, 1 non-yaml file, 1 subdir, and 1 malformed yaml.
	writeFileInTemp(t, tmp, filepath.Join("scripts", "default_policies", "p1.yaml"), "id: POL-CODE-HARDCODING-001\n")
	writeFileInTemp(t, tmp, filepath.Join("scripts", "default_policies", "notes.txt"), "ignored\n")
	writeFileInTemp(t, tmp, filepath.Join("scripts", "default_policies", "bad.yml"), "::bad: [yaml\n")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(tmp, "scripts", "default_policies", "nested")))
	// Also populate .zqk/process/policies with a second policy.
	writeFileInTemp(t, tmp, filepath.Join(paths.ProcessDir, "policies", "p2.yml"), "id: POL-CODE-EFFPERF-001\n")

	findings, err := v.Validate(context.Background(), tmp)
	require.NoError(t, err)
	assert.Len(t, findings, 4)
	for _, f := range findings {
		assert.Equal(t, FindingMissing, f.Kind)
		assert.Equal(t, SeverityWarn, f.Severity)
	}
}

func TestMCPExposureValidator_EdgeAndErrorPaths(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewMCPExposureValidator(nil, false).Validate(ctx, t.TempDir())
	require.ErrorIs(t, err, context.Canceled)

	// Missing file: optional vs required.
	findings, err := NewMCPExposureValidator(nil, false).Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	assert.Empty(t, findings)
	findings, err = NewMCPExposureValidator(nil, true).Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, FindingMissing, findings[0].Kind)

	relMCP := filepath.Join(paths.ProjectDataDir, paths.MCPDir, paths.MCPConfigFile)

	// Invalid YAML -> error.
	tmpBad := t.TempDir()
	writeFileInTemp(t, tmpBad, relMCP, "mcp_server: [broken\n")
	_, err = NewMCPExposureValidator(nil, true).Validate(context.Background(), tmpBad)
	require.Error(t, err)

	// Empty exposed_commands -> nil, nil.
	tmpEmpty := t.TempDir()
	writeFileInTemp(t, tmpEmpty, relMCP, "mcp_server:\n  enabled: true\n")
	findings, err = NewMCPExposureValidator(buildTestRootCommand(), true).Validate(context.Background(), tmpEmpty)
	require.NoError(t, err)
	assert.Empty(t, findings)

	// Duplicate, global "*" wildcard, orphan prefix wildcard, alias match, and nil rootCmd.
	tmpCases := t.TempDir()
	writeFileInTemp(t, tmpCases, relMCP, `mcp_server:
  exposed_commands:
    - "zgrep"
    - "zgrep"
    - "*"
    - "missing *"
`)
	findingsNilRoot, err := NewMCPExposureValidator(nil, true).Validate(context.Background(), tmpCases)
	require.NoError(t, err)
	require.Len(t, findingsNilRoot, 2) // duplicate "zgrep" + "*" shadowing "missing *"

	findingsWithRoot, err := NewMCPExposureValidator(buildTestRootCommand(), true).Validate(context.Background(), tmpCases)
	require.NoError(t, err)
	var sawDup, sawStarShadow, sawOrphanPrefix bool
	for _, f := range findingsWithRoot {
		switch {
		case f.Kind == FindingShadowed && strings.Contains(f.Message, "duplicate"):
			sawDup = true
		case f.Kind == FindingShadowed && strings.Contains(f.Message, "wildcard"):
			sawStarShadow = true
		case f.Kind == FindingOrphan && f.Entry == "missing *":
			sawOrphanPrefix = true
		}
	}
	assert.True(t, sawDup)
	assert.True(t, sawStarShadow)
	assert.True(t, sawOrphanPrefix)
}

func TestProviderPresetsValidator_EdgeAndErrorPaths(t *testing.T) {
	t.Parallel()

	v := NewProviderPresetsValidator()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := v.Validate(ctx, t.TempDir())
	require.ErrorIs(t, err, context.Canceled)

	// No config/zqk.yaml -> 0 findings.
	findings, err := v.Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	assert.Empty(t, findings)

	// Directory in place of config/zqk.yaml -> read error.
	tmpDirErr := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(tmpDirErr, paths.ConfigDir, paths.ZqkConfigFileName)))
	_, err = v.Validate(context.Background(), tmpDirErr)
	require.Error(t, err)

	// Malformed YAML in config/zqk.yaml -> graceful 0 findings.
	tmpBadYAML := t.TempDir()
	writeFileInTemp(t, tmpBadYAML, filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName), "::broken: [yaml\n")
	findings, err = v.Validate(context.Background(), tmpBadYAML)
	require.NoError(t, err)
	assert.Empty(t, findings)

	// Known provider + non-scalar engine -> 0 findings; unknown engine -> FindingOrphan.
	tmpValid := t.TempDir()
	writeFileInTemp(t, tmpValid, filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName), "llm:\n  provider: ollama\n  engine: [a, b]\n")
	findings, err = v.Validate(context.Background(), tmpValid)
	require.NoError(t, err)
	assert.Empty(t, findings)

	tmpBadEngine := t.TempDir()
	writeFileInTemp(t, tmpBadEngine, filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName), "llm:\n  engine: ghost-engine\n")
	findings, err = v.Validate(context.Background(), tmpBadEngine)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, FindingOrphan, findings[0].Kind)
	assert.Equal(t, "ghost-engine", findings[0].Entry)
}

func TestSchedulerJobTypesValidator_EdgeAndCompletePaths(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewSchedulerJobTypesValidator(false).Validate(ctx, t.TempDir())
	require.ErrorIs(t, err, context.Canceled)

	// Missing file: optional vs required.
	findings, err := NewSchedulerJobTypesValidator(false).Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	assert.Empty(t, findings)
	findings, err = NewSchedulerJobTypesValidator(true).Validate(context.Background(), t.TempDir())
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, FindingMissing, findings[0].Kind)

	relSpec := filepath.Join(paths.ProcessInternalObjectSpecsDir, "kernel", "scheduler_job.yaml")

	// Invalid YAML -> parse error.
	tmpBad := t.TempDir()
	writeFileInTemp(t, tmpBad, relSpec, "fields: [broken\n")
	_, err = NewSchedulerJobTypesValidator(true).Validate(context.Background(), tmpBad)
	require.Error(t, err)

	// Empty YAML / missing enum -> reports all compiled job types as missing.
	tmpEmpty := t.TempDir()
	writeFileInTemp(t, tmpEmpty, relSpec, "fields:\n  job_type: {}\n")
	findings, err = NewSchedulerJobTypesValidator(true).Validate(context.Background(), tmpEmpty)
	require.NoError(t, err)
	compiled := extractCompiledJobTypeEnum()
	require.NotEmpty(t, compiled)
	assert.Len(t, findings, len(compiled))

	// All compiled job types present -> 0 findings.
	var sb strings.Builder
	sb.WriteString("fields:\n  job_type:\n    validation:\n      enum:\n")
	for _, jt := range compiled {
		sb.WriteString("        - " + jt + "\n")
	}
	tmpMatch := t.TempDir()
	writeFileInTemp(t, tmpMatch, relSpec, sb.String())
	findings, err = NewSchedulerJobTypesValidator(true).Validate(context.Background(), tmpMatch)
	require.NoError(t, err)
	assert.Empty(t, findings)
}
