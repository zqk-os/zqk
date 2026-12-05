package system

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/brand"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func buildSelfTestCLIWorkspace(t *testing.T, withMCP bool) string {
	t.Helper()
	root := t.TempDir()

	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProcessDir)))

	skillBody := "\n# Sample Skill\n\nDeterministic CLI self-test skill body.\n"
	sealHash := skill.ComputeBodyHash(skillBody)
	skillContent := fmt.Sprintf(
		"---\nname: sample-skill\ndescription: Synthetic sealed skill\nseal_hash: %s\nseal_version: 1.0.0\nseal_issuer: test:harness\nseal_date: %s\n---%s",
		sealHash,
		time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
		skillBody,
	)

	skillDir := filepath.Join(root, ".agent", paths.SkillsSubdir, "sample-skill")
	require.NoError(t, fileutil.EnsureDir(skillDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent)))

	if withMCP {
		doc := map[string]any{
			"mcpServers": map[string]any{
				brand.NamespacePrefix(): map[string]any{
					"type":    "stdio",
					"command": filepath.Join(root, paths.RepoBinDir, brand.ExecutableName()),
					"args":    paths.MCPServeArgs,
					"env": map[string]string{
						brand.EnvPrefix() + "_PROJECT_ROOT": root,
					},
				},
			},
		}
		raw, err := json.MarshalIndent(doc, "", "  ")
		require.NoError(t, err)
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, ".mcp.json"), raw))
	}

	return root
}

func runSelfTestCmdForTest(t *testing.T, root string, flags map[string]string) (string, error) {
	t.Helper()
	cmd := NewSelfTestCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	baseCtx := cmd.Context()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(baseCtx, &out))
	for k, v := range flags {
		require.NoError(t, cmd.Flags().Set(k, v))
	}
	err := cmd.RunE(cmd, nil)
	return out.String(), err
}

func TestSystemSelfTest_HealthyWorkspaceTextJSONAndYAML(t *testing.T) {
	t.Parallel()
	root := buildSelfTestCLIWorkspace(t, true)

	// Default human text output.
	textOut, err := runSelfTestCmdForTest(t, root, nil)
	require.NoError(t, err)
	assert.Contains(t, textOut, "Self-Test: PASS (4/4 passed, 0 failed, 0 skipped")
	assert.Contains(t, textOut, "[PASS] workspace_layout")
	assert.Contains(t, textOut, "[PASS] polyglot_search")
	assert.Contains(t, textOut, "[PASS] skill_seals")
	assert.Contains(t, textOut, "[PASS] mcp_config")

	// Structured JSON output.
	jsonOut, err := runSelfTestCmdForTest(t, root, map[string]string{"format": "json"})
	require.NoError(t, err)
	var jsonReport pkgsystem.SelfTestReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &jsonReport))
	assert.True(t, jsonReport.Passed)
	assert.Equal(t, 4, jsonReport.Total)
	assert.Equal(t, 4, jsonReport.PassedCount)
	assert.Equal(t, 0, jsonReport.FailedCount)
	assert.Equal(t, 0, jsonReport.SkippedCount)

	// Structured YAML output.
	yamlOut, err := runSelfTestCmdForTest(t, root, map[string]string{"format": "yaml"})
	require.NoError(t, err)
	var yamlReport pkgsystem.SelfTestReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlReport))
	assert.True(t, yamlReport.Passed)
	assert.Equal(t, 4, yamlReport.PassedCount)
	assert.Equal(t, 0, yamlReport.FailedCount)
}

func TestSystemSelfTest_SkipMCPFlag(t *testing.T) {
	t.Parallel()
	root := buildSelfTestCLIWorkspace(t, false)

	jsonOut, err := runSelfTestCmdForTest(t, root, map[string]string{
		"skip-mcp": "true",
		"format":   "json",
	})
	require.NoError(t, err)

	var report pkgsystem.SelfTestReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.True(t, report.Passed)
	assert.Equal(t, 3, report.PassedCount)
	assert.Equal(t, 0, report.FailedCount)
	assert.Equal(t, 1, report.SkippedCount)
}

func TestSystemSelfTest_FailureReturnsNonZeroExitError(t *testing.T) {
	t.Parallel()
	emptyRoot := t.TempDir()

	// Text output still renders full failure details and returns non-nil error.
	textOut, err := runSelfTestCmdForTest(t, emptyRoot, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "system self-test failed")
	assert.Contains(t, textOut, "Self-Test: FAIL")
	assert.Contains(t, textOut, "[FAIL] workspace_layout")
	assert.Contains(t, textOut, "[FAIL] mcp_config")

	// JSON output still emits valid structured report and returns non-nil error.
	jsonOut, err := runSelfTestCmdForTest(t, emptyRoot, map[string]string{"format": "json"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "system self-test failed")

	var report pkgsystem.SelfTestReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.False(t, report.Passed)
	assert.Equal(t, 2, report.FailedCount)
}

func TestSystemSelfTest_NegativeTimeoutFailsClosed(t *testing.T) {
	t.Parallel()
	root := buildSelfTestCLIWorkspace(t, true)

	_, err := runSelfTestCmdForTest(t, root, map[string]string{"timeout": "-1s"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --timeout")
}
