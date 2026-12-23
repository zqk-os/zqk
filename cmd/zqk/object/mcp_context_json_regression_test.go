package object

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIssue1395_MCPContextAndExplicitFormatJSON(t *testing.T) {
	factory := storage.NewTestingFactory()
	env := setupCompleteTestEnvironmentObject(t, factory)
	defer env.Cleanup()
	projectRoot := env.TestRoot

	// Simulate running from an external workspace directory where pkg/cli/profiles/ does not exist on disk.
	origWD, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	externalCWD := t.TempDir()
	if err := fileutil.Chdir(externalCWD); err != nil {
		t.Fatalf("Chdir(%s): %v", externalCWD, err)
	}
	t.Cleanup(func() {
		if chdirErr := fileutil.Chdir(origWD); chdirErr != nil {
			t.Errorf("restore wd %s: %v", origWD, chdirErr)
		}
	})

	runObjectSubcmd := func(t *testing.T, newSubcmd func() *cobra.Command, subArgs []string) string {
		t.Helper()
		root := clipkg.NewCommandBuilder("zqk").Build()
		root.PersistentFlags().String("context", "", "Context profile")
		root.PersistentFlags().StringP("format", "f", "", "Output format")

		sub := newSubcmd()
		root.AddCommand(sub)

		r, w, pipeErr := os.Pipe()
		if pipeErr != nil {
			t.Fatalf("os.Pipe: %v", pipeErr)
		}
		origStdout := os.Stdout
		os.Stdout = w

		var errBuf bytes.Buffer
		root.SetOut(w)
		root.SetErr(&errBuf)
		sub.SetOut(w)
		sub.SetErr(&errBuf)

		root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
			initCtx := pkgctx.NewCliInitializationContext(func(string) string { return projectRoot }, ".")
			cliCtx, ctxErr := cli.GetContextFromCommand(cmd, initCtx)
			if ctxErr != nil {
				return ctxErr
			}
			cli.SetContext(cmd, cliCtx)
			return nil
		}

		root.SetArgs(append([]string{sub.Name()}, subArgs...))
		execErr := root.Execute()
		if closeErr := w.Close(); closeErr != nil {
			t.Errorf("close stdout capture writer: %v", closeErr)
		}
		os.Stdout = origStdout

		outBytes, readErr := io.ReadAll(r)
		if closeErr := r.Close(); closeErr != nil {
			t.Errorf("close stdout capture reader: %v", closeErr)
		}
		if readErr != nil {
			t.Fatalf("read captured stdout: %v", readErr)
		}
		if execErr != nil {
			t.Fatalf("execute %v failed: %v\nstdout: %s\nstderr: %s", subArgs, execErr, string(outBytes), errBuf.String())
		}
		return string(outBytes)
	}

	assertPureJSON := func(t *testing.T, label, raw string) map[string]any {
		t.Helper()
		if strings.Contains(raw, "\x1b") || strings.Contains(raw, "\r") {
			t.Fatalf("%s: output contains ANSI/CR escape bytes: %q", label, raw[:min(len(raw), 200)])
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			t.Fatalf("%s: output is not valid JSON: %v\nraw: %q", label, err, raw[:min(len(raw), 300)])
		}
		return parsed
	}

	t.Run("object list --format json --context mcp", func(t *testing.T) {
		raw := runObjectSubcmd(t, NewListCmd, []string{"backlog_item", "--limit", "2", "--format", "json", "--context", "mcp"})
		parsed := assertPureJSON(t, "list --format json --context mcp", raw)
		if _, ok := parsed["objects"]; !ok {
			t.Fatalf("expected 'objects' key in list JSON output, got keys: %v", parsed)
		}
		bridgeRes := mcp.BuildCLICommandResultFromOutput("object list", []string{"object", "list", "backlog_item", "--format", "json", "--context", "mcp"}, raw, "", nil)
		if success, _ := bridgeRes["success"].(bool); !success {
			t.Fatalf("MCP bridge failed to parse object list JSON output: %+v", bridgeRes)
		}
	})

	t.Run("object count --format json --context mcp", func(t *testing.T) {
		raw := runObjectSubcmd(t, NewCountCmd, []string{"backlog_item", "--format", "json", "--context", "mcp"})
		parsed := assertPureJSON(t, "count --format json --context mcp", raw)
		if _, ok := parsed["count"]; !ok {
			t.Fatalf("expected 'count' key in count JSON output, got keys: %v", parsed)
		}
		bridgeRes := mcp.BuildCLICommandResultFromOutput("object count", []string{"object", "count", "backlog_item", "--format", "json", "--context", "mcp"}, raw, "", nil)
		if success, _ := bridgeRes["success"].(bool); !success {
			t.Fatalf("MCP bridge failed to parse object count JSON output: %+v", bridgeRes)
		}
	})

	t.Run("object list --context mcp defaults to JSON without explicit --format", func(t *testing.T) {
		raw := runObjectSubcmd(t, NewListCmd, []string{"backlog_item", "--limit", "2", "--context", "mcp"})
		assertPureJSON(t, "list --context mcp", raw)
	})

	t.Run("explicit --format json is never overridden by --context human", func(t *testing.T) {
		rawList := runObjectSubcmd(t, NewListCmd, []string{"backlog_item", "--limit", "2", "--format", "json", "--context", "human"})
		assertPureJSON(t, "list --format json --context human", rawList)

		rawCount := runObjectSubcmd(t, NewCountCmd, []string{"backlog_item", "--format", "json", "--context", "human"})
		assertPureJSON(t, "count --format json --context human", rawCount)
	})
}

func TestOutputListTable_NoANSIClearEscapesOnNonTTY(t *testing.T) {
	cmd := NewListCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)

	result := &storage.QueryResult{
		Objects: []map[string]any{
			{"id": "BLI-1", "title": "Sample item", "status": "open"},
		},
		Meta: map[string]any{"total_count": 1},
	}

	if err := outputListTable(cmd, result, "backlog_item", "", nil); err != nil {
		t.Fatalf("outputListTable: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "\r") || strings.Contains(out, "\x1b[K") {
		t.Fatalf("non-TTY table output must not contain CR or ANSI clear-to-EOL escapes: %q", out)
	}
}
