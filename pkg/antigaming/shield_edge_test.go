package antigaming

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestNormalizeShieldConfig_Defaults(t *testing.T) {
	t.Parallel()

	norm := normalizeShieldConfig(ShieldConfig{})
	if norm.LeafSaturationLimit != 5 {
		t.Fatalf("expected LeafSaturationLimit=5, got %d", norm.LeafSaturationLimit)
	}
	if norm.ExternalFrontierBonus != 1.25 {
		t.Fatalf("expected ExternalFrontierBonus=1.25, got %v", norm.ExternalFrontierBonus)
	}
	if len(norm.ExternalFrontierPrefixes) == 0 {
		t.Fatal("expected default ExternalFrontierPrefixes")
	}

	custom := normalizeShieldConfig(ShieldConfig{
		LeafSaturationLimit:      0,
		ExternalFrontierBonus:    0,
		ExternalFrontierPrefixes: []string{"cmd/"},
	})
	if custom.LeafSaturationLimit != 5 || custom.ExternalFrontierBonus != 1.25 || len(custom.ExternalFrontierPrefixes) != 1 {
		t.Fatalf("unexpected custom normalized config: %+v", custom)
	}
}

func TestExtractLocationsDomainsAndStringVal(t *testing.T) {
	t.Parallel()

	if got := stringVal("hello"); got != "hello" {
		t.Fatalf("expected hello, got %q", got)
	}
	if got := stringVal(123); got != "" {
		t.Fatalf("expected empty string for non-string, got %q", got)
	}

	itemAny := map[string]any{
		objects.FieldKeyCategory:     "security",
		objects.FieldKeyCodeLocation: []any{" ./pkg/net/client.go ", 42},
		objects.FieldKeyComponents:   []any{" auth ", 99},
	}
	locs := extractLocations(itemAny)
	if len(locs) != 2 || locs[0] != "./pkg/net/client.go" || locs[1] != "" {
		t.Fatalf("unexpected extracted locations: %v", locs)
	}

	domains := extractItemDomains(itemAny, locs)
	domainSet := make(map[string]bool, len(domains))
	for _, d := range domains {
		domainSet[d] = true
	}
	for _, want := range []string{"security", "auth", "net"} {
		if !domainSet[want] {
			t.Errorf("expected domain %q in %v", want, domains)
		}
	}

	// String-typed components slice
	itemStr := map[string]any{
		objects.FieldKeyComponents: []string{"storage", " "},
	}
	strDomains := extractItemDomains(itemStr, nil)
	if len(strDomains) != 1 || strDomains[0] != "storage" {
		t.Fatalf("expected [storage], got %v", strDomains)
	}

	// Empty item falls back to "default" domain
	fallback := extractItemDomains(map[string]any{}, nil)
	if len(fallback) != 1 || fallback[0] != "default" {
		t.Fatalf("expected [default], got %v", fallback)
	}

	// Empty distribution diversity defaults uniqueDomains to 1
	if got := calculateDomainDiversity(1, map[string]int{}); got != 1.0 {
		t.Fatalf("expected diversity 1.0 for empty dist with 1 item, got %v", got)
	}
}
