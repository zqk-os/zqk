package outboundguard

import (
	"testing"
)

func TestParseDenylist_ValidAndValidationErrors(t *testing.T) {
	t.Run("valid config with defaults and policy refs", func(t *testing.T) {
		raw := `
policy_refs:
  - POL-SEC-CUSTOM-001
private_destinations:
  - git.internal.corp
  - "*.corp.local"
  - my-private-org/
  - git@github.com:secret-org/*
rules:
  - label: project-codename
    pattern: ProjectOrion
    scope: publish
  - label: tracker-key
    pattern: '\bORION-[0-9]+\b'
    is_regex: true
    scope: any
  - label: default-scope-rule
    pattern: InternalOnly
`
		dl, err := ParseDenylist([]byte(raw))
		if err != nil {
			t.Fatalf("expected valid denylist, got error: %v", err)
		}
		if dl.PolicyID != "POL-SEC-CUSTOM-001" {
			t.Errorf("expected PolicyID POL-SEC-CUSTOM-001, got %q", dl.PolicyID)
		}
		if len(dl.rules) != 3 {
			t.Fatalf("expected 3 rules, got %d", len(dl.rules))
		}
		if dl.rules[2].scope != ScopePublish {
			t.Errorf("expected default scope %q, got %q", ScopePublish, dl.rules[2].scope)
		}

		// Publish kind matches both publish and any rules.
		pubLabels := dl.MatchLabels("Working on projectorion ticket ORION-42", KindPublish)
		if len(pubLabels) != 2 {
			t.Fatalf("expected 2 publish labels, got %v", pubLabels)
		}

		// Query kind matches only any-scoped rules.
		queryLabels := dl.MatchLabels("Working on projectorion ticket ORION-42", KindQuery)
		if len(queryLabels) != 1 || queryLabels[0] != "tracker-key" {
			t.Fatalf("expected only [tracker-key] for query kind, got %v", queryLabels)
		}
	})

	invalidCases := []struct {
		name string
		yaml string
	}{
		{name: "empty", yaml: "   "},
		{name: "malformed yaml", yaml: "rules: [unclosed"},
		{name: "missing label", yaml: "rules:\n  - pattern: foo\n"},
		{name: "missing pattern", yaml: "rules:\n  - label: foo\n"},
		{name: "invalid scope", yaml: "rules:\n  - label: foo\n    pattern: bar\n    scope: invalid\n"},
		{name: "invalid regex", yaml: "rules:\n  - label: badre\n    pattern: '[unclosed'\n    is_regex: true\n"},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseDenylist([]byte(tc.yaml)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestDenylist_IsPrivateDestination(t *testing.T) {
	dl, err := ParseDenylist([]byte(`
private_destinations:
  - git.internal.corp
  - "*.corp.local"
  - acme-private/
  - github.com/secret-org/secret-repo
  - git@github.com:vault-org/*
rules:
  - label: codename
    pattern: SecretCode
`))
	if err != nil {
		t.Fatalf("ParseDenylist failed: %v", err)
	}

	tests := []struct {
		dest    string
		private bool
	}{
		{"https://git.internal.corp/team/app.git", true},
		{"git@git.internal.corp:team/app.git", true},
		{"https://api.corp.local/v1/upload", true},
		{"https://github.com/acme-private/core.git", true},
		{"git@github.com:acme-private/core.git", true},
		{"github.com/secret-org/secret-repo", true},
		{"git@github.com:vault-org/anything.git", true},
		// Must NOT match public or spoofed destinations.
		{"https://github.com/public-org/repo.git", false},
		{"https://github.com/secret-org/other-repo.git", false},
		{"https://evil-git.internal.corp.attacker.com/x", false},
		{"https://github.com/evil/acme-private", false},
		{"", false},
	}

	for _, tt := range tests {
		got := dl.IsPrivateDestination(tt.dest)
		if got != tt.private {
			t.Errorf("IsPrivateDestination(%q) = %v, want %v", tt.dest, got, tt.private)
		}
	}
}
