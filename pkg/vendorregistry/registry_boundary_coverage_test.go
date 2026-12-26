package vendorregistry

import (
	"reflect"
	"slices"
	"testing"
)

func TestBoundary_DefaultSingletonAndZeroValueRegistryInit(t *testing.T) {
	t.Parallel()

	def := Default()
	if def == nil {
		t.Fatal("Default() returned nil")
	}
	if def != defaultRegistry {
		t.Fatal("Default() did not return the package defaultRegistry singleton")
	}
	if got := def.Normalize("claude-code"); got != VendorClaudeCode {
		t.Fatalf("Default().Normalize(claude-code) = %q, want %q", got, VendorClaudeCode)
	}

	// Zero-value Registry lazily initializes both vendors and aliases maps on Register.
	var zero Registry
	if err := zero.Register(CapabilityDescriptor{
		ID:             "  Zero_Vendor  ",
		DisplayName:    "  Zero Vendor  ",
		Aliases:        []string{"", "   ", "zero_vendor", "ZV", "zv", "  Alt-ZV  "},
		ModelAliases:   map[string]string{"": "ignored", "fast": "   ", "  FAST  ": "  turbo  "},
		EnvMarkers:     []string{"", "  ", "ZERO_ENV", "ZERO_ENV", "  ZERO_ENV_2  "},
		ProjectMarkers: []string{"", "   ", ".zero", ".zero", " .zero.yml "},
	}); err != nil {
		t.Fatalf("zero.Register() unexpected error: %v", err)
	}

	desc, ok := zero.Lookup("alt-zv")
	if !ok {
		t.Fatal("zero.Lookup(alt-zv) returned ok=false")
	}
	if desc.ID != "zero_vendor" || desc.DisplayName != "Zero Vendor" {
		t.Fatalf("unexpected normalized identity: %+v", desc)
	}
	if desc.AdapterVendor != "zero_vendor" {
		t.Fatalf("AdapterVendor = %q, want zero_vendor", desc.AdapterVendor)
	}
	if desc.DefaultModelAlias != DefaultModelAlias {
		t.Fatalf("DefaultModelAlias = %q, want %q", desc.DefaultModelAlias, DefaultModelAlias)
	}
	if !slices.Equal(desc.Aliases, []string{"zv", "alt-zv"}) {
		t.Fatalf("Aliases = %v, want [zv alt-zv]", desc.Aliases)
	}
	if desc.ModelAliases["fast"] != "turbo" || len(desc.ModelAliases) != 1 {
		t.Fatalf("ModelAliases = %v, want map[fast:turbo]", desc.ModelAliases)
	}
	if !slices.Equal(desc.EnvMarkers, []string{"ZERO_ENV", "ZERO_ENV_2"}) {
		t.Fatalf("EnvMarkers = %v, want [ZERO_ENV ZERO_ENV_2]", desc.EnvMarkers)
	}
	if !slices.Equal(desc.ProjectMarkers, []string{".zero", ".zero.yml"}) {
		t.Fatalf("ProjectMarkers = %v, want [.zero .zero.yml]", desc.ProjectMarkers)
	}
}

func TestBoundary_InternalInvariantsAndDefensiveFallbacks(t *testing.T) {
	t.Parallel()

	// Construct a registry directly to exercise defensive guards for orphan aliases
	// and blank Descriptor defaults (DefaultModelAlias / AdapterVendor).
	r := &Registry{
		vendors: map[string]CapabilityDescriptor{
			"bare_vendor": {
				ID:                "bare_vendor",
				AdapterVendor:     "",
				DefaultModelAlias: "",
				ModelAliases:      map[string]string{"fast": ""},
			},
		},
		aliases: map[string]string{
			"orphan_alias": "missing_vendor",
			"bare_vendor":  "bare_vendor",
		},
	}

	// Lookup hits defensive guard when alias points to an absent vendor entry.
	if _, ok := r.Lookup("orphan_alias"); ok {
		t.Fatal("Lookup(orphan_alias) = true, want false")
	}

	// ResolveModelAlias falls back to DefaultModelAlias when descriptor DefaultModelAlias is empty
	// (both for empty tier and for tier mapped to empty string).
	if got := r.ResolveModelAlias("bare_vendor", ""); got != DefaultModelAlias {
		t.Fatalf("ResolveModelAlias(bare_vendor, \"\") = %q, want %q", got, DefaultModelAlias)
	}
	if got := r.ResolveModelAlias("bare_vendor", "fast"); got != DefaultModelAlias {
		t.Fatalf("ResolveModelAlias(bare_vendor, fast) = %q, want %q", got, DefaultModelAlias)
	}

	// AdapterVendors falls back to desc.ID when AdapterVendor is empty.
	if got := r.AdapterVendors("bare_vendor"); !reflect.DeepEqual(got, []string{"bare_vendor"}) {
		t.Fatalf("AdapterVendors(bare_vendor) = %v, want [bare_vendor]", got)
	}
}

func TestBoundary_ReRegisterPreservesReassignedAlias(t *testing.T) {
	t.Parallel()

	reg := NewRegistry()
	if err := reg.Register(CapabilityDescriptor{
		ID:      "vendor_a",
		Aliases: []string{"shared_alias", "a_only"},
	}); err != nil {
		t.Fatalf("Register(vendor_a): %v", err)
	}
	// vendor_b takes over shared_alias.
	if err := reg.Register(CapabilityDescriptor{
		ID:      "vendor_b",
		Aliases: []string{"shared_alias"},
	}); err != nil {
		t.Fatalf("Register(vendor_b): %v", err)
	}
	// Re-registering vendor_a without shared_alias must delete a_only but NOT delete vendor_b's shared_alias.
	if err := reg.Register(CapabilityDescriptor{
		ID:      "vendor_a",
		Aliases: []string{"a_v2"},
	}); err != nil {
		t.Fatalf("re-Register(vendor_a): %v", err)
	}
	if got := reg.Normalize("shared_alias"); got != "vendor_b" {
		t.Fatalf("shared_alias resolved to %q, want vendor_b", got)
	}
	if _, ok := reg.Lookup("a_only"); ok {
		t.Fatal("expected stale alias a_only to be removed")
	}
	if got := reg.Normalize("a_v2"); got != "vendor_a" {
		t.Fatalf("a_v2 resolved to %q, want vendor_a", got)
	}
}
