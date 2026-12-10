package precommit

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWriteCategory_RejectsPathTraversalAndSeparators(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	res := CategoryResult{
		OK:        true,
		Blocking:  true,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	invalid := []string{
		"../escape",
		"sub/cat",
		`sub\cat`,
		"..lint",
		".hidden",
		" lint",
		"lint ",
		"bad\x00name",
	}
	for _, cat := range invalid {
		err := WriteCategory(root, cat, res)
		assert.Error(t, err, "expected rejection for category %q", cat)
	}
}

func TestAggregate_SkipsAppleDoubleSidecars(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339)

	require.NoError(t, WriteCategory(root, "lint", CategoryResult{
		OK:        true,
		Blocking:  true,
		Summary:   "clean",
		UpdatedAt: now,
	}))

	// Plant a macOS AppleDouble sidecar file containing valid blocking=true, ok=false JSON.
	// If Aggregate failed to skip ._ sidecars, this would poison the verdict and block commits.
	sidecar := filepath.Join(CategoryDir(root), "._lint.json")
	require.NoError(t, fileutil.WriteFile(sidecar, []byte(`{"ok":false,"blocking":true,"summary":"ghost","updated_at":"`+now+`"}`), paths.FilePerm600))

	agg, err := Aggregate(root)
	require.NoError(t, err)
	assert.False(t, agg.Block)
	assert.Contains(t, agg.Categories, "lint")
	assert.NotContains(t, agg.Categories, "._lint")
}
