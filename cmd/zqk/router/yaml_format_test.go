package router

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRouterCmd_YamlFormat(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())

	evalCmd := NewRouterCmd()
	var evalBuf bytes.Buffer
	evalCmd.SetOut(&evalBuf)
	evalCmd.SetErr(&evalBuf)
	evalCmd.SetArgs([]string{"eval", "--format", "yaml", "grep -rn foo pkg/"})
	if err := evalCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("router eval --format yaml failed: %v", err)
	}
	if !strings.Contains(evalBuf.String(), "action:") {
		t.Fatalf("expected YAML router eval output containing action:, got:\n%s", evalBuf.String())
	}

	statsCmd := NewRouterCmd()
	var statsBuf bytes.Buffer
	statsCmd.SetOut(&statsBuf)
	statsCmd.SetErr(&statsBuf)
	statsCmd.SetArgs([]string{"stats", "--format", "yaml"})
	if err := statsCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("router stats --format yaml failed: %v", err)
	}
	if !strings.Contains(statsBuf.String(), "routerequeststotal:") && !strings.Contains(statsBuf.String(), "route_requests_total:") {
		t.Fatalf("expected YAML router stats output, got:\n%s", statsBuf.String())
	}
}
