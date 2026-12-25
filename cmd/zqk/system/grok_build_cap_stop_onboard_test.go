package system

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGrokBuildCAPStop_OnboardDetectsGrokBuild(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, ".grok"), paths.DirPerm755))

	detected := agentonboard.DetectVendors(root)
	found := false
	for _, vendor := range detected {
		if vendor.ID == agentonboard.VendorGrokBuild {
			found = true
			assert.Contains(t, vendor.Markers, ".grok")
		}
	}
	require.True(t, found, "agent-onboard must detect Grok Build from the .grok marker, got %+v", detected)

	originalDir, err := fileutil.Getwd()
	require.NoError(t, err)
	require.NoError(t, fileutil.Chdir(root))
	defer func() {
		require.NoError(t, fileutil.Chdir(originalDir))
	}()

	cmd := NewAgentOnboardCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	outPath := filepath.Join(root, "onboard-detect.json")
	cmd.SetArgs([]string{"--detect-only", "--format", "json", "--output", outPath})
	require.NoError(t, cmd.Execute())

	data, err := fileutil.ReadFile(outPath)
	require.NoError(t, err)
	payload := string(data)
	assert.Contains(t, payload, "grok_build")
	assert.Contains(t, payload, "Grok Build")
}

func TestGrokBuildCAPStop_OnboardProjectsNativeStopHook(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, ".grok"), paths.DirPerm755))

	vendors := agentonboard.FilterVendors(agentonboard.KnownVendors(), map[agentonboard.VendorID]struct{}{
		agentonboard.VendorGrokBuild: {},
	})
	require.Len(t, vendors, 1)
	require.Equal(t, agentonboard.VendorGrokBuild, vendors[0].ID)

	wr, err := agentonboard.WriteVendorConfigs(root, vendors, false, false)
	require.NoError(t, err)

	hookRel := ".grok/hooks/cap-stop.json"
	hookAbs := filepath.Join(root, filepath.FromSlash(hookRel))
	require.True(t, fileutil.Exists(hookAbs), "native Grok Stop hook must be projected, written=%v skipped=%v", wr.Written, wr.Skipped)

	raw, err := fileutil.ReadFile(hookAbs)
	require.NoError(t, err)
	text := string(raw)
	assert.Contains(t, text, "agent hook continuation")
	assert.Contains(t, text, "--vendor grok_build")
	assert.Contains(t, text, "--require-gate")
	assert.Contains(t, text, "--agent-id")
	assert.Contains(t, text, "--max-continuations 500")
	assert.NotContains(t, text, "--max-continuations 8")
	assert.Contains(t, text, `"timeout"`)
	assert.NotContains(t, text, "followup_message")
	assert.NotContains(t, text, "cursor_hook_entries")
	assert.False(t, fileutil.Exists(filepath.Join(root, ".cursor", "hooks.json")), "Grok projection must not enable Cursor hook entries")
	assert.False(t, fileutil.Exists(filepath.Join(root, ".claude", "settings.json")), "Grok projection must not rewrite Claude Code settings")

	wr2, err := agentonboard.WriteVendorConfigs(root, vendors, false, false)
	require.NoError(t, err)
	assert.True(t, containsOnboardPath(wr2.Skipped, hookRel) || containsOnboardPath(wr2.Written, hookRel))

	filter := agentonboard.NormalizeVendorFilter("grok,grok-build,grok_build")
	require.NotNil(t, filter)
	_, grokOK := filter[agentonboard.VendorGrokBuild]
	assert.True(t, grokOK, "onboard vendor filter must accept grok aliases")
}

func containsOnboardPath(paths []string, want string) bool {
	for _, p := range paths {
		if strings.TrimSpace(p) == want {
			return true
		}
	}
	return false
}
