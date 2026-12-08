package trait_builders

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFormatValue_AllTypes(t *testing.T) {
	assert.Equal(t, `"hello"`, formatValue("hello", 0))
	assert.Equal(t, "42", formatValue(int64(42), 0))
	assert.Equal(t, "7", formatValue(uint32(7), 0))
	assert.Equal(t, "3.25", formatValue(float64(3.25), 0))
	assert.Equal(t, "true", formatValue(true, 0))
	assert.Equal(t, "false", formatValue(false, 0))
	assert.Equal(t, "nil", formatValue(nil, 0))

	strSlice := formatValue([]string{"a", "b"}, 1)
	assert.Contains(t, strSlice, "[]string{")
	assert.Contains(t, strSlice, `"a",`)

	anyStrs := formatValue([]any{"x", "y"}, 1)
	assert.Contains(t, anyStrs, "[]string{")
	assert.Contains(t, anyStrs, `"x",`)

	anyMixed := formatValue([]any{"x", 1, true}, 1)
	assert.Contains(t, anyMixed, "[]any{")
	assert.Contains(t, anyMixed, "1,")

	strMap := formatValue(map[string]string{"b": "2", "a": "1"}, 1)
	assert.Contains(t, strMap, "map[string]any{")
	assert.Contains(t, strMap, `"a": "1",`)

	anyMap := formatValue(map[string]any{"k": []any{1, 2}, "flag": false}, 1)
	assert.Contains(t, anyMap, `"flag": false,`)

	// Fallback default formatting for custom struct
	type customVal struct{ X int }
	assert.Contains(t, formatValue(customVal{X: 9}, 0), "9")
}

func TestTraitCodegenAndGenerator_ErrorBoundaries(t *testing.T) {
	// 1. GenerateBuilderFromYAML: missing file & malformed YAML
	err := GenerateBuilderFromYAML(filepath.Join(t.TempDir(), "missing.yaml"), filepath.Join(t.TempDir(), "out.go"))
	require.Error(t, err)

	badYAML := filepath.Join(t.TempDir(), "bad.yaml")
	require.NoError(t, fileutil.WriteFile(badYAML, []byte(":::invalid:::yaml:::["), 0o600))
	err = GenerateBuilderFromYAML(badYAML, filepath.Join(t.TempDir(), "out2.go"))
	require.Error(t, err)

	// 2. TraitGenerator error paths (unknown trait, unknown version, blocked output dir)
	tg := NewTraitGenerator(t.TempDir())
	require.Error(t, tg.GenerateTrait("nonexistent_trait_xyz", "v1"))
	require.Error(t, tg.GenerateLatestTrait("nonexistent_trait_xyz"))

	blockerFile := filepath.Join(t.TempDir(), "file-not-dir")
	require.NoError(t, fileutil.WriteFile(blockerFile, []byte("x"), 0o600))
	tgBlocked := NewTraitGenerator(blockerFile)
	require.Error(t, tgBlocked.GenerateAllTraits())
}
