package bldr_v2_test

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/packs/work/bldr_v2"
)

func TestBacklogItemBuilder_CodeLocation(t *testing.T) {
	b := bldr_v2.NewBacklogItemBuilder()
	spec := b.Build()

	field, ok := spec.Fields["code_location"]
	if !ok {
		t.Fatalf("Expected 'code_location' field on backlog_item spec")
	}
	purpose := fieldChecklistPurpose(field)
	if !strings.Contains(purpose, "git repository used to resolve commit_hashes") {
		t.Fatalf("code_location purpose must document git repo path for commit_hashes, got %q", purpose)
	}
}

func TestBacklogItemBuilder_CommitHashesPatternAllowsRepoPathSHA(t *testing.T) {
	b := bldr_v2.NewBacklogItemBuilder()
	spec := b.Build()
	field, ok := spec.Fields["commit_hashes"]
	if !ok {
		t.Fatalf("Expected commit_hashes field")
	}
	pattern := fieldValidationPattern(field)
	want := `^(?:/?[A-Za-z0-9_./~-]+:)?[A-Za-z0-9_-]{1,40}$`
	if pattern != want {
		t.Fatalf("commit_hashes pattern = %q, want %q", pattern, want)
	}
}

func fieldChecklistPurpose(field any) string {
	m, ok := field.(map[string]any)
	if !ok {
		return ""
	}
	checklist, _ := m["checklist"].(map[string]any)
	purpose, _ := checklist["purpose"].(string)
	return purpose
}

func fieldValidationPattern(field any) string {
	m, ok := field.(map[string]any)
	if !ok {
		return ""
	}
	validation, _ := m["validation"].(map[string]any)
	pattern, _ := validation["pattern"].(string)
	return pattern
}
