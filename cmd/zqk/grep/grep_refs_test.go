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

func setupPolyglotRefsCLIWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	files := map[string]string{
		"engine.go": `package sample

type Engine struct {
	ID string
}

func (e *Engine) Start() error {
	return nil
}
`,
		"runner.go": `package sample

func BootAll(e *Engine) error {
	// Engine comment ignored
	return e.Start()
}
`,
		"web/client.ts": `export class StreamClient {
	connect(): void {}
}
`,
		"web/app.tsx": `import { StreamClient } from "./client";

export function AppView() {
	const c = new StreamClient();
	c.connect();
}
`,
		"scripts/worker.py": `class TaskWorker:
    def execute(self):
        return True
`,
		"scripts/main.py": `from worker import TaskWorker

def launch():
    w = TaskWorker()
    return w.execute()
`,
	}

	for rel, content := range files {
		full := filepath.Join(dir, rel)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
		require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	}
	return dir
}

func TestGrepCmd_RefsFlag_PolyglotAndFormats(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotRefsCLIWorkspace(t)

	t.Run("Go cross-file refs with -f json", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--refs", "Engine", "--path", dir, "-f", "json", "--max-tokens", "2000"})

		err := cmd.Execute()
		require.NoError(t, err)

		var res search.SearchResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		require.GreaterOrEqual(t, len(res.Matches), 2)

		hasDef := false
		hasRef := false
		for _, m := range res.Matches {
			if m.RefRole == search.RefRoleDefinition && m.File == "engine.go" {
				hasDef = true
				assert.Equal(t, "struct", m.SymbolKind)
			}
			if m.RefRole == search.RefRoleReference && m.File == "runner.go" {
				hasRef = true
			}
		}
		assert.True(t, hasDef, "expected Go definition in engine.go")
		assert.True(t, hasRef, "expected Go reference in runner.go")
		assert.Greater(t, res.EstimatedTokens, 0)
	})

	t.Run("TypeScript/React cross-file refs with -f compact", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--refs", "StreamClient", dir, "-f", "compact", "--max-tokens", "2000"})

		err := cmd.Execute()
		require.NoError(t, err)

		out := buf.String()
		assert.Contains(t, out, filepath.Join("web", "client.ts"))
		assert.Contains(t, out, "[definition class] StreamClient:")
		assert.Contains(t, out, filepath.Join("web", "app.tsx"))
		assert.Contains(t, out, "[reference] (in AppView)")
	})

	t.Run("Python cross-file refs with -f table and -f yaml", func(t *testing.T) {
		cmdTable := NewGrepCmd()
		var tableBuf bytes.Buffer
		cmdTable.SetOut(&tableBuf)
		cmdTable.SetArgs([]string{"--refs", "TaskWorker", "--path", dir, "-f", "table"})
		require.NoError(t, cmdTable.Execute())
		tableOut := tableBuf.String()
		assert.Contains(t, tableOut, "ROLE")
		assert.Contains(t, tableOut, "definition")
		assert.Contains(t, tableOut, "reference")
		assert.Contains(t, tableOut, "in launch")

		cmdYAML := NewGrepCmd()
		var yamlBuf bytes.Buffer
		cmdYAML.SetOut(&yamlBuf)
		cmdYAML.SetArgs([]string{"--refs", "TaskWorker", "--path", dir, "-f", "yaml"})
		require.NoError(t, cmdYAML.Execute())
		var res search.SearchResult
		require.NoError(t, yaml.Unmarshal(yamlBuf.Bytes(), &res))
		assert.GreaterOrEqual(t, len(res.Matches), 2)
	})

	t.Run("default lines format renders definition and reference labels", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--refs", "Start", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		out := buf.String()
		assert.Contains(t, out, "[definition method] (Engine) Start:")
		assert.Contains(t, out, "[reference] (in BootAll)")
	})
}

func TestGrepCmd_RefsFlag_NegativeBoundaries(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotRefsCLIWorkspace(t)

	t.Run("empty --refs fails closed", func(t *testing.T) {
		for _, emptyVal := range []string{"", "   "} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs([]string{"--refs", emptyVal, dir})

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "symbol name required for --refs")
		}
	})

	t.Run("nonexistent symbol returns 0 matches with exit 0", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--refs", "TotallyMissingSymbolZZZ", dir, "-f", "json"})

		err := cmd.Execute()
		require.NoError(t, err)

		var res search.SearchResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Empty(t, res.Matches)
		assert.Equal(t, 0, res.TotalMatches)
	})
}
