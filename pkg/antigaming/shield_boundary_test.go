package antigaming

import (
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestNormalizeShieldConfig_PreservesCustomFieldsWhenPrefixesEmpty(t *testing.T) {
	t.Parallel()

	cfg := normalizeShieldConfig(ShieldConfig{
		LeafSaturationLimit:   12,
		ExternalFrontierBonus: 1.75,
	})
	if cfg.LeafSaturationLimit != 12 {
		t.Fatalf("expected custom LeafSaturationLimit=12 to be preserved, got %d", cfg.LeafSaturationLimit)
	}
	if cfg.ExternalFrontierBonus != 1.75 {
		t.Fatalf("expected custom ExternalFrontierBonus=1.75 to be preserved, got %v", cfg.ExternalFrontierBonus)
	}
	if len(cfg.ExternalFrontierPrefixes) == 0 {
		t.Fatal("expected default ExternalFrontierPrefixes to be populated")
	}
}

func TestIsExternalFrontier_EnforcesPathSegmentBoundary(t *testing.T) {
	t.Parallel()

	prefixes := []string{"", "  ", "pkg/api", "cmd/"}

	if !isExternalFrontier("pkg/api/client.go", prefixes) {
		t.Fatal("expected pkg/api/client.go to match pkg/api")
	}
	if !isExternalFrontier("./pkg/api", prefixes) {
		t.Fatal("expected exact ./pkg/api to match pkg/api")
	}
	if !isExternalFrontier("cmd/zqk/main.go", prefixes) {
		t.Fatal("expected cmd/zqk/main.go to match cmd/")
	}
	if isExternalFrontier("pkg/api_internal/math.go", prefixes) {
		t.Fatal("expected pkg/api_internal/math.go NOT to spoof pkg/api frontier")
	}
	if isExternalFrontier("pkg/math/filter.go", prefixes) {
		t.Fatal("expected blank prefix entries NOT to match arbitrary paths")
	}
}

func TestCalculateAntiGamingShield_SaturatedDomainsSortedDeterministically(t *testing.T) {
	t.Parallel()

	cfg := ShieldConfig{
		LeafSaturationLimit:      1,
		ExternalFrontierBonus:    1.25,
		ExternalFrontierPrefixes: []string{"pkg/api"},
	}

	items := []map[string]any{
		{objects.FieldKeyCategory: "zeta", objects.FieldKeyCodeLocation: []string{"pkg/api/a.go"}},
		{objects.FieldKeyCategory: "zeta", objects.FieldKeyCodeLocation: []string{"pkg/api/b.go"}},
		{objects.FieldKeyCategory: "alpha", objects.FieldKeyCodeLocation: []string{"pkg/api/c.go"}},
		{objects.FieldKeyCategory: "alpha", objects.FieldKeyCodeLocation: []string{"pkg/api/d.go"}},
		{objects.FieldKeyCategory: "middle", objects.FieldKeyCodeLocation: []string{"pkg/api/e.go"}},
		{objects.FieldKeyCategory: "middle", objects.FieldKeyCodeLocation: []string{"pkg/api/f.go"}},
	}

	report := CalculateAntiGamingShield(items, cfg)
	if !slices.IsSorted(report.SaturatedDomains) {
		t.Fatalf("expected SaturatedDomains to be sorted, got %v", report.SaturatedDomains)
	}
	want := []string{"alpha", "api", "middle", "zeta"}
	if !slices.Equal(report.SaturatedDomains, want) {
		t.Fatalf("expected SaturatedDomains=%v, got %v", want, report.SaturatedDomains)
	}
	if len(report.Warnings) == 0 || !strings.Contains(report.Warnings[0], "alpha, api, middle, zeta") {
		t.Fatalf("expected deterministic sorted warning, got %v", report.Warnings)
	}
}
