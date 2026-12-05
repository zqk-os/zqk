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

func setupPolyglotCallGraphCLIWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	files := map[string]string{
		"core.go": `package sample

func LeafOp() error {
	return nil
}

func MidOp() error {
	validateConfig()
	return LeafOp()
}

func TopEntry() error {
	return MidOp()
}

func validateConfig() bool {
	return true
}
`,
		"web/pipeline.ts": `export function emitMetric(name: string): void {
	console.log(name);
}

export function runStage(): void {
	formatPayload();
	emitMetric("stage");
}

export function launchPipeline(): void {
	runStage();
}

export function formatPayload(): string {
	return "ok";
}
`,
		"scripts/jobs.py": `def write_audit(msg):
    return msg

def dispatch_job(job_id):
    normalize_id(job_id)
    return write_audit(job_id)

def trigger_schedule():
    return dispatch_job("nightly")

def normalize_id(val):
    return val
`,
	}

	for rel, content := range files {
		full := filepath.Join(dir, rel)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
		require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	}
	return dir
}

func TestGrepCmd_CalleesFlag_PolyglotAndFormats(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotCallGraphCLIWorkspace(t)

	t.Run("Go 1-hop callees with -f json", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callees", "MidOp", "--path", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())

		var res search.CalleeResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Equal(t, "MidOp", res.Symbol)
		require.Len(t, res.Callees, 2)
		names := []string{res.Callees[0].CalleeName, res.Callees[1].CalleeName}
		assert.Contains(t, names, "validateConfig")
		assert.Contains(t, names, "LeafOp")
		assert.Equal(t, "go", res.Callees[0].Language)
	})

	t.Run("TypeScript callees with human lines, compact, table, and yaml", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			args     []string
			contains []string
		}{
			{
				name:     "default lines",
				args:     []string{"--callees", "runStage", dir, "--lang", "typescript"},
				contains: []string{"web/pipeline.ts:", "-> formatPayload", "-> emitMetric"},
			},
			{
				name:     "compact",
				args:     []string{"--callees", "runStage", dir, "--lang", "typescript", "-f", "compact"},
				contains: []string{"web/pipeline.ts", "-> formatPayload", "-> emitMetric"},
			},
			{
				name:     "table",
				args:     []string{"--callees", "runStage", dir, "--lang", "typescript", "-f", "table"},
				contains: []string{"CALLEE", "formatPayload", "emitMetric", "typescript"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cmd := NewGrepCmd()
				var buf bytes.Buffer
				cmd.SetOut(&buf)
				cmd.SetArgs(tc.args)
				require.NoError(t, cmd.Execute())
				out := buf.String()
				for _, want := range tc.contains {
					assert.Contains(t, out, want)
				}
			})
		}

		cmdYAML := NewGrepCmd()
		var yamlBuf bytes.Buffer
		cmdYAML.SetOut(&yamlBuf)
		cmdYAML.SetArgs([]string{"--callees", "runStage", dir, "--lang", "typescript", "-f", "yaml"})
		require.NoError(t, cmdYAML.Execute())
		var res search.CalleeResult
		require.NoError(t, yaml.Unmarshal(yamlBuf.Bytes(), &res))
		assert.Equal(t, "runStage", res.Symbol)
		require.Len(t, res.Callees, 2)
	})

	t.Run("Python callees and multi-language --lang filter", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callees", "dispatch_job", dir, "--lang", "go,python", "-f", "json"})

		require.NoError(t, cmd.Execute())
		var res search.CalleeResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		require.Len(t, res.Callees, 2)
		names := []string{res.Callees[0].CalleeName, res.Callees[1].CalleeName}
		assert.Contains(t, names, "normalize_id")
		assert.Contains(t, names, "write_audit")
	})

	t.Run("nonexistent symbol returns empty callees with exit 0", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--callees", "TotallyMissingCalleeZZZ", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())
		var res search.CalleeResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Equal(t, "TotallyMissingCalleeZZZ", res.Symbol)
		assert.Empty(t, res.Callees)
	})
}

