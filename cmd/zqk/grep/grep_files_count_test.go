package grep

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func setupFilesAndCountFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	files := map[string]string{
		"alpha.go": `package sample

// AlphaEngine orchestrates tasks.
type AlphaEngine struct{}

func (a *AlphaEngine) Start() error { return nil }
func StopAlphaEngine() {}
`,
		"beta.go": `package sample

// Beta helper has one Engine mention.
func Beta() string { return "Engine" }
`,
		"notes.txt": "Quantum engine notes.\nSecond Engine line.\nThird engine line.\n",
		"sub/gamma.py": `class EngineRunner:
    def run(self):
        return "Engine"
`,
		".secret/hidden.go": `package secret
const HiddenEngine = "Engine"
`,
		"vendor/dep/dep.go": `package dep
const VendorEngine = "Engine"
`,
	}

	for rel, content := range files {
		fullPath := filepath.Join(dir, rel)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(fullPath)))
		require.NoError(t, fileutil.WriteFile(fullPath, []byte(content), paths.FilePerm644))
	}
	return dir
}

func TestGrepCmd_FilesWithMatchesAndCountFlagsRegistered(t *testing.T) {
	t.Parallel()

	cmd := NewGrepCmd()
	lFlag := cmd.Flags().Lookup("files-with-matches")
	require.NotNil(t, lFlag)
	assert.Equal(t, "l", lFlag.Shorthand)

	cFlag := cmd.Flags().Lookup("count")
	require.NotNil(t, cFlag)
	assert.Equal(t, "c", cFlag.Shorthand)
}

func TestGrepCmd_FilesWithMatches(t *testing.T) {
	t.Parallel()

	dir := setupFilesAndCountFixture(t)

	t.Run("text output via -l and --files-with-matches", func(t *testing.T) {
		for _, flag := range []string{"-l", "--files-with-matches"} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs([]string{flag, "Engine", dir})

			require.NoError(t, cmd.Execute())
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			assert.Equal(t, []string{"alpha.go", "beta.go", "notes.txt", filepath.Join("sub", "gamma.py")}, lines)
			assert.NotContains(t, buf.String(), "AlphaEngine")
		}
	})

	t.Run("compact output via -f compact and --compact", func(t *testing.T) {
		for _, args := range [][]string{
			{"-l", "Engine", dir, "-f", "compact"},
			{"-l", "Engine", dir, "--compact"},
		} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs(args)

			require.NoError(t, cmd.Execute())
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			assert.Equal(t, []string{"alpha.go", "beta.go", "notes.txt", filepath.Join("sub", "gamma.py")}, lines)
		}
	})

	t.Run("json output has files and total_files without matches", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-l", "Engine", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())

		var raw map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &raw))
		_, hasMatches := raw["matches"]
		assert.False(t, hasMatches, "JSON output for -l should not include match lines")

		var res search.FilesWithMatchesResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Equal(t, 4, res.TotalFiles)
		assert.Equal(t, []string{"alpha.go", "beta.go", "notes.txt", filepath.Join("sub", "gamma.py")}, res.Files)
	})

	t.Run("yaml and table output", func(t *testing.T) {
		cmdYAML := NewGrepCmd()
		var yamlBuf bytes.Buffer
		cmdYAML.SetOut(&yamlBuf)
		cmdYAML.SetArgs([]string{"-l", "Engine", dir, "-f", "yaml"})
		require.NoError(t, cmdYAML.Execute())

		var res search.FilesWithMatchesResult
		require.NoError(t, yaml.Unmarshal(yamlBuf.Bytes(), &res))
		assert.Equal(t, 4, res.TotalFiles)

		cmdTable := NewGrepCmd()
		var tableBuf bytes.Buffer
		cmdTable.SetOut(&tableBuf)
		cmdTable.SetArgs([]string{"-l", "Engine", dir, "-f", "table"})
		require.NoError(t, cmdTable.Execute())
		assert.Contains(t, tableBuf.String(), "FILE")
		assert.Contains(t, tableBuf.String(), "alpha.go")
	})

	t.Run("zero matches in text and json", func(t *testing.T) {
		cmdText := NewGrepCmd()
		var textBuf bytes.Buffer
		cmdText.SetOut(&textBuf)
		cmdText.SetArgs([]string{"-l", "DefinitelyNoSuchPattern999", dir})
		require.NoError(t, cmdText.Execute())
		assert.Empty(t, textBuf.String())

		cmdJSON := NewGrepCmd()
		var jsonBuf bytes.Buffer
		cmdJSON.SetOut(&jsonBuf)
		cmdJSON.SetArgs([]string{"-l", "DefinitelyNoSuchPattern999", dir, "-f", "json"})
		require.NoError(t, cmdJSON.Execute())

		var res search.FilesWithMatchesResult
		require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &res))
		assert.NotNil(t, res.Files)
		assert.Empty(t, res.Files)
		assert.Equal(t, 0, res.TotalFiles)
	})
}

