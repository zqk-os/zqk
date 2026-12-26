package storage

import "testing"

func TestEphemeralSystemKindsExcludeSessionsAndKeepWorkKinds(t *testing.T) {
	for _, kind := range []string{
		"audit_event",
		"change_journal_entry",
		"audit_aggregation_metric",
		"base_metric",
		"command_metric",
		"file_lock_metric",
		"code_quality_metric",
		"kind_mapping_metric",
		"scheduler_health_metric",
		"zqk_session",
		"mcp_session",
	} {
		if !IsEphemeralSystemKind(kind) {
			t.Errorf("%s should be an ephemeral system kind", kind)
		}
	}
	for _, kind := range []string{"scheduler_job", "agent_instruction", "verification_matrix", "goal"} {
		if IsEphemeralSystemKind(kind) {
			t.Errorf("%s should stay in the default scope", kind)
		}
	}
	for _, kind := range SystemCheckIncludedHighVolumeKinds() {
		if !IsHighVolumeKindForCache(kind) {
			t.Errorf("%s is expected to be omitted from the object ID cache as a high-volume kind", kind)
		}
	}
}
