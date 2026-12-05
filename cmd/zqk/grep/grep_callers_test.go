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

func setupPolyglotCallersCLIWorkspace(t *testing.T) string {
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
	// Start comment ignored
	return e.Start()
}

func RestartAll(e *Engine) error {
	return e.Start()
}
`,
		"web/client.ts": `export function syncState(id: string): void {
	console.log(id);
}

export class StoreAdapter {
	constructor() {
		syncState("ctor");
	}

	refresh(): void {
		syncState("refresh");
	}
}
`,
		"web/panel.tsx": `import { syncState } from "./client";

export function StatusPanel() {
	syncState("panel");
}
`,
		"scripts/worker.py": `class TaskRunner:
    def __init__(self, broker):
        self.broker = broker
        self.broker.emit_signal("init")

    def execute(self):
        return self.broker.emit_signal("run")

def emit_signal(name):
    return name

def boot_worker(runner):
    return emit_signal("boot")
`,
	}

	for rel, content := range files {
		full := filepath.Join(dir, rel)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
		require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	}
	return dir
}

func TestGrepCmd_CallersFlag_PolyglotAndFormats(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotCallersCLIWorkspace(t)

	t.Run("Go 1-hop callers with -f json", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callers", "Start", "--path", dir, "-f", "json"})

		err := cmd.Execute()
		require.NoError(t, err)

		var res search.CallerResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Equal(t, "Start", res.Symbol)
		assert.Equal(t, 2, res.TotalCalls)
		require.Len(t, res.Callers, 2)
		assert.Equal(t, "BootAll", res.Callers[0].CallerName)
		assert.Equal(t, "func", res.Callers[0].CallerKind)
		assert.Equal(t, "runner.go", res.Callers[0].File)
		assert.Equal(t, "go", res.Callers[0].Language)
		assert.Equal(t, "RestartAll", res.Callers[1].CallerName)
	})

	t.Run("TypeScript and React 1-hop callers with -f compact and --lang filter", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callers", "syncState", dir, "-f", "compact"})

		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, filepath.Join("web", "client.ts"))
		assert.Contains(t, out, "StoreAdapter.constructor")
		assert.Contains(t, out, "StoreAdapter.refresh")
		assert.Contains(t, out, filepath.Join("web", "panel.tsx"))
		assert.Contains(t, out, "StatusPanel")

		cmdLang := NewGrepCmd()
		var langBuf bytes.Buffer
		cmdLang.SetOut(&langBuf)
		cmdLang.SetArgs([]string{"--callers", "syncState", dir, "--lang", "typescript", "-f", "json"})
		require.NoError(t, cmdLang.Execute())

		var res search.CallerResult
		require.NoError(t, json.Unmarshal(langBuf.Bytes(), &res))
		require.Len(t, res.Callers, 2)
		for _, c := range res.Callers {
			assert.Equal(t, "typescript", c.Language)
		}
	})

	t.Run("Python 1-hop callers with -f table and -f yaml", func(t *testing.T) {
		cmdTable := NewGrepCmd()
		var tableBuf bytes.Buffer
		cmdTable.SetOut(&tableBuf)
		cmdTable.SetArgs([]string{"--callers", "emit_signal", dir, "--lang", "python", "-f", "table"})
		require.NoError(t, cmdTable.Execute())
		tableOut := tableBuf.String()
		assert.Contains(t, tableOut, "CALLER")
		assert.Contains(t, tableOut, "TaskRunner.__init__")
		assert.Contains(t, tableOut, "constructor")
		assert.Contains(t, tableOut, "TaskRunner.execute")
		assert.Contains(t, tableOut, "boot_worker")

		cmdYAML := NewGrepCmd()
		var yamlBuf bytes.Buffer
		cmdYAML.SetOut(&yamlBuf)
		cmdYAML.SetArgs([]string{"--callers", "emit_signal", dir, "--lang", "python", "-f", "yaml"})
		require.NoError(t, cmdYAML.Execute())
		var res search.CallerResult
		require.NoError(t, yaml.Unmarshal(yamlBuf.Bytes(), &res))
		assert.Equal(t, "emit_signal", res.Symbol)
		assert.Equal(t, 3, res.TotalCalls)
		require.Len(t, res.Callers, 3)
	})

	t.Run("default lines format and --max-count cap", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callers", "Start", dir, "--max-count", "1"})

		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, "runner.go:")
		assert.Contains(t, out, "[func] BootAll")
		assert.NotContains(t, out, "RestartAll")
	})

	t.Run("compact format respects --max-tokens truncation", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callers", "emit_signal", dir, "-f", "compact", "--max-tokens", "25"})

		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, "# ... truncated")
		assert.Contains(t, out, "max_tokens")
	})
}

func TestGrepCmd_CallersFlag_NegativeBoundaries(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotCallersCLIWorkspace(t)

	t.Run("missing or empty symbol fails closed", func(t *testing.T) {
		cases := [][]string{
			{"--callers"},
			{"--callers", ""},
			{"--callers", "   ", dir},
		}
		for _, argv := range cases {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs(argv)

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "symbol name required for --callers")
		}
	})

	t.Run("mutually exclusive with --refs fails closed", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callers", "--refs", "Start", dir})

		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--callers cannot be combined with --refs")
	})

	t.Run("mutually exclusive with --roi fails closed", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callers", "--roi", "Start", dir})

		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--callers cannot be combined with --roi")
	})

	t.Run("unsupported --lang fails closed", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callers", "Start", dir, "--lang", "cobol"})

		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported language")
	})

	t.Run("nonexistent symbol returns 0 callers with exit 0", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callers", "TotallyMissingSymbolZZZ", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())
		var res search.CallerResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Equal(t, "TotallyMissingSymbolZZZ", res.Symbol)
		assert.Empty(t, res.Callers)
		assert.Equal(t, 0, res.TotalCalls)
	})
}