func TestGrepCmd_ImpactFlag_DepthAndFormats(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotCallGraphCLIWorkspace(t)

	t.Run("Go multi-hop impact with --depth 2 and -f json", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--impact", "LeafOp", "--depth", "2", "--path", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())

		var res search.ImpactResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Equal(t, "LeafOp", res.RootSymbol)
		assert.Equal(t, 2, res.MaxDepth)
		assert.Equal(t, 1, res.DirectCount)
		assert.Equal(t, 1, res.TransitiveCount)
		require.Len(t, res.Nodes, 2)
		assert.Equal(t, "MidOp", res.Nodes[0].Symbol)
		assert.Equal(t, 1, res.Nodes[0].Depth)
		assert.Equal(t, "LeafOp", res.Nodes[0].ViaSymbol)
		assert.Equal(t, "TopEntry", res.Nodes[1].Symbol)
		assert.Equal(t, 2, res.Nodes[1].Depth)
		assert.Equal(t, "MidOp", res.Nodes[1].ViaSymbol)
	})

	t.Run("Go impact with --depth 1 stops at direct callers", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--impact", "LeafOp", "--depth", "1", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())
		var res search.ImpactResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.Equal(t, 1, res.DirectCount)
		assert.Equal(t, 0, res.TransitiveCount)
		require.Len(t, res.Nodes, 1)
		assert.Equal(t, "MidOp", res.Nodes[0].Symbol)
	})

	t.Run("TypeScript and Python impact human lines, compact, table, and yaml", func(t *testing.T) {
		cmdLines := NewGrepCmd()
		var linesBuf bytes.Buffer
		cmdLines.SetOut(&linesBuf)
		cmdLines.SetArgs([]string{"--impact", "emitMetric", "--depth", "2", dir, "--lang", "typescript"})
		require.NoError(t, cmdLines.Execute())
		linesOut := linesBuf.String()
		assert.Contains(t, linesOut, "[depth 1] runStage -> emitMetric")
		assert.Contains(t, linesOut, "[depth 2] launchPipeline -> runStage")

		cmdCompact := NewGrepCmd()
		var compactBuf bytes.Buffer
		cmdCompact.SetOut(&compactBuf)
		cmdCompact.SetArgs([]string{"--impact", "write_audit", "--depth", "2", dir, "--lang", "python", "-f", "compact"})
		require.NoError(t, cmdCompact.Execute())
		compactOut := compactBuf.String()
		assert.Contains(t, compactOut, "dispatch_job -> write_audit")
		assert.Contains(t, compactOut, "trigger_schedule -> dispatch_job")

		cmdTable := NewGrepCmd()
		var tableBuf bytes.Buffer
		cmdTable.SetOut(&tableBuf)
		cmdTable.SetArgs([]string{"--impact", "write_audit", "--depth", "2", dir, "--lang", "python", "-f", "table"})
		require.NoError(t, cmdTable.Execute())
		tableOut := tableBuf.String()
		assert.Contains(t, tableOut, "DEPTH")
		assert.Contains(t, tableOut, "dispatch_job")
		assert.Contains(t, tableOut, "trigger_schedule")

		cmdYAML := NewGrepCmd()
		var yamlBuf bytes.Buffer
		cmdYAML.SetOut(&yamlBuf)
		cmdYAML.SetArgs([]string{"--impact", "write_audit", "--depth", "2", dir, "--lang", "python", "-f", "yaml"})
		require.NoError(t, cmdYAML.Execute())
		var res search.ImpactResult
		require.NoError(t, yaml.Unmarshal(yamlBuf.Bytes(), &res))
		assert.Equal(t, "write_audit", res.RootSymbol)
		require.Len(t, res.Nodes, 2)
	})
}

