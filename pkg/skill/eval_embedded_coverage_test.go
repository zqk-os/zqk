package skill

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvaluateEmbeddedAgentSkillYAML_AllValidationBranches(t *testing.T) {
	t.Parallel()

	t.Run("invalid_yaml", func(t *testing.T) {
		res := EvaluateEmbeddedAgentSkillYAML("broken.yaml", []byte(":\t:bad: [yaml"), nil)
		if res.SealOK || res.SchemaOK || res.RulesOK {
			t.Fatalf("expected all flags false on invalid yaml, got %+v", res)
		}
		if !hasIssueCode(res.Issues, "invalid_yaml") {
			t.Fatalf("expected invalid_yaml issue, got %+v", res.Issues)
		}
	})

	t.Run("missing_required_fields_and_invalid_kind", func(t *testing.T) {
		raw := []byte("kind: wrong_kind\nschema_version: not-semver\n")
		res := EvaluateEmbeddedAgentSkillYAML("empty.yaml", raw, nil)
		if res.SchemaOK {
			t.Fatalf("expected SchemaOK=false, got %+v", res)
		}
		for _, code := range []string{"invalid_kind", "missing_id", "missing_title", "missing_description", "invalid_version", "empty_body"} {
			if !hasIssueCode(res.Issues, code) {
				t.Errorf("expected issue code %q in %+v", code, res.Issues)
			}
		}
	})

	t.Run("missing_markdown_heading", func(t *testing.T) {
		raw := []byte("kind: agent_skill\nid: ASK-TEST-1\ntitle: Test Skill\ninstructions_summary: Summary line\nschema_version: 1.0.0\ninstructions: |\n  Plain text without any markdown heading.\n")
		res := EvaluateEmbeddedAgentSkillYAML("no_heading.yaml", raw, nil)
		if res.SchemaOK {
			t.Fatalf("expected SchemaOK=false on missing heading, got %+v", res)
		}
		if !hasIssueCode(res.Issues, "missing_heading") {
			t.Fatalf("expected missing_heading issue, got %+v", res.Issues)
		}
	})

	t.Run("valid_embedded_skill", func(t *testing.T) {
		raw := []byte("kind: agent_skill\nid: ASK-TEST-OK\ntitle: Valid Skill\ninstructions_summary: Valid summary\nschema_version: 1.0.0\ninstructions: |\n  # Valid Skill\n\n  Follow deterministic verification.\n")
		res := EvaluateEmbeddedAgentSkillYAML("valid.yaml", raw, nil)
		if !res.Passed || !res.SchemaOK || !res.RulesOK {
			t.Fatalf("expected valid embedded skill to pass, got %+v", res)
		}
		if res.Skill != "ASK-TEST-OK" {
			t.Fatalf("expected skill ID ASK-TEST-OK, got %q", res.Skill)
		}
	})
}

func TestLoadRuleFixturesDir_EdgeCases(t *testing.T) {
	t.Parallel()

	if _, err := LoadRuleFixturesDir(filepath.Join(t.TempDir(), "does-not-exist")); err == nil {
		t.Fatal("expected error for nonexistent fixtures directory")
	}

	emptyDir := t.TempDir()
	fixtures, err := LoadRuleFixturesDir(emptyDir)
	if err != nil {
		t.Fatalf("unexpected error on empty fixtures dir: %v", err)
	}
	if len(fixtures) != 0 {
		t.Fatalf("expected 0 fixtures, got %d", len(fixtures))
	}

	badYAMLDir := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(badYAMLDir, "broken.yaml"), []byte(":\t:bad: [yaml")); err != nil {
		t.Fatalf("write broken fixture: %v", err)
	}
	if _, err := LoadRuleFixturesDir(badYAMLDir); err == nil {
		t.Fatal("expected error for malformed YAML fixture")
	}
}

func hasIssueCode(issues []EvalIssue, code string) bool {
	for _, iss := range issues {
		if iss.Code == code {
			return true
		}
	}
	return false
}
