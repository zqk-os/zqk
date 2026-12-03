package mcp

import (
	"context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestBuildCLICommandResultFromOutput_NonJSONFormats(t *testing.T) {
	t.Run("table format returns structured output without parse_error", func(t *testing.T) {
		tableOut := "Objects (1):\nID         STATUS\nBLI-14031  ready\n"
		res := BuildCLICommandResultFromOutput(
			"object list",
			[]string{"object", "list", "--kind", "backlog_item", "--format", "table", "--context", "mcp"},
			tableOut,
			"",
			nil,
		)
		if ok, _ := res["success"].(bool); !ok {
			t.Fatalf("expected success=true for --format table, got %+v", res)
		}
		if errType, _ := res["error_type"].(string); errType == "parse_error" {
			t.Fatalf("did not expect parse_error for --format table, got %+v", res)
		}
		if gotFmt, _ := res[objects.FieldKeyFormat].(string); gotFmt != "table" {
			t.Fatalf("expected format=table, got %q", gotFmt)
		}
		if out, _ := res["output"].(string); !strings.Contains(out, "BLI-14031") {
			t.Fatalf("expected table output to contain BLI-14031, got %q", out)
		}
	})

	t.Run("yaml format returns structured output without parse_error", func(t *testing.T) {
		yamlOut := "objects:\n  - id: BLI-14031\n    status: ready\n"
		res := BuildCLICommandResultFromOutput(
			"object list",
			[]string{"object", "list", "--format=yaml", "--context", "mcp"},
			yamlOut,
			"",
			nil,
		)
		if ok, _ := res["success"].(bool); !ok {
			t.Fatalf("expected success=true for --format=yaml, got %+v", res)
		}
		if gotFmt, _ := res[objects.FieldKeyFormat].(string); gotFmt != "yaml" {
			t.Fatalf("expected format=yaml, got %q", gotFmt)
		}
	})

	t.Run("default json format still reports parse_error on non-JSON stdout", func(t *testing.T) {
		res := BuildCLICommandResultFromOutput(
			"object count",
			[]string{"object", "count", "--kind", "backlog_item", "--context", "mcp"},
			"Namespace: default\n1\n",
			"",
			nil,
		)
		if ok, _ := res["success"].(bool); ok {
			t.Fatalf("expected success=false on non-JSON default output, got %+v", res)
		}
		if errType, _ := res["error_type"].(string); errType != "parse_error" {
			t.Fatalf("expected error_type=parse_error, got %q", errType)
		}
	})
}

func TestHandleObjectList_TableFormatViaMCPServer(t *testing.T) {
	server := NewServer()
	server.SetProjectRoot(t.TempDir())
	server.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	RegisterCommonTools(server)

	server.SetInProcessCLIRunner(func(_ context.Context, commandPath string, cmdArgs []string) (any, error) {
		tableOut := "Objects (1):\nID         TITLE\nBLI-14031  Table Test\n"
		return BuildCLICommandResultFromOutput(commandPath, cmdArgs, tableOut, "", nil), nil
	})

	res, err := HandleObjectList(context.Background(), server, map[string]any{
		objects.FieldKeyKind:   "backlog_item",
		objects.FieldKeyFormat: "table",
	})
	if err != nil {
		t.Fatalf("HandleObjectList(format=table) returned error: %v", err)
	}
	resMap, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", res)
	}
	if okVal, _ := resMap["success"].(bool); !okVal {
		t.Fatalf("expected success=true, got %+v", resMap)
	}
	if errType, _ := resMap["error_type"].(string); errType == "parse_error" {
		t.Fatalf("unexpected parse_error for format=table: %+v", resMap)
	}
}
