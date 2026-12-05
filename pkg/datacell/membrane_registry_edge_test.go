package datacell

import (
	"strings"
	"testing"
)

func TestMembraneReadPaths_AllAccessorsAndInactiveGuard(t *testing.T) {
	// Inactive guard returns empty strings for every accessor.
	inactive := MembraneReadPaths{}
	if inactive.FeatureFlagsPath() != "" ||
		inactive.TrayYAMLPath() != "" ||
		inactive.RuntimeManifestPath() != "" ||
		inactive.AgentChatChannelConfigPath() != "" ||
		inactive.AgentChatChannelEventsJSONLPath() != "" ||
		inactive.StewardEnqueueJSONLPath() != "" ||
		inactive.StewardMetricsJSONLPath() != "" ||
		inactive.StreamCurrentKindDir("") != "" ||
		inactive.CASEntityPrimaryDir("") != "" {
		t.Fatal("expected empty paths from inactive MembraneReadPaths")
	}

	root := t.TempDir()
	rp := RuntimeOrganismMembraneReadPaths(root)
	checks := map[string]string{
		"FeatureFlagsPath":                rp.FeatureFlagsPath(),
		"TrayYAMLPath":                    rp.TrayYAMLPath(),
		"RuntimeManifestPath":             rp.RuntimeManifestPath(),
		"AgentChatChannelConfigPath":      rp.AgentChatChannelConfigPath(),
		"AgentChatChannelEventsJSONLPath": rp.AgentChatChannelEventsJSONLPath(),
		"StewardEnqueueJSONLPath":         rp.StewardEnqueueJSONLPath(),
		"StewardMetricsJSONLPath":         rp.StewardMetricsJSONLPath(),
	}
	for name, got := range checks {
		if got == "" || !strings.HasPrefix(got, root) {
			t.Errorf("%s() = %q, want non-empty path under %q", name, got, root)
		}
	}

	if got := CellCASPrimaryDir(root, "goals"); got == "" || !strings.HasPrefix(got, root) || !strings.HasSuffix(got, "goals") {
		t.Fatalf("unexpected CellCASPrimaryDir: %q", got)
	}
}

func TestValidateMigrationOrder_AndStewardshipRegistry(t *testing.T) {
	if err := ValidateMigrationOrder(); err != nil {
		t.Fatalf("ValidateMigrationOrder failed: %v", err)
	}

	reg := NewStewardshipRegistry()
	reg.UpdateCount("goal", 3)
	reg.UpdateCount("backlog_item", 12)
	all := reg.GetAllCounts()
	if all["goal"] != 3 || all["backlog_item"] != 12 {
		t.Fatalf("unexpected GetAllCounts: %v", all)
	}
	// Mutating the returned copy must not affect the registry.
	all["goal"] = 999
	if got, ok := reg.GetCount("goal"); !ok || got != 3 {
		t.Fatalf("expected isolated copy from GetAllCounts, got (%d, %v)", got, ok)
	}

	if GetGlobalStewardshipRegistry() == nil {
		t.Fatal("expected non-nil global stewardship registry")
	}
}

func TestEnsureAgentChatChannelEventsDirForConfig_AndEffectiveStorageProfile(t *testing.T) {
	root := t.TempDir()
	cfg := DefaultAgentChatChannelConfig()
	if err := EnsureAgentChatChannelEventsDirForConfig(root, cfg); err != nil {
		t.Fatalf("EnsureAgentChatChannelEventsDirForConfig failed: %v", err)
	}
	if err := EnsureAgentChatChannelEventsDirForConfig("", cfg); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}

	d := CellKindDescriptor{Kind: "goal", CellID: "goal", ParsedProfile: ProfileCASEntity}
	if got := d.EffectiveStorageProfile(); got != ProfileCASEntity {
		t.Fatalf("expected ProfileCASEntity, got %q", got)
	}
}
