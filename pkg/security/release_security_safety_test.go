package security

import (
	"context"
	"testing"
)

func TestReleaseSecurity_BlankRootAndFlagInjectionGuards(t *testing.T) {
	t.Parallel()

	if _, err := AuditPayload("   ", DefaultAuditOptions()); err == nil {
		t.Fatal("AuditPayload(blank) expected error, got nil")
	}
	if err := VerifyLicenseIntegrity("   "); err == nil {
		t.Fatal("VerifyLicenseIntegrity(blank) expected error, got nil")
	}
	if _, err := AuditStaticVulnerabilities(context.Background(), "   ", "./..."); err == nil {
		t.Fatal("AuditStaticVulnerabilities(blank root) expected error, got nil")
	}
	if _, err := AuditStaticVulnerabilities(context.Background(), t.TempDir(), "   "); err == nil {
		t.Fatal("AuditStaticVulnerabilities(blank targetPkg) expected error, got nil")
	}
	if _, err := AuditStaticVulnerabilities(context.Background(), t.TempDir(), "-mode=binary"); err == nil {
		t.Fatal("AuditStaticVulnerabilities(flag injection) expected error, got nil")
	}
}

func TestParseAffectedVulnerabilitiesSingularAndPlural(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		output string
		want   int
	}{
		{"none", "No vulnerabilities found.", 0},
		{"zero", "Your code is affected by 0 vulnerabilities.", 0},
		{"singular", "Your code is affected by 1 vulnerability from 1 module.", 1},
		{"plural", "Your code is affected by 4 vulnerabilities from 2 modules.", 4},
		{"overflow", "Your code is affected by 99999999999999999999999999999 vulnerabilities.", 0},
	}
	for _, tc := range tests {
		if got := parseAffectedVulnerabilities(tc.output); got != tc.want {
			t.Errorf("%s: parseAffectedVulnerabilities() = %d, want %d", tc.name, got, tc.want)
		}
	}
}
