package grep

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNewGrepCmd_ExcludeFlagAndHelp(t *testing.T) {
	t.Parallel()

	cmd := NewGrepCmd()
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd.Flags().Lookup("exclude"))
	assert.Contains(t, cmd.Long, "--exclude")
}

func TestParseGrepOptions_ExcludeRepeatableAndCommaSeparated(t *testing.T) {
	t.Parallel()

	cmd := NewGrepCmd()
	err := cmd.ParseFlags([]string{
		"--exclude", "*_test.go, testdata",
		"--exclude", "docs/*",
	})
	require.NoError(t, err)

	opts, _, _, err := parseGrepOptions(cmd, []string{"Engine"})
	require.NoError(t, err)
	assert.Equal(t, []string{"*_test.go", "testdata", "docs/*"}, opts.ExcludePatterns)
}

func setupExcludeCLICodebase(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	files := map[string]string{
		"pkg/engine.go": `package sample

type Engine struct{}

func NewEngine() *Engine { return &Engine{} }
`,
		"pkg/engine_test.go": `package sample

import "testing"

func TestEngine(t *testing.T) {
	_ = NewEngine()
}
`,
		"pkg/testdata/sample.go": `package testdata

func TestdataEngine() {}
`,
		"docs/readme.md": "# Engine\nEngine docs.\n",
	}

	for rel, content := range files {
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(abs)))
		require.NoError(t, fileutil.WriteFile(abs, []byte(content), paths.FilePerm644))
	}
	return dir
}

func TestGrepCmd_ExcludeIntegration(t *testing.T) {
	t.Parallel()
	dir := setupExcludeCLICodebase(t)

	t.Run("repeatable and comma-separated exclude with text search", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{
			"Engine", dir,
			"--exclude", "*_test.go,testdata",
			"--exclude", "docs/*",
		})
		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, "pkg/engine.go")
		assert.NotContains(t, out, "engine_test.go")
		assert.NotContains(t, out, "testdata")
		assert.NotContains(t, out, "docs/readme.md")
	})

	t.Run("exclude with linear scan (--use-index=false)", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{
			"Engine", dir,
			"--use-index=false",
			"--exclude", "*_test.go",
			"--exclude", "testdata",
			"--exclude", "docs/*",
		})
		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, "pkg/engine.go")
		assert.NotContains(t, out, "engine_test.go")
		assert.NotContains(t, out, "testdata")
		assert.NotContains(t, out, "docs/readme.md")
	})

	t.Run("exclude with -l files-with-matches", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{
			"-l", "Engine", dir,
			"--exclude", "*_test.go,testdata,docs/*",
		})
		require.NoError(t, cmd.Execute())
		assert.Equal(t, "pkg/engine.go\n", buf.String())
	})

	t.Run("exclude with -c count", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{
			"-c", "Engine", dir,
			"--exclude", "*_test.go,testdata,docs/*",
		})
		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, "pkg/engine.go:")
		assert.NotContains(t, out, "engine_test.go")
		assert.NotContains(t, out, "testdata")
		assert.NotContains(t, out, "docs/readme.md")
	})

	t.Run("exclude with --ast", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{
			"--ast", "Engine", dir,
			"--exclude", "*_test.go",
			"--exclude", "testdata",
		})
		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, "pkg/engine.go")
		assert.NotContains(t, out, "engine_test.go")
		assert.NotContains(t, out, "testdata")
	})

	t.Run("malformed exclude glob fails closed", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{
			"Engine", dir,
			"--exclude", "[invalid",
		})
		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid exclude glob pattern")
	})
}
