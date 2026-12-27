package system

import (
	stdcontext "context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// cov85StreamHandler is a streaming FormatHandler that writes one line per item and can fail on a chosen call.
type cov85StreamHandler struct {
	streaming bool
	failOn    int
	calls     int
}

func (h *cov85StreamHandler) Format(data any) ([]byte, error) { return []byte(fmt.Sprint(data)), nil }
func (h *cov85StreamHandler) IsStreaming() bool               { return h.streaming }
func (h *cov85StreamHandler) Validate(any) error              { return nil }
func (h *cov85StreamHandler) Stream(_ stdcontext.Context, data any, w io.Writer) error {
	h.calls++
	if h.failOn > 0 && h.calls == h.failOn {
		return errors.New("cov85 stream failure")
	}
	if r, ok := data.(CheckResult); ok {
		_, err := fmt.Fprintf(w, "result %s\n", r.ObjectID)
		return err
	}
	_, err := fmt.Fprintf(w, "info %v\n", data)
	return err
}

func cov85CheckCmd(t *testing.T, root string) *cobra.Command {
	t.Helper()
	cmd := newSystemWave2CmdOnly(t, root, "json", nil)
	cmd.Flags().Bool("verbose", false, "")
	cmd.Flags().Int("tier", 0, "")
	cmd.Flags().String("snapshot", "", "")
	cmd.Flags().Bool("ignore-warnings", false, "")
	cmd.Flags().String("fail-level", "", "")
	return cmd
}

func TestCov85CheckOutputHelpers_CommandStringAndSnapshot(t *testing.T) {
	root := t.TempDir()
	cmd := cov85CheckCmd(t, root)
	for flag, val := range map[string]string{"verbose": "true", "tier": "2"} {
		if err := cmd.Flags().Set(flag, val); err != nil {
			t.Fatalf("set %s: %v", flag, err)
		}
	}
	if got := getFormatString(cmd); got != "json" {
		t.Fatalf("getFormatString = %q, want json", got)
	}
	got := buildCommandString(cmd)
	for _, want := range []string{"system check", "--verbose", "--format json", "--tier 2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("command string %q missing %q", got, want)
		}
	}

	ctx := cli.ContextForProjectRoot(root)
	results := []CheckResult{{ObjectID: "G-COV85", ObjectKind: "goal"}}
	if err := handleSnapshot(cmd, ctx, results, ""); err != nil {
		t.Fatalf("empty snapshot path must be a no-op: %v", err)
	}
	if err := cmd.Flags().Set("format", "yaml"); err != nil {
		t.Fatalf("set format: %v", err)
	}
	if got := getFormatString(cmd); got != "yaml" {
		t.Fatalf("explicit --format must win: got %q", got)
	}
	bare := &cobra.Command{Use: "bare"}
	if got := getFormatString(bare); got != string(cli.GetFormat(bare)) {
		t.Fatalf("no --format flag must fall back to cli.GetFormat: got %q", got)
	}
}

func TestCov85CheckOutputHelpers_StreamingToFileAndFailures(t *testing.T) {
	root := t.TempDir()
	cmd := cov85CheckCmd(t, root)
	ctx := cli.ContextForProjectRoot(root)
	outPath := filepath.Join(root, "out.jsonl")

	empty := &OutputResultsContext{Handler: &cov85StreamHandler{streaming: true}, OutputPath: outPath}
	if err := handleStreamingFormat(cmd, ctx, nil, empty); err != nil || fileutil.Exists(outPath) {
		t.Fatalf("empty stream must not create a file: err=%v exists=%v", err, fileutil.Exists(outPath))
	}

	outCtx := &OutputResultsContext{
		Handler:       &cov85StreamHandler{streaming: true},
		OutputPath:    outPath,
		BufferCount:   2,
		BufferSummary: map[string]int{"create": 2},
	}
	results := []CheckResult{{ObjectID: "G-A"}, {ObjectID: "G-B"}}
	if err := handleStreamingFormat(cmd, ctx, results, outCtx); err != nil {
		t.Fatalf("handleStreamingFormat: %v", err)
	}
	data, err := fileutil.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read stream output: %v", err)
	}
	if !strings.Contains(string(data), "result G-A\nresult G-B\n") || !strings.Contains(string(data), "buffer_info") {
		t.Fatalf("stream output = %q", data)
	}

	failResult := &OutputResultsContext{Handler: &cov85StreamHandler{streaming: true, failOn: 1}}
	if err := handleStreamingFormat(cmd, ctx, results, failResult); err == nil || !strings.Contains(err.Error(), "failed to stream result") {
		t.Fatalf("result stream failure = %v", err)
	}
	failBuffer := &OutputResultsContext{Handler: &cov85StreamHandler{streaming: true, failOn: 3}, BufferCount: 1}
	if err := handleStreamingFormat(cmd, ctx, results, failBuffer); err == nil {
		t.Fatal("buffer info stream failure must be returned")
	}
	badPath := &OutputResultsContext{Handler: &cov85StreamHandler{streaming: true}, OutputPath: filepath.Join(root, "no", "such", "dir", "o.jsonl")}
	if err := handleStreamingFormat(cmd, ctx, results, badPath); err == nil || !strings.Contains(err.Error(), "failed to create output file") {
		t.Fatalf("uncreatable output file = %v", err)
	}
	if w, f, err := setupOutputWriter(nil, ""); err != nil || f != nil || w == nil {
		t.Fatalf("setupOutputWriter(nil) = (%v, %v, %v)", w, f, err)
	}
}

func TestCov85CheckOutputHelpers_NonStreamingAndLegacyFormats(t *testing.T) {
	root := t.TempDir()
	results := []CheckResult{{ObjectID: "G-COV85", ObjectKind: "goal", Issues: []Issue{{Tier: 2, Category: "schema", Message: "cov85 warning"}}}}
	ctx := cli.ContextForProjectRoot(root)

	cmd, out := newSystemWave2CmdOut(t, root, "yaml", nil)
	yamlCtx := &OutputResultsContext{Format: cli.OutputFormat("yaml"), FormatStr: "yaml", Handler: &cov85StreamHandler{}}
	if err := handleNonStreamingFormat(cmd, results, yamlCtx); err != nil || !strings.Contains(out.String(), "G-COV85") {
		t.Fatalf("non-streaming yaml: err=%v out=%q", err, out.String())
	}
	if err := handleNonStreamingFormat(cmd, results, &OutputResultsContext{}); err != nil {
		t.Fatalf("nil handler must be a no-op: %v", err)
	}
	if err := handleTableFormat(cmd, ctx, results, &OutputResultsContext{Format: cli.FormatJSON, FormatStr: "json"}); err != nil {
		t.Fatalf("table handler on json format must be a no-op: %v", err)
	}

	for _, format := range []string{"jsonl", "json", "yaml", "table", "csv"} {
		cmd, out := newSystemWave2CmdOut(t, root, format, nil)
		legacy := &OutputResultsContext{Format: cli.OutputFormat(format), FormatStr: format}
		if err := handleLegacyFormat(cmd, ctx, results, legacy); err != nil {
			t.Fatalf("legacy %s: %v", format, err)
		}
		if !strings.Contains(out.String(), "G-COV85") && !strings.Contains(out.String(), "cov85 warning") {
			t.Fatalf("legacy %s output missing result: %q", format, out.String())
		}
	}
}