func TestGrepCmd_Count(t *testing.T) {
	t.Parallel()

	dir := setupFilesAndCountFixture(t)

	t.Run("text output via -c and --count", func(t *testing.T) {
		for _, flag := range []string{"-c", "--count"} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs([]string{flag, "Engine", dir})

			require.NoError(t, cmd.Execute())
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			assert.Equal(t, []string{
				"alpha.go: 4",
				"beta.go: 2",
				"notes.txt: 1",
				filepath.Join("sub", "gamma.py") + ": 2",
			}, lines)
			assert.NotContains(t, buf.String(), "AlphaEngine")
		}
	})

	t.Run("compact output via -f compact and --compact", func(t *testing.T) {
		for _, args := range [][]string{
			{"-c", "Engine", dir, "-f", "compact"},
			{"-c", "Engine", dir, "--compact"},
		} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs(args)

			require.NoError(t, cmd.Execute())
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			assert.Equal(t, []string{
				"alpha.go: 4",
				"beta.go: 2",
				"notes.txt: 1",
				filepath.Join("sub", "gamma.py") + ": 2",
			}, lines)
		}
	})

	t.Run("json output has counts, total_matches, total_files without matches", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-c", "Engine", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())

		var raw map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &raw))
		_, hasMatches := raw["matches"]
		assert.False(t, hasMatches, "JSON output for -c should not include match lines")

		var res search.CountResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Equal(t, 4, res.TotalFiles)
		assert.Equal(t, 9, res.TotalMatches)
		assert.Equal(t, []search.FileMatchCount{
			{File: "alpha.go", Count: 4},
			{File: "beta.go", Count: 2},
			{File: "notes.txt", Count: 1},
			{File: filepath.Join("sub", "gamma.py"), Count: 2},
		}, res.Counts)
	})

	t.Run("yaml and table output", func(t *testing.T) {
		cmdYAML := NewGrepCmd()
		var yamlBuf bytes.Buffer
		cmdYAML.SetOut(&yamlBuf)
		cmdYAML.SetArgs([]string{"-c", "Engine", dir, "-f", "yaml"})
		require.NoError(t, cmdYAML.Execute())

		var res search.CountResult
		require.NoError(t, yaml.Unmarshal(yamlBuf.Bytes(), &res))
		assert.Equal(t, 9, res.TotalMatches)
		assert.Equal(t, 4, res.TotalFiles)

		cmdTable := NewGrepCmd()
		var tableBuf bytes.Buffer
		cmdTable.SetOut(&tableBuf)
		cmdTable.SetArgs([]string{"-c", "Engine", dir, "-f", "table"})
		require.NoError(t, cmdTable.Execute())
		assert.Contains(t, tableBuf.String(), "FILE")
		assert.Contains(t, tableBuf.String(), "COUNT")
		assert.Contains(t, tableBuf.String(), "alpha.go")
	})

	t.Run("zero matches in text and json", func(t *testing.T) {
		cmdText := NewGrepCmd()
		var textBuf bytes.Buffer
		cmdText.SetOut(&textBuf)
		cmdText.SetArgs([]string{"-c", "DefinitelyNoSuchPattern999", dir})
		require.NoError(t, cmdText.Execute())
		assert.Empty(t, textBuf.String())

		cmdJSON := NewGrepCmd()
		var jsonBuf bytes.Buffer
		cmdJSON.SetOut(&jsonBuf)
		cmdJSON.SetArgs([]string{"-c", "DefinitelyNoSuchPattern999", dir, "-f", "json"})
		require.NoError(t, cmdJSON.Execute())

		var res search.CountResult
		require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &res))
		assert.NotNil(t, res.Counts)
		assert.Empty(t, res.Counts)
		assert.Equal(t, 0, res.TotalMatches)
		assert.Equal(t, 0, res.TotalFiles)
	})
}

