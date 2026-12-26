package objects

import (
	"path/filepath"
	"testing"
)

func TestWalkYAMLDir_RecordsTraversalError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	issues, err := walkYAMLDir(missing, func(string, []byte) error { return nil })
	if err != nil {
		t.Fatalf("walkYAMLDir returned top-level error: %v", err)
	}
	if len(issues) != 1 {
		t.Fatalf("walkYAMLDir issues = %d, want 1 recorded traversal error", len(issues))
	}
	if issues[0].Err == nil {
		t.Fatal("recorded traversal issue has no error")
	}
}
