package idebridge

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAppendRequest_ValidationAndErrorPaths(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	// Empty command rejected.
	_, err := AppendRequest(tmp, "   ", "req-1", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "command is required")

	// Empty project root rejected.
	_, err = AppendRequest("", "zqk.test.cmd", "req-1", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root is required")

	// Unmarshalable JSON arg rejected.
	_, err = AppendRequest(tmp, "zqk.test.cmd", "req-1", []any{make(chan int)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal")

	// EnsureDir failure when .zqk is a regular file instead of directory.
	fileAsDirRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(fileAsDirRoot, paths.ProjectDataDir), []byte("blocker"), paths.FilePerm600))
	_, err = AppendRequest(fileAsDirRoot, "zqk.test.cmd", "req-1", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ensure control dir")

	// OpenFile failure when control JSONL path is an existing directory.
	dirAsFileRoot := t.TempDir()
	controlPath := ControlJSONLPath(dirAsFileRoot)
	require.NoError(t, fileutil.MkdirAll(controlPath, paths.DirPerm755))
	_, err = AppendRequest(dirAsFileRoot, "zqk.test.cmd", "req-1", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "open control jsonl")
}

func TestWakeAndProofOfLife_EdgeCases(t *testing.T) {
	envKey := brand.EnvVar("IDE_BRIDGE_WAKE")

	for _, disabledVal := range []string{"0", "false", "OFF", " no "} {
		t.Setenv(envKey, disabledVal)
		assert.True(t, WakeAttnDisabled(), "expected disabled for %q", disabledVal)
		assert.False(t, QueueWakeAttn(t.TempDir(), "hello"))
	}

	t.Setenv(envKey, "1")
	assert.False(t, WakeAttnDisabled())

	// Empty message uses default wake text.
	tmp := t.TempDir()
	assert.True(t, QueueWakeAttn(tmp, "   "))
	raw, err := fileutil.ReadFile(ControlJSONLPath(tmp))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "ZQK mesh: check agent feed")

	// Truncation edge cases: max <= 0 returns unchanged; >max multibyte runes truncated cleanly.
	assert.Equal(t, "abc", wakeAttnTruncation.Apply("abc", 0))
	assert.Equal(t, "abc", wakeAttnTruncation.Apply("abc", -5))
	longMsg := strings.Repeat("α", maxWakeAttnRunes+20)
	got := wakeAttnTruncation.Apply(longMsg, maxWakeAttnRunes)
	assert.True(t, strings.HasSuffix(got, "…"))

	// Proof-of-life formatting edge cases.
	assert.Contains(t, FormatProofOfLifeMessage("   "), defaultProofOfLifeDetail)
	assert.Equal(t, "proof-of-life: custom detail", FormatProofOfLifeMessage("proof-of-life: custom detail"))
	assert.True(t, strings.HasSuffix(FormatProofOfLifeMessage(longMsg), "…"))
}