func TestGrepCmd_FilesWithMatchesAndCountMutualExclusion(t *testing.T) {
	t.Parallel()

	dir := setupFilesAndCountFixture(t)

	for _, args := range [][]string{
		{"-l", "-c", "Engine", dir},
		{"--files-with-matches", "--count", "Engine", dir},
	} {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs(args)

		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "-l/--files-with-matches")
		assert.Contains(t, err.Error(), "-c/--count")
	}

	t.Run("cannot combine with callgraph flags", func(t *testing.T) {
		for _, flag := range []string{"-l", "-c"} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs([]string{flag, "--callers", "Start", dir})

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot be combined")
		}
	})
}

func TestGrepCmd_FilesWithMatchesAndCountFilters(t *testing.T) {
	t.Parallel()

	dir := setupFilesAndCountFixture(t)

	t.Run("case-insensitive -i with -c", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-c", "-i", "--ext", "txt", "engine", dir})
		require.NoError(t, cmd.Execute())
		assert.Equal(t, "notes.txt: 3\n", buf.String())
	})

	t.Run("regex -e with -l", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-l", "-e", "func.*Start", dir})
		require.NoError(t, cmd.Execute())
		assert.Equal(t, "alpha.go\n", buf.String())
	})

	t.Run("word-regexp -w with -c", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-c", "-w", "Engine", dir})
		require.NoError(t, cmd.Execute())
		// alpha.go only has AlphaEngine, not whole word Engine; beta.go has 2, notes.txt has 1, gamma.py has 1 ("Engine")
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		assert.Equal(t, []string{
			"beta.go: 2",
			"notes.txt: 1",
			filepath.Join("sub", "gamma.py") + ": 1",
		}, lines)
	})

	t.Run("lang filter --lang python with -l", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-l", "--lang", "python", "Engine", dir})
		require.NoError(t, cmd.Execute())
		assert.Equal(t, filepath.Join("sub", "gamma.py")+"\n", buf.String())
	})

	t.Run("max-count -m caps returned files", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-l", "-m", "2", "Engine", dir, "-f", "json"})
		require.NoError(t, cmd.Execute())

		var res search.FilesWithMatchesResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Equal(t, 2, res.TotalFiles)
		assert.True(t, res.Truncated)
		assert.Equal(t, "max_matches", res.TruncateReason)
	})

	t.Run("explicit --path and --use-index=false", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-c", "--use-index=false", "--path", filepath.Join(dir, "sub"), "Engine"})
		require.NoError(t, cmd.Execute())
		assert.Equal(t, "gamma.py: 2\n", buf.String())
	})

	t.Run("hidden flag includes dot-directory files", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-l", "--hidden", "HiddenEngine", dir})
		require.NoError(t, cmd.Execute())
		assert.Equal(t, filepath.Join(".secret", "hidden.go")+"\n", buf.String())
	})

	t.Run("vendor flag includes vendor directory files", func(t *testing.T) {
		cmdWithout := NewGrepCmd()
		var bufWithout bytes.Buffer
		cmdWithout.SetOut(&bufWithout)
		cmdWithout.SetArgs([]string{"-l", "VendorEngine", dir})
		require.NoError(t, cmdWithout.Execute())
		assert.Empty(t, bufWithout.String())

		cmdWith := NewGrepCmd()
		var bufWith bytes.Buffer
		cmdWith.SetOut(&bufWith)
		cmdWith.SetArgs([]string{"-l", "--vendor", "VendorEngine", dir})
		require.NoError(t, cmdWith.Execute())
		assert.Equal(t, filepath.Join("vendor", "dep", "dep.go")+"\n", bufWith.String())
	})

	t.Run("ast mode with -l and -c", func(t *testing.T) {
		cmdL := NewGrepCmd()
		var bufL bytes.Buffer
		cmdL.SetOut(&bufL)
		cmdL.SetArgs([]string{"-l", "--ast", "--kind", "func", dir})
		require.NoError(t, cmdL.Execute())
		assert.Equal(t, "alpha.go\nbeta.go\n"+filepath.Join("sub", "gamma.py")+"\n", bufL.String())

		cmdC := NewGrepCmd()
		var bufC bytes.Buffer
		cmdC.SetOut(&bufC)
		cmdC.SetArgs([]string{"-c", "--ast", "--kind", "func", dir})
		require.NoError(t, cmdC.Execute())
		assert.Equal(t, "alpha.go: 2\nbeta.go: 1\n"+filepath.Join("sub", "gamma.py")+": 1\n", bufC.String())
	})
}
