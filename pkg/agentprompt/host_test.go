package agentprompt

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidatePromptHost(t *testing.T) {
	t.Parallel()
	for _, valid := range []string{"", "claude_code", "claude-code", "CLAUDE_CODE", "antigravity", "cursor", "grok", "grok-build", "grok_build", "GROK_BUILD", "generic"} {
		require.NoError(t, ValidatePromptHost(valid), "host=%q should be valid", valid)
	}
	err := ValidatePromptHost("unknown_host")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cursor")
	assert.Contains(t, err.Error(), "grok_build")
}

func TestResolvePromptHost_AutoDetection(t *testing.T) {
	t.Run("explicit flag takes precedence", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, ".mcp.json"), []byte(`{}`)))
		assert.Equal(t, HostAntigravity, ResolvePromptHost("antigravity", root))
		assert.Equal(t, HostClaudeCode, ResolvePromptHost("claude_code", ""))
		assert.Equal(t, HostCursor, ResolvePromptHost("cursor", root))
		assert.Equal(t, HostGrokBuild, ResolvePromptHost("grok", root))
		assert.Equal(t, HostGrokBuild, ResolvePromptHost("grok-build", root))
		assert.Equal(t, HostGrokBuild, ResolvePromptHost("grok_build", root))
		assert.Equal(t, HostGeneric, ResolvePromptHost("generic", root))
	})

	t.Run("mcp.json without antigravity or cursor markers detects claude_code", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, ".mcp.json"), []byte(`{"mcpServers":{}}`)))
		assert.Equal(t, HostClaudeCode, ResolvePromptHost("", root))
	})

	t.Run("mcp.json alongside .agent marker stays antigravity", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, ".mcp.json"), []byte(`{}`)))
		require.NoError(t, fileutil.MkdirAll(filepath.Join(root, ".agent"), paths.DirPerm755))
		assert.Equal(t, HostAntigravity, ResolvePromptHost("", root))
	})

	t.Run("mcp.json alongside .cursor marker stays antigravity", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, ".mcp.json"), []byte(`{}`)))
		require.NoError(t, fileutil.MkdirAll(filepath.Join(root, ".cursor"), paths.DirPerm755))
		assert.Equal(t, HostAntigravity, ResolvePromptHost("", root))
	})

	t.Run("mcp.json alongside .grok marker stays antigravity", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, ".mcp.json"), []byte(`{}`)))
		require.NoError(t, fileutil.MkdirAll(filepath.Join(root, ".grok"), paths.DirPerm755))
		assert.Equal(t, HostAntigravity, ResolvePromptHost("", root))
	})

	t.Run("CLAUDECODE env detects claude_code when test env opt-in set", func(t *testing.T) {
		t.Setenv("ZQK_TEST_ALLOW_HOST_ENV", "1")
		t.Setenv("CLAUDECODE", "1")
		assert.Equal(t, HostClaudeCode, ResolvePromptHost("", t.TempDir()))
	})

	t.Run("CLAUDE_CODE_ENTRYPOINT env detects claude_code when test env opt-in set", func(t *testing.T) {
		t.Setenv("ZQK_TEST_ALLOW_HOST_ENV", "1")
		t.Setenv("CLAUDECODE", "")
		t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")
		assert.Equal(t, HostClaudeCode, ResolvePromptHost("", t.TempDir()))
	})

	t.Run("empty dir defaults to antigravity", func(t *testing.T) {
		assert.Equal(t, HostAntigravity, ResolvePromptHost("", t.TempDir()))
	})
}

