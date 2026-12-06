package mutate

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestMutateCmd_YamlFormat(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())

	cmd := NewMutateCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{
		`BEGIN; LET $p = UPSERT priority_plan { title: "YAML Plan", priority_tier: "P1", status: "in_progress" }; COMMIT;`,
		"--dry-run",
		"--format", "yaml",
	})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("mutate --format yaml failed: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "transactionid:") && !strings.Contains(out, "transaction_id:") {
		t.Fatalf("expected YAML transaction output, got:\n%s", out)
	}
}
