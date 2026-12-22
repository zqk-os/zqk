package test

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestDashboardState_RenderStructuredJSON(t *testing.T) {
	cmd := &cobra.Command{Use: "dashboard"}
	cmd.Flags().String("format", "table", "")
	if err := cmd.Flags().Set("format", "json"); err != nil {
		t.Fatal(err)
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	renderErr := NewDashboardState().renderStructured(cmd, "active")
	os.Stdout = original
	_ = writer.Close()
	out, _ := io.ReadAll(reader)
	_ = reader.Close()
	if renderErr != nil {
		t.Fatalf("renderStructured: %v", renderErr)
	}
	if strings.Contains(string(out), "\x1b[") {
		t.Fatalf("structured output contains ANSI escapes: %q", out)
	}
	var payload map[string]any
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatalf("structured output is not JSON: %v\n%s", err, out)
	}
	if payload["view"] != "active" {
		t.Fatalf("view = %v, want active", payload["view"])
	}
	if _, ok := payload["dashboard"]; !ok {
		t.Fatalf("missing dashboard payload: %s", out)
	}
}
