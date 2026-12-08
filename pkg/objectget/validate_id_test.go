package objectget

import "testing"

func TestValidateLookupID(t *testing.T) {
	t.Parallel()

	valid := []string{
		"BLI-626",
		"BLI-1796528300197443000-be3cad14",
		"GOAL-77777",
		"PRI-STARTER-COMMUNITY-001",
		"account:admin",
		"account-system",
		"launch-t0",
		"DOC_1.2",
	}
	for _, id := range valid {
		if err := ValidateLookupID(id); err != nil {
			t.Errorf("ValidateLookupID(%q) unexpected error: %v", id, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		" BLI-1",
		"BLI-1 ",
		"/tmp/x/outside/o.yaml",
		"../outside/o.yaml",
		`..\outside\o.yaml`,
		"./o.yaml",
		".env",
		".zqk/state/file.json",
		"a/b",
		`a\b`,
		"foo..bar",
		"BLI-1\n",
		"BLI-1\x00",
		"BLI-1;id",
		"BLI-1 $(whoami)",
		"ВLI-1", // Cyrillic homoglyph 'В'
	}
	for _, id := range invalid {
		if err := ValidateLookupID(id); err == nil {
			t.Errorf("ValidateLookupID(%q) expected error, got nil", id)
		}
	}
}
