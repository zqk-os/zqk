package eval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestTruncateStr_UTF8AndSmallMaxLenNoPanic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", strutil.TruncateRunes("abcdef", 0))
	assert.Equal(t, "", strutil.TruncateRunes("abcdef", -5))
	assert.Equal(t, "ab", strutil.TruncateRunes("abcdef", 2))
	assert.Equal(t, "abc", strutil.TruncateRunes("abcdef", 3))

	got := strutil.TruncateRunes(strings.Repeat("語", 20), 10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 10, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}

func TestFormatTitle_UTF8SafeTruncation(t *testing.T) {
	t.Parallel()

	got := formatTitle("scen-1", strings.Repeat("語", 80))
	assert.True(t, utf8.ValidString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}

func TestSaveMetrics_BlankRootSymlinkAndAtomic0600(t *testing.T) {
	t.Parallel()

	assert.Error(t, SaveMetrics("", ScrutinyReport{}))
	assert.Error(t, SaveMetrics("   ", ScrutinyReport{}))

	tmpDir := t.TempDir()
	metricsDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.MetricsDir)
	require.NoError(t, fileutil.MkdirAll(metricsDir, paths.DirPerm755))

	outside := filepath.Join(tmpDir, "outside.json")
	require.NoError(t, fileutil.WriteFile(outside, []byte(`{"sentinel":true}`), paths.FilePerm600))
	outPath := filepath.Join(metricsDir, "llm_scrutiny_metrics.json")
	require.NoError(t, os.Symlink(outside, outPath))

	err := SaveMetrics(tmpDir, ScrutinyReport{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-regular")

	require.NoError(t, os.Remove(outPath))
	require.NoError(t, SaveMetrics(tmpDir, ScrutinyReport{}))

	info, err := fileutil.Lstat(outPath)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	assert.Equal(t, os.FileMode(paths.FilePerm600), info.Mode().Perm())
}