func TestGrepCmd_GraphFormat_MermaidAndDOT(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotCallGraphCLIWorkspace(t)

	cases := []struct {
		name     string
		args     []string
		contains []string
	}{
		{
			name:     "callers mermaid",
			args:     []string{"--callers", "LeafOp", dir, "--graph-format", "mermaid"},
			contains: []string{"flowchart LR", `"LeafOp"`, `"MidOp"`, "-->"},
		},
		{
			name:     "callers dot",
			args:     []string{"--callers", "LeafOp", dir, "--graph-format", "dot"},
			contains: []string{"digraph CallGraph {", `label="LeafOp"`, `label="MidOp"`, "->"},
		},
		{
			name:     "callees mermaid",
			args:     []string{"--callees", "MidOp", dir, "--graph-format", "mermaid"},
			contains: []string{"flowchart LR", `"MidOp"`, `"LeafOp"`, `"validateConfig"`, "-->"},
		},
		{
			name:     "callees dot",
			args:     []string{"--callees", "MidOp", dir, "--graph-format", "dot"},
			contains: []string{"digraph CallGraph {", `label="MidOp"`, `label="LeafOp"`, `label="validateConfig"`, "->"},
		},
		{
			name:     "impact mermaid",
			args:     []string{"--impact", "LeafOp", "--depth", "2", dir, "--graph-format", "mermaid"},
			contains: []string{"flowchart LR", `"LeafOp"`, `"MidOp"`, `"TopEntry"`, "-->"},
		},
		{
			name:     "impact dot",
			args:     []string{"--impact", "LeafOp", "--depth", "2", dir, "--graph-format", "dot"},
			contains: []string{"digraph CallGraph {", `label="LeafOp"`, `label="MidOp"`, `label="TopEntry"`, "->"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs(tc.args)

			require.NoError(t, cmd.Execute())
			out := buf.String()
			for _, want := range tc.contains {
				assert.Contains(t, out, want)
			}
		})
	}
}

func TestGrepCmd_CallGraphFlags_NegativeBoundaries(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotCallGraphCLIWorkspace(t)

	t.Run("mutually exclusive call-graph modes fail closed", func(t *testing.T) {
		cases := []struct {
			args []string
			want string
		}{
			{[]string{"--callers", "--callees", "LeafOp", dir}, "cannot be combined"},
			{[]string{"--callers", "--impact", "LeafOp", dir}, "cannot be combined"},
			{[]string{"--callees", "--impact", "LeafOp", dir}, "cannot be combined"},
			{[]string{"--callers", "--callees", "--impact", "LeafOp", dir}, "cannot be combined"},
			{[]string{"--callees", "--refs", "LeafOp", dir}, "--callees cannot be combined with --refs"},
			{[]string{"--impact", "--refs", "LeafOp", dir}, "--impact cannot be combined with --refs"},
			{[]string{"--callees", "--roi", "LeafOp", dir}, "--callees cannot be combined with --roi"},
			{[]string{"--impact", "--roi", "LeafOp", dir}, "--impact cannot be combined with --roi"},
		}
		for _, tc := range cases {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs(tc.args)

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		}
	})

	t.Run("invalid --graph-format fails closed with supported formats", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--impact", "LeafOp", dir, "--graph-format", "svg"})

		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "mermaid, dot")
	})

	t.Run("--graph-format without call-graph mode fails closed", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"LeafOp", dir, "--graph-format", "mermaid"})

		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--graph-format requires")
	})

	t.Run("non-positive --depth fails closed", func(t *testing.T) {
		for _, badDepth := range []string{"0", "-2"} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs([]string{"--impact", "LeafOp", "--depth", badDepth, dir})

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "--depth must be >=")
		}
	})

	t.Run("missing or empty target symbol fails closed for --callees and --impact", func(t *testing.T) {
		cases := []struct {
			args []string
			want string
		}{
			{[]string{"--callees"}, "symbol name required for --callees"},
			{[]string{"--callees", "   ", dir}, "symbol name required for --callees"},
			{[]string{"--impact"}, "symbol name required for --impact"},
			{[]string{"--impact", "", dir}, "symbol name required for --impact"},
		}
		for _, tc := range cases {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs(tc.args)

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		}
	})
}
