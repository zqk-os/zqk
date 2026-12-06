package agentonboard

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDeriveSkillSlug_AllPrecedencePaths(t *testing.T) {
	cases := []struct {
		name string
		obj  map[string]any
		want string
	}{
		{"explicit_slug", map[string]any{"slug": "Custom Slug", "name": "Other"}, "custom-slug"},
		{"explicit_name", map[string]any{"name": "My Skill Name"}, "my-skill-name"},
		{"semantic_system_id", map[string]any{objects.FieldKeyID: "ASK-SYSTEM-ARCH-DESIGN"}, "arch-design"},
		{"semantic_community_id", map[string]any{objects.FieldKeyID: "ASK-COMMUNITY-QA-VERIFY"}, "qa-verify"},
		{"nanos_hex_uses_title", map[string]any{
			objects.FieldKeyID:    "ASK-1796462978341450000-e66ba8a1",
			objects.FieldKeyTitle: "Kernel Hygiene Auditor",
		}, "kernel-hygiene-auditor"},
		{"nanos_hex_no_title_falls_back_to_id", map[string]any{
			objects.FieldKeyID: "ASK-1796462978341450000-e66ba8a1",
		}, "1796462978341450000-e66ba8a1"},
		{"empty_object", map[string]any{}, ""},
	}
	for _, tc := range cases {
		if got := DeriveSkillSlug(tc.obj); got != tc.want {
			t.Errorf("%s: DeriveSkillSlug = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestResolveKernelSkillMetaAndRenderMarkdown_Boundaries(t *testing.T) {
	// Empty title/summary/description falls back to slug.
	title, desc := resolveKernelSkillMeta("fallback-slug", map[string]any{})
	if title != "fallback-slug" || desc != "fallback-slug" {
		t.Fatalf("got (%q, %q), want fallback-slug", title, desc)
	}

	// Summary with "---" and extra whitespace is normalized.
	title, desc = resolveKernelSkillMeta("s", map[string]any{
		objects.FieldKeyTitle:               "Title",
		objects.FieldKeyInstructionsSummary: "Line   one --- line two",
	})
	if title != "Title" || strings.Contains(desc, "---") || desc != "Line one -- line two" {
		t.Fatalf("unexpected normalized meta: (%q, %q)", title, desc)
	}

	// RenderKernelSkillMarkdown with empty instructions and RFC3339 updated_at.
	md := RenderKernelSkillMarkdown("demo-skill", map[string]any{
		objects.FieldKeyID:        "ASK-DEMO-001",
		objects.FieldKeyTitle:     "Demo Skill",
		objects.FieldKeyUpdatedAt: "2026-12-06T00:00:00Z",
	})
	if !strings.Contains(md, "name: demo-skill") || !strings.Contains(md, "# Demo Skill") {
		t.Fatalf("unexpected rendered markdown:\n%s", md)
	}
}

func TestPrimeJSONAndHookHelpers_Boundaries(t *testing.T) {
	// isManagedClaudeHookEntry non-map / missing hooks / non-map hook entries.
	if isManagedClaudeHookEntry("not-a-map", "zqk") {
		t.Fatal("expected false for non-map entry")
	}
	if isManagedClaudeHookEntry(map[string]any{"hooks": "not-a-slice"}, "zqk") {
		t.Fatal("expected false for non-slice hooks")
	}
	if isManagedClaudeHookEntry(map[string]any{"hooks": []any{"bad", map[string]any{"command": "other"}}}, "zqk") {
		t.Fatal("expected false when needle absent")
	}
	if !isManagedClaudeHookEntry(map[string]any{"hooks": []any{map[string]any{"command": "zqk hook"}}}, "zqk") {
		t.Fatal("expected true when needle matches")
	}

	// unmarshalJSONObject null -> empty map, invalid JSON -> error.
	m, err := unmarshalJSONObject([]byte("null"))
	if err != nil || m == nil || len(m) != 0 {
		t.Fatalf("expected empty non-nil map for null JSON, got (%#v, %v)", m, err)
	}
	if _, err := unmarshalJSONObject([]byte("{invalid")); err == nil {
		t.Fatal("expected error for invalid JSON")
	}

	// mergeJSONObjectWith empty existing, invalid existing, and mergeFn error.
	out, changed, err := mergeJSONObjectWith([]byte("   "), `{"default":true}`, func(map[string]any) (bool, error) {
		return false, nil
	})
	if err != nil || !changed || string(out) != `{"default":true}` {
		t.Fatalf("unexpected empty-merge result: (%q, %v, %v)", string(out), changed, err)
	}
	if _, _, err := mergeJSONObjectWith([]byte("{bad"), "{}", func(map[string]any) (bool, error) {
		return false, nil
	}); err == nil {
		t.Fatal("expected error for corrupt existing JSON")
	}
	wantErr := errors.New("merge boom")
	if _, _, err := mergeJSONObjectWith([]byte(`{}`), "{}", func(map[string]any) (bool, error) {
		return false, wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
}

func TestCollectEdgeSignals_MarkersAndStrongSignal(t *testing.T) {
	t.Setenv("NVIDIA_VISIBLE_DEVICES", "0")
	t.Setenv("SSH_CLIENT", "127.0.0.1 12345 22")

	root := t.TempDir()
	marker := paths.AgentRuntimeFile(root, "headless_edge.json")
	if err := fileutil.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(marker, []byte(`{"mode":"edge"}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	signals := CollectEdgeSignals(root)
	found := make(map[string]bool, len(signals))
	for _, s := range signals {
		if s.Present {
			found[s.ID] = true
		}
	}
	for _, id := range []string{"nvidia_visible_devices", "ssh_session", "headless_edge_marker"} {
		if !found[id] {
			t.Errorf("expected edge signal %q to be present, got %+v", id, signals)
		}
	}

	if AnyStrongEdgeSignal([]EdgeSignal{{ID: "ssh_session", Present: true}}) {
		t.Fatal("ssh_session alone should not count as strong edge signal")
	}
	if !AnyStrongEdgeSignal(signals) {
		t.Fatal("expected AnyStrongEdgeSignal to return true with nvidia/headless_edge_marker")
	}
}
