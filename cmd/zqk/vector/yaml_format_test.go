package vector

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestVectorCmd_YamlFormat(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())

	listCmd := NewVectorCmd()
	var listBuf bytes.Buffer
	listCmd.SetOut(&listBuf)
	listCmd.SetErr(&listBuf)
	listCmd.SetArgs([]string{"list", "-f", "yaml"})
	if err := listCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("vector list -f yaml failed: %v", err)
	}
	if !strings.Contains(listBuf.String(), "dimension:") {
		t.Fatalf("expected YAML vector list output containing dimension:, got:\n%s", listBuf.String())
	}

	evalCmd := NewVectorCmd()
	var evalBuf bytes.Buffer
	evalCmd.SetOut(&evalBuf)
	evalCmd.SetErr(&evalBuf)
	evalCmd.SetArgs([]string{"evaluate", "-f", "yaml"})
	if err := evalCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("vector evaluate -f yaml failed: %v", err)
	}
	if !strings.Contains(evalBuf.String(), "overall_health_score:") {
		t.Fatalf("expected YAML vector evaluate output containing overall_health_score:, got:\n%s", evalBuf.String())
	}
}
