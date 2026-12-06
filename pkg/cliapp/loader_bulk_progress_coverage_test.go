package cli

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestConfigureRequirementsAndAsyncProgressHelpers(t *testing.T) {
	cmd := &cobra.Command{Use: "demo"}
	ConfigureRequirements(cmd, true, false)
	if cmd.Annotations[AnnRequiresSession] != "true" {
		t.Fatalf("expected session=true, got %q", cmd.Annotations[AnnRequiresSession])
	}
	if cmd.Annotations[AnnRequiresStorage] != "false" {
		t.Fatalf("expected storage=false, got %q", cmd.Annotations[AnnRequiresStorage])
	}

	// Non-TTY buffer should be a safe no-op.
	ClearSpinner()
	var buf bytes.Buffer
	ClearLineIfInteractive(&buf)
}

func TestOutputBulkResult_NilAndFallbackPaths(t *testing.T) {
	cmd := &cobra.Command{Use: "bulk"}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))

	// Nil result is a no-op.
	OutputBulkResult(cmd, nil, "json", "create")
	if out.Len() != 0 {
		t.Fatalf("expected no output for nil result, got %q", out.String())
	}

	res := &storage.BulkResult{
		TotalCount:   2,
		SuccessCount: 1,
		FailureCount: 1,
		Results:      []map[string]any{{"id": "GOAL-1"}},
		Errors: []storage.BulkOperationError{
			{ID: "GOAL-2", Index: 1, Message: "validation failed"},
		},
	}

	// Standard structured output path.
	OutputBulkResult(cmd, res, "json", "create")
	if !strings.Contains(out.String(), "GOAL-1") {
		t.Fatalf("expected output containing GOAL-1, got %q", out.String())
	}

	// Force FormatOutput error via invalid --format flag so legacy clipkg.OutputBulkResult fallback runs.
	out.Reset()
	cmd.Flags().StringP("format", "f", "unsupported-fmt", "")
	_ = cmd.Flags().Set("format", "unsupported-fmt")
	OutputBulkResult(cmd, res, "json", "create")
	if !strings.Contains(out.String(), "GOAL-1") {
		t.Fatalf("expected legacy json fallback output containing GOAL-1, got %q", out.String())
	}

	// Legacy fallback defaults unknown format string to JSON output.
	out.Reset()
	OutputBulkResult(cmd, res, "invalid-legacy-fmt", "delete")
	if !strings.Contains(out.String(), `"delete"`) {
		t.Fatalf("expected fallback JSON output containing delete, got %q", out.String())
	}
}

func TestDataLoader_PipedStdinAndLoadFromStdin(t *testing.T) {
	withPipedStdin := func(t *testing.T, content string, fn func()) {
		t.Helper()
		orig := os.Stdin
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe failed: %v", err)
		}
		if _, err := w.WriteString(content); err != nil {
			t.Fatalf("pipe write failed: %v", err)
		}
		_ = w.Close()
		os.Stdin = r
		t.Cleanup(func() {
			os.Stdin = orig
			_ = r.Close()
		})
		fn()
		os.Stdin = orig
		_ = r.Close()
	}

	dl := NewDataLoader(nil)

	withPipedStdin(t, "title: Piped Goal\nstatus: originated\n", func() {
		data, path, err := dl.LoadFromStdin()
		if err != nil {
			t.Fatalf("LoadFromStdin valid YAML failed: %v", err)
		}
		if path != "" || data["title"] != "Piped Goal" {
			t.Fatalf("unexpected LoadFromStdin result: data=%v path=%q", data, path)
		}
	})

	withPipedStdin(t, "   \n", func() {
		data, _, err := dl.LoadFromStdin()
		if err != nil {
			t.Fatalf("LoadFromStdin empty YAML unexpected error: %v", err)
		}
		if len(data) != 0 {
			t.Fatalf("expected empty map for whitespace stdin, got %v", data)
		}
	})

	withPipedStdin(t, "title: [unclosed", func() {
		if _, _, err := dl.LoadFromStdin(); err == nil {
			t.Fatal("expected error for malformed YAML on stdin")
		}
	})

	withPipedStdin(t, "title: Via Piped Helper\n", func() {
		data, _, err := dl.loadFromStdinOrDraft(nil)
		if err != nil {
			t.Fatalf("loadFromStdinOrDraft failed: %v", err)
		}
		if data["title"] != "Via Piped Helper" {
			t.Fatalf("expected title 'Via Piped Helper', got %v", data["title"])
		}
	})

	withPipedStdin(t, "", func() {
		data, _, err := dl.loadFromPipedStdin(nil)
		if err != nil {
			t.Fatalf("loadFromPipedStdin empty unexpected error: %v", err)
		}
		if len(data) != 0 {
			t.Fatalf("expected empty map for empty piped stdin, got %v", data)
		}
	})
}
