package grep

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func setupPolyglotStatsCLIWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	files := map[string]string{
		"core.go": `package sample

type Engine struct{}

func (e *Engine) Start() error {
	return nil
}

func Helper() int {
	return 1
}
`,
		"scripts/worker.py": `class Worker:
    def run(self):
        return True

def dispatch(task):
    return task
`,
		"web/app.ts": `export interface Config {
	name: string;
}

export function bootApp(cfg: Config): void {
	console.log(cfg.name);
}
`,
	}

	for rel, content := range files {
		full := filepath.Join(dir, rel)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
		require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	}

	return dir
}

func TestGrepCmd_StatsFlag_HumanJSONAndYAML(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotStatsCLIWorkspace(t)

	t.Run("human table output via positional path", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--stats", dir})

		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, "Polyglot Symbol Index Stats")
		assert.Contains(t, out, "LANGUAGE")
		assert.Contains(t, out, "COVERAGE")
		assert.Contains(t, out, "go")
		assert.Contains(t, out, "python")
		assert.Contains(t, out, "typescript")
		assert.Contains(t, out, "100.00%")
	})

	t.Run("JSON output via --path flag", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--stats", "--path", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())

		var stats search.PolyglotIndexStats
		require.NoError(t, json.Unmarshal(buf.Bytes(), &stats))
		assert.Equal(t, filepath.Clean(dir), stats.Root)
		assert.Equal(t, 3, stats.TotalFiles)
		assert.Equal(t, 3, stats.TotalIndexedFiles)
		assert.Equal(t, 3, stats.LanguagesDetected)
		assert.Greater(t, stats.TotalSymbols, 0)
		require.Len(t, stats.ByLanguage, 3)

		byLang := make(map[string]search.LanguageSymbolStats, len(stats.ByLanguage))
		for _, entry := range stats.ByLanguage {
			byLang[entry.Language] = entry
		}
		for _, lang := range []string{"go", "python", "typescript"} {
			entry, ok := byLang[lang]
			require.True(t, ok, "expected language %q in stats", lang)
			assert.Equal(t, 1, entry.FilesScanned)
			assert.Equal(t, 1, entry.FilesWithSymbols)
			assert.Greater(t, entry.SymbolCount, 0)
			assert.InDelta(t, 100.0, entry.CoveragePct, 0.01)
		}
	})

	t.Run("YAML output via -f yaml", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--stats", dir, "-f", "yaml"})

		require.NoError(t, cmd.Execute())

		var stats search.PolyglotIndexStats
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &stats))
		assert.Equal(t, 3, stats.TotalFiles)
		assert.Equal(t, 3, stats.LanguagesDetected)
	})
}

func TestGrepCmd_StatsLangFilter(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotStatsCLIWorkspace(t)

	t.Run("single language filter --stats-lang go", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--stats", "--stats-lang", "go", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())

		var stats search.PolyglotIndexStats
		require.NoError(t, json.Unmarshal(buf.Bytes(), &stats))
		assert.Equal(t, 1, stats.TotalFiles)
		assert.Equal(t, 1, stats.TotalIndexedFiles)
		assert.Equal(t, 1, stats.LanguagesDetected)
		require.Len(t, stats.ByLanguage, 1)
		assert.Equal(t, "go", stats.ByLanguage[0].Language)
		assert.Greater(t, stats.ByLanguage[0].SymbolCount, 0)
	})

	t.Run("multi-language filter --stats-lang go,python", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--stats", "--stats-lang", "go,python", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())

		var stats search.PolyglotIndexStats
		require.NoError(t, json.Unmarshal(buf.Bytes(), &stats))
		assert.Equal(t, 2, stats.TotalFiles)
		assert.Equal(t, 2, stats.LanguagesDetected)
		langs := make([]string, 0, len(stats.ByLanguage))
		for _, entry := range stats.ByLanguage {
			langs = append(langs, entry.Language)
		}
		assert.ElementsMatch(t, []string{"go", "python"}, langs)
	})
}

func TestGrepCmd_StatsFlag_MutualExclusivity(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotStatsCLIWorkspace(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "stats with callers",
			args: []string{"--stats", "--callers", "Start", dir},
			want: "--callers cannot be combined with --stats",
		},
		{
			name: "stats with callees",
			args: []string{"--stats", "--callees", "Start", dir},
			want: "--callees cannot be combined with --stats",
		},
		{
			name: "stats with impact",
			args: []string{"--stats", "--impact", "Start", dir},
			want: "--impact cannot be combined with --stats",
		},
		{
			name: "stats with roi",
			args: []string{"--stats", "--roi", dir},
			want: "--stats cannot be combined with --roi",
		},
		{
			name: "stats with refs",
			args: []string{"--stats", "--refs", "Start", dir},
			want: "--stats cannot be combined with --refs",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs(tc.args)

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
