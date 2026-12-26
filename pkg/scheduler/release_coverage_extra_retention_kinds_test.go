package scheduler

import (
	"testing"
)

func TestReleaseCoverageExtraCatalogKinds(t *testing.T) {
	catalog := []string{
		"roadmap", "goal", "requirement", "milestone", "policy", "rule", "template", "persona", "role",
		"object_spec", "doc_entry", "capability", "important_date", "vocabulary_scheme", "glossary_term",
		"glossary_term_relation", "brand", "organization", "division", "department", "team",
		"team_configuration", "keystore_entry", "auth_strategy", "account",
		"prompt_template", "agent_skill", "watchdog_registration", "lifecycle", "resolver", "namespace",
		"namespace_registry", "provider_profile", "scenario", "strategic_context",
		"field_registry", "extensible_object", "command_spec", "partnership", "corporate_initiative",
		"organizational_change", "stakeholder_profile", "library", "workflow", "vitality_report",
		"maturation_report", "risk_blocker", "capacity_advertisement", "compute_advertisement",
		"fission_event", "partner_profile", "provider_profile_relation", "stakeholder_profile_relation",
		"question",
	}
	for _, kind := range catalog {
		if !isCatalogKind(kind) {
			t.Errorf("%q should be a catalog kind", kind)
		}
	}
	for _, kind := range []string{"", "backlog_item", "audit_event", "Goal"} {
		if isCatalogKind(kind) {
			t.Errorf("%q should not be a catalog kind", kind)
		}
	}
}

func TestReleaseCoverageExtraSkipArchiveForOldestIDsPath(t *testing.T) {
	if skipArchiveForOldestIDsPath("goal", nil) && !isHighVolumeKind("goal") {
		t.Fatal("non-high-volume kind skipped archive")
	}
	if skipArchiveForOldestIDsPath("audit_event", []string{"open"}) {
		t.Fatal("protected statuses should keep archive behavior")
	}
	for _, kind := range []string{"audit_event", "event", "goal"} {
		want := isHighVolumeKind(kind)
		if got := skipArchiveForOldestIDsPath(kind, nil); got != want {
			t.Errorf("skipArchiveForOldestIDsPath(%q, nil) = %v, want %v", kind, got, want)
		}
	}
}