func TestBuildTaskPrompt_ClaudeCodeDropsAntiIdleAndUsesNativeTools(t *testing.T) {
	t.Parallel()
	nonGoRoot := t.TempDir()
	goRoot := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(goRoot, "go.mod"), []byte("module example.com/demo\n\ngo 1.24\n")))

	stepsNonGo := FormatTaskStepsPromptSectionForHost(nil, WorkClassCoding, HostClaudeCode, nonGoRoot)
	assert.Contains(t, stepsNonGo, "native file-edit tools")
	assert.NotContains(t, stepsNonGo, "write_code")
	assert.NotContains(t, stepsNonGo, "write_file")
	assert.Contains(t, stepsNonGo, "project's test and lint suite")
	assert.NotContains(t, stepsNonGo, "go test")
	assert.NotContains(t, stepsNonGo, "golangci-lint")

	stepsGo := FormatTaskStepsPromptSectionForHost(nil, WorkClassCoding, HostClaudeCode, goRoot)
	assert.Contains(t, stepsGo, "native file-edit tools")
	assert.NotContains(t, stepsGo, "write_code")
	assert.NotContains(t, stepsGo, "write_file")
	assert.Contains(t, stepsGo, "go test ./...")

	prompt, err := BuildTaskPrompt(context.Background(), &mockStorageProvider{}, pkgctx.NewSystemSecurityContext(), nonGoRoot, TaskPromptOptions{
		TaskTitle:       "Implement Python API handler",
		TargetAgent:     "PER-COMMUNITY-SOFTWARE-ENGINEER",
		IncludeTDD:      true,
		IncludeObserver: true,
		TaskSteps:       stepsNonGo,
		Host:            HostClaudeCode,
	})
	require.NoError(t, err)
	assert.NotContains(t, prompt, "Flywheel (Anti-Idleness Protocol)")
	assert.NotContains(t, prompt, "never a stopping condition")
	assert.NotContains(t, prompt, "without yielding to idle")
	assert.NotContains(t, prompt, "write_code")
	assert.NotContains(t, prompt, "write_file")
	assert.NotContains(t, prompt, "go test")
	assert.NotContains(t, prompt, "golangci-lint")
	assert.Contains(t, prompt, "Scoped Subagent Completion")
}

func TestBuildTaskPrompt_AntigravityPreservesDefaultMandates(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	steps := FormatTaskStepsPromptSectionForHost(nil, WorkClassCoding, HostAntigravity, root)
	assert.Contains(t, steps, "write_code or write_file")

	prompt, err := BuildTaskPrompt(context.Background(), &mockStorageProvider{}, pkgctx.NewSystemSecurityContext(), root, TaskPromptOptions{
		TaskTitle:   "Implement kernel feature",
		TargetAgent: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		IncludeTDD:  true,
		TaskSteps:   steps,
		Host:        HostAntigravity,
	})
	require.NoError(t, err)
	assert.Contains(t, prompt, "Flywheel (Anti-Idleness Protocol)")
	assert.Contains(t, prompt, "write_code or write_file")
}

func TestBuildTaskPrompt_CursorAndGrokBuildProfiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	for _, tc := range []struct {
		rawHost      string
		expectedHost string
	}{
		{"cursor", HostCursor},
		{"grok", HostGrokBuild},
		{"grok-build", HostGrokBuild},
		{"grok_build", HostGrokBuild},
	} {
		assert.Equal(t, tc.expectedHost, NormalizePromptHost(tc.rawHost))
		require.NoError(t, ValidatePromptHost(tc.rawHost))
		assert.Equal(t, tc.expectedHost, ResolvePromptHost(tc.rawHost, root))

		steps := FormatTaskStepsPromptSectionForHost(nil, WorkClassCoding, tc.rawHost, root)
		assert.Contains(t, steps, "write_code or write_file")

		prompt, err := BuildTaskPrompt(context.Background(), &mockStorageProvider{}, pkgctx.NewSystemSecurityContext(), root, TaskPromptOptions{
			TaskTitle:   "Dual IDE profile check",
			TargetAgent: "PER-COMMUNITY-SOFTWARE-ENGINEER",
			IncludeTDD:  true,
			TaskSteps:   steps,
			Host:        tc.rawHost,
		})
		require.NoError(t, err)
		assert.Contains(t, prompt, "Flywheel (Anti-Idleness Protocol)")
		assert.Contains(t, prompt, "write_code or write_file")
	}
}
