package agentonboard

import (
	"testing"
)

func TestNormalizeVendorFilter_AgentKeepsOnboardIDAndGrokAliases(t *testing.T) {

	agentFilter := NormalizeVendorFilter("agent")
	if _, ok := agentFilter[VendorAgent]; !ok {
		t.Fatalf("NormalizeVendorFilter(agent) must keep onboard id %q, got %+v", VendorAgent, agentFilter)
	}
	if _, rewritten := agentFilter[VendorID("antigravity")]; rewritten {
		t.Fatalf("NormalizeVendorFilter(agent) must not rewrite to registry id antigravity, got %+v", agentFilter)
	}
	matchedAgent := FilterVendors(KnownVendors(), agentFilter)
	if len(matchedAgent) != 1 || matchedAgent[0].ID != VendorAgent {
		t.Fatalf("FilterVendors(--vendors agent) must include agent, got %+v", matchedAgent)
	}

	for _, alias := range []string{"grok", "grok-build", "grok_build"} {
		filter := NormalizeVendorFilter(alias)
		if _, ok := filter[VendorGrokBuild]; !ok {
			t.Fatalf("NormalizeVendorFilter(%q) must include %q, got %+v", alias, VendorGrokBuild, filter)
		}
		matched := FilterVendors(KnownVendors(), filter)
		if len(matched) != 1 || matched[0].ID != VendorGrokBuild {
			t.Fatalf("FilterVendors(--vendors %s) must include grok_build, got %+v", alias, matched)
		}
	}

	t.Setenv("GROK_SESSION_ID", "test-session")
	t.Setenv("ZQK_TEST_ALLOW_HOST_ENV", "")
	if isGrokBuildHostEnv() {
		t.Fatal("Grok host env detection must stay off during tests unless ZQK_TEST_ALLOW_HOST_ENV is set")
	}
	t.Setenv("ZQK_TEST_ALLOW_HOST_ENV", "1")
	if !isGrokBuildHostEnv() {
		t.Fatal("Grok host env detection must accept GROK_SESSION_ID when host env is allowed")
	}

	for _, keep := range []string{"ide", "cursor", "claude_code"} {
		filter := NormalizeVendorFilter(keep)
		want := VendorID(keep)
		if _, ok := filter[want]; !ok {
			t.Fatalf("NormalizeVendorFilter(%q) must keep %q, got %+v", keep, want, filter)
		}
		matched := FilterVendors(KnownVendors(), filter)
		if len(matched) != 1 || matched[0].ID != want {
			t.Fatalf("FilterVendors(--vendors %s) must include %s, got %+v", keep, want, matched)
		}
	}
}
