package query

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/storage"
)

func TestQueryCmd_YamlFormat(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{
		"MATCH (g:goal) RETURN g",
		"--format", "yaml",
	})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("query --format yaml failed: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "headers:") {
		t.Fatalf("expected YAML query result containing headers:, got:\n%s", out)
	}
}
