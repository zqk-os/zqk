package vendorregistry_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/vendorregistry"
)

func TestRegistry_BuiltInCatalogAndOrder(t *testing.T) {
	t.Parallel()

	wantOrder := []string{
		vendorregistry.VendorAider,
		vendorregistry.VendorAntigravity,
		vendorregistry.VendorClaudeCode,
		vendorregistry.VendorCline,
		vendorregistry.VendorContinue,
		vendorregistry.VendorCursor,
		vendorregistry.VendorGeneric,
		vendorregistry.VendorGrokBuild,
		vendorregistry.VendorRooCode,
		vendorregistry.VendorWindsurf,
		vendorregistry.VendorZed,
	}

	got := vendorregistry.List()
	if len(got) != len(wantOrder) {
		t.Fatalf("List() returned %d vendors, want %d", len(got), len(wantOrder))
	}

	gotIDs := make([]string, len(got))
	for i, desc := range got {
		gotIDs[i] = desc.ID
		if desc.DisplayName == "" {
			t.Errorf("vendor %q has empty DisplayName", desc.ID)
		}
		if desc.AdapterVendor == "" {
			t.Errorf("vendor %q has empty AdapterVendor", desc.ID)
		}
		if desc.DefaultModelAlias != vendorregistry.DefaultModelAlias {
			t.Errorf("vendor %q DefaultModelAlias = %q, want %q", desc.ID, desc.DefaultModelAlias, vendorregistry.DefaultModelAlias)
		}
	}
	if !slices.Equal(gotIDs, wantOrder) {
		t.Fatalf("List() IDs = %v, want sorted %v", gotIDs, wantOrder)
	}
}

func TestRegistry_NormalizeAndAliases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"claude_code", vendorregistry.VendorClaudeCode},
		{"claude-code", vendorregistry.VendorClaudeCode},
		{"CLAUDE", vendorregistry.VendorClaudeCode},
		{"  Claude-Code  ", vendorregistry.VendorClaudeCode},
		{"antigravity", vendorregistry.VendorAntigravity},
		{"agent", vendorregistry.VendorAntigravity},
		{" AGENT ", vendorregistry.VendorAntigravity},
		{"cursor", vendorregistry.VendorCursor},
		{" CURSOR ", vendorregistry.VendorCursor},
		{"grok", vendorregistry.VendorGrokBuild},
		{"GROK", vendorregistry.VendorGrokBuild},
		{"grok-build", vendorregistry.VendorGrokBuild},
		{"  Grok-Build  ", vendorregistry.VendorGrokBuild},
		{"grok_build", vendorregistry.VendorGrokBuild},
		{"GROK_BUILD", vendorregistry.VendorGrokBuild},
		{"cline", vendorregistry.VendorCline},
		{"roo_code", vendorregistry.VendorRooCode},
		{"roo", vendorregistry.VendorRooCode},
		{"roo-code", vendorregistry.VendorRooCode},
		{"zed", vendorregistry.VendorZed},
		{"continue", vendorregistry.VendorContinue},
		{"aider", vendorregistry.VendorAider},
		{"windsurf", vendorregistry.VendorWindsurf},
		{"codeium", vendorregistry.VendorWindsurf},
		{"Codeium", vendorregistry.VendorWindsurf},
		{"generic", vendorregistry.VendorGeneric},
		{"Custom_Unknown_IDE", "custom_unknown_ide"},
	}

	for _, tc := range cases {
		if got := vendorregistry.Normalize(tc.raw); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestRegistry_CapabilitiesAndMarkers(t *testing.T) {
	t.Parallel()

	promptHosts := map[string]bool{
		vendorregistry.VendorClaudeCode:  true,
		vendorregistry.VendorAntigravity: true,
		vendorregistry.VendorCursor:      true,
		vendorregistry.VendorGrokBuild:   true,
		"grok":                           true,
		"grok-build":                     true,
		vendorregistry.VendorGeneric:     true,
		vendorregistry.VendorCline:       false,
		vendorregistry.VendorRooCode:     false,
		vendorregistry.VendorZed:         false,
		vendorregistry.VendorContinue:    false,
		vendorregistry.VendorAider:       false,
		vendorregistry.VendorWindsurf:    false,
		"unknown_host":                   false,
		"":                               false,
	}
	for host, want := range promptHosts {
		if got := vendorregistry.SupportsPromptProfile(host); got != want {
			t.Errorf("SupportsPromptProfile(%q) = %v, want %v", host, got, want)
		}
	}

	usageHosts := map[string]bool{
		vendorregistry.VendorClaudeCode:  true,
		"claude-code":                    true,
		"claude":                         true,
		vendorregistry.VendorAntigravity: false,
		vendorregistry.VendorCursor:      false,
		vendorregistry.VendorGrokBuild:   false,
		"grok":                           false,
		"grok-build":                     false,
		vendorregistry.VendorGeneric:     false,
		"unknown_host":                   false,
		"":                               false,
	}
	for host, want := range usageHosts {
		if got := vendorregistry.SupportsUsageIngest(host); got != want {
			t.Errorf("SupportsUsageIngest(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestRegistry_BuiltInMarkersAndIsolation(t *testing.T) {
	t.Parallel()

	claude, ok := vendorregistry.Lookup("claude-code")
	if !ok {
		t.Fatalf("Lookup(claude-code) returned ok=false")
	}
	if !slices.Equal(claude.EnvMarkers, []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT"}) {
		t.Errorf("claude EnvMarkers = %v", claude.EnvMarkers)
	}
	if !slices.Equal(claude.ProjectMarkers, []string{".mcp.json"}) {
		t.Errorf("claude ProjectMarkers = %v", claude.ProjectMarkers)
	}

	ag, ok := vendorregistry.Lookup("agent")
	if !ok {
		t.Fatalf("Lookup(agent) returned ok=false")
	}
	if !slices.Equal(ag.ProjectMarkers, []string{".agent", "ANTIGRAVITY.md"}) {
		t.Errorf("antigravity ProjectMarkers = %v", ag.ProjectMarkers)
	}

	cursor, ok := vendorregistry.Lookup("cursor")
	if !ok {
		t.Fatalf("Lookup(cursor) returned ok=false")
	}
	if cursor.ID != vendorregistry.VendorCursor {
		t.Errorf("cursor ID = %q, want %q", cursor.ID, vendorregistry.VendorCursor)
	}
	if cursor.DisplayName != "Cursor" {
		t.Errorf("cursor DisplayName = %q, want %q", cursor.DisplayName, "Cursor")
	}
	if !cursor.SupportsPromptProfile {
		t.Errorf("cursor SupportsPromptProfile = false, want true")
	}
	if cursor.SupportsUsageIngest {
		t.Errorf("cursor SupportsUsageIngest = true, want false")
	}
	if !slices.Equal(cursor.ProjectMarkers, []string{".cursor", ".cursorrules", ".ide", ".iderules"}) {
		t.Errorf("cursor ProjectMarkers = %v", cursor.ProjectMarkers)
	}

	for _, alias := range []string{"grok", "grok-build", "grok_build", "  Grok-Build "} {
		grok, found := vendorregistry.Lookup(alias)
		if !found {
			t.Fatalf("Lookup(%q) returned ok=false", alias)
		}
		if grok.ID != vendorregistry.VendorGrokBuild {
			t.Errorf("Lookup(%q) ID = %q, want %q", alias, grok.ID, vendorregistry.VendorGrokBuild)
		}
		if grok.DisplayName != "Grok Build" {
			t.Errorf("Lookup(%q) DisplayName = %q, want %q", alias, grok.DisplayName, "Grok Build")
		}
		if grok.AdapterVendor != vendorregistry.VendorGrokBuild {
			t.Errorf("Lookup(%q) AdapterVendor = %q, want %q", alias, grok.AdapterVendor, vendorregistry.VendorGrokBuild)
		}
		if !grok.SupportsPromptProfile {
			t.Errorf("Lookup(%q) SupportsPromptProfile = false, want true", alias)
		}
		if grok.SupportsUsageIngest {
			t.Errorf("Lookup(%q) SupportsUsageIngest = true, want false", alias)
		}
		if !slices.Equal(grok.ProjectMarkers, []string{".grok"}) {
			t.Errorf("Lookup(%q) ProjectMarkers = %v, want [.grok]", alias, grok.ProjectMarkers)
		}
	}

	// Verify marker isolation: .cursor identifies Cursor only, .grok identifies Grok Build only.
	for _, desc := range vendorregistry.List() {
		if slices.Contains(desc.ProjectMarkers, ".cursor") && desc.ID != vendorregistry.VendorCursor {
			t.Errorf("unexpected vendor %q claims .cursor marker", desc.ID)
		}
		if slices.Contains(desc.ProjectMarkers, ".grok") && desc.ID != vendorregistry.VendorGrokBuild {
			t.Errorf("unexpected vendor %q claims .grok marker", desc.ID)
		}
	}
}

func TestRegistry_ResolveModelAliasAndAdapterVendors(t *testing.T) {
	t.Parallel()

	modelCases := []struct {
		vendor string
		tier   string
		want   string
	}{
		{"claude_code", "fast", "haiku"},
		{"claude-code", "standard", "sonnet"},
		{"claude", "HEAVY", "opus"},
		{"claude_code", "local", "inherit"},
		{"claude_code", "inherit", "inherit"},
		{"claude_code", "nonexistent", "inherit"},
		{"antigravity", "fast", "flash"},
		{"agent", "standard", "inherit"},
		{"agent", "heavy", "pro"},
		{"generic", "heavy", "inherit"},
		{"cursor", "fast", "inherit"},
		{"grok", "fast", "inherit"},
		{"grok-build", "standard", "inherit"},
		{"grok_build", "heavy", "inherit"},
		{"unknown_vendor", "heavy", "inherit"},
		{"", "fast", "inherit"},
	}
	for _, tc := range modelCases {
		if got := vendorregistry.ResolveModelAlias(tc.vendor, tc.tier); got != tc.want {
			t.Errorf("ResolveModelAlias(%q, %q) = %q, want %q", tc.vendor, tc.tier, got, tc.want)
		}
	}

	adapterCases := []struct {
		vendor string
		want   []string
	}{
		{"", nil},
		{"   ", nil},
		{"ide", []string{"generic", "cursor"}},
		{"IDE", []string{"generic", "cursor"}},
		{"claude_code", []string{"anthropic"}},
		{"claude", []string{"anthropic"}},
		{"antigravity", []string{"google"}},
		{"agent", []string{"google"}},
		{"cursor", []string{"cursor"}},
		{"grok", []string{"grok_build"}},
		{"grok-build", []string{"grok_build"}},
		{"grok_build", []string{"grok_build"}},
		{"windsurf", []string{"codeium"}},
		{"codeium", []string{"codeium"}},
		{"generic", []string{"generic"}},
		{"custom_vendor", []string{"custom_vendor"}},
	}
	for _, tc := range adapterCases {
		got := vendorregistry.AdapterVendors(tc.vendor)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("AdapterVendors(%q) = %v, want %v", tc.vendor, got, tc.want)
		}
	}
}

func TestRegistry_DefensiveCopyImmutability(t *testing.T) {
	t.Parallel()

	reg := vendorregistry.NewRegistry()

	// Mutate returned descriptor from Lookup and verify registry is untouched.
	desc, ok := reg.Lookup(vendorregistry.VendorClaudeCode)
	if !ok {
		t.Fatalf("Lookup(claude_code) failed")
	}
	desc.ModelAliases["fast"] = "corrupted"
	desc.Aliases[0] = "corrupted"
	desc.EnvMarkers[0] = "CORRUPTED"
	desc.ProjectMarkers[0] = "CORRUPTED"

	fresh, ok := reg.Lookup(vendorregistry.VendorClaudeCode)
	if !ok {
		t.Fatalf("second Lookup(claude_code) failed")
	}
	if fresh.ModelAliases["fast"] != "haiku" {
		t.Fatalf("Lookup mutation leaked into ModelAliases: got %q", fresh.ModelAliases["fast"])
	}
	if fresh.Aliases[0] != "claude-code" {
		t.Fatalf("Lookup mutation leaked into Aliases: got %q", fresh.Aliases[0])
	}
	if fresh.EnvMarkers[0] != "CLAUDECODE" {
		t.Fatalf("Lookup mutation leaked into EnvMarkers: got %q", fresh.EnvMarkers[0])
	}
	if fresh.ProjectMarkers[0] != ".mcp.json" {
		t.Fatalf("Lookup mutation leaked into ProjectMarkers: got %q", fresh.ProjectMarkers[0])
	}

	// Mutate input slices/maps after Register and verify registry is untouched.
	inAliases := []string{"ollama-local"}
	inModels := map[string]string{"fast": "qwen2.5:7b"}
	err := reg.Register(vendorregistry.CapabilityDescriptor{
		ID:            "local_ollama",
		DisplayName:   "Local Ollama",
		Aliases:       inAliases,
		AdapterVendor: "ollama",
		ModelAliases:  inModels,
	})
	if err != nil {
		t.Fatalf("Register(local_ollama) unexpected error: %v", err)
	}
	inAliases[0] = "mutated"
	inModels["fast"] = "mutated"

	gotCustom, ok := reg.Lookup("ollama-local")
	if !ok {
		t.Fatalf("Lookup(ollama-local) failed")
	}
	if gotCustom.ModelAliases["fast"] != "qwen2.5:7b" {
		t.Fatalf("input map mutation leaked: got %q", gotCustom.ModelAliases["fast"])
	}

	// Re-registering with updated aliases removes stale aliases.
	err = reg.Register(vendorregistry.CapabilityDescriptor{
		ID:          "local_ollama",
		DisplayName: "Local Ollama v2",
		Aliases:     []string{"ollama-v2"},
	})
	if err != nil {
		t.Fatalf("re-Register(local_ollama) unexpected error: %v", err)
	}
	if _, stillExists := reg.Lookup("ollama-local"); stillExists {
		t.Fatalf("stale alias ollama-local should have been removed on re-registration")
	}
	if _, exists := reg.Lookup("ollama-v2"); !exists {
		t.Fatalf("new alias ollama-v2 should resolve after re-registration")
	}
}

func TestRegistry_FailClosedNegativeBoundaries(t *testing.T) {
	t.Parallel()

	var nilReg *vendorregistry.Registry
	if err := nilReg.Register(vendorregistry.CapabilityDescriptor{ID: "foo"}); !errors.Is(err, vendorregistry.ErrNilRegistry) {
		t.Fatalf("nil.Register() error = %v, want ErrNilRegistry", err)
	}
	if got := nilReg.Normalize("  Foo "); got != "foo" {
		t.Fatalf("nil.Normalize() = %q, want foo", got)
	}
	if _, ok := nilReg.Lookup("claude_code"); ok {
		t.Fatalf("nil.Lookup() should return ok=false")
	}
	if got := nilReg.List(); got != nil {
		t.Fatalf("nil.List() = %v, want nil", got)
	}
	if got := nilReg.ResolveModelAlias("claude_code", "fast"); got != vendorregistry.DefaultModelAlias {
		t.Fatalf("nil.ResolveModelAlias() = %q, want inherit", got)
	}

	reg := vendorregistry.NewRegistry()
	for _, badID := range []string{"", "   ", "\t\n"} {
		if err := reg.Register(vendorregistry.CapabilityDescriptor{ID: badID}); !errors.Is(err, vendorregistry.ErrEmptyVendorID) {
			t.Errorf("Register(%q) error = %v, want ErrEmptyVendorID", badID, err)
		}
	}

	if _, ok := reg.Lookup("nonexistent_vendor"); ok {
		t.Fatalf("Lookup(nonexistent_vendor) returned ok=true, want false")
	}
	if reg.SupportsPromptProfile("nonexistent_vendor") {
		t.Fatalf("SupportsPromptProfile(nonexistent_vendor) = true, want false")
	}
	if reg.SupportsUsageIngest("nonexistent_vendor") {
		t.Fatalf("SupportsUsageIngest(nonexistent_vendor) = true, want false")
	}
	if got := reg.ResolveModelAlias("nonexistent_vendor", "heavy"); got != vendorregistry.DefaultModelAlias {
		t.Fatalf("ResolveModelAlias(nonexistent_vendor, heavy) = %q, want inherit", got)
	}
}

func TestRegistry_ConcurrentAccessRaceFree(t *testing.T) {
	t.Parallel()

	reg := vendorregistry.NewRegistry()
	const workers = 12
	const iterations = 40

	var wg sync.WaitGroup
	for id := range workers {
		wg.Go(func() {
			vendorID := fmt.Sprintf("custom_vendor_%d", id)
			alias := fmt.Sprintf("alias-%d", id)
			for i := range iterations {
				if err := reg.Register(vendorregistry.CapabilityDescriptor{
					ID:                    vendorID,
					DisplayName:           fmt.Sprintf("Vendor %d", id),
					Aliases:               []string{alias},
					AdapterVendor:         "generic",
					ModelAliases:          map[string]string{"fast": fmt.Sprintf("model-%d-%d", id, i)},
					DefaultModelAlias:     vendorregistry.DefaultModelAlias,
					SupportsPromptProfile: i%2 == 0,
				}); err != nil {
					t.Errorf("concurrent Register failed: %v", err)
					return
				}
				if got := reg.Normalize(alias); got != vendorID {
					t.Errorf("Normalize(%q) = %q, want %q", alias, got, vendorID)
					return
				}
				if desc, ok := reg.Lookup(alias); !ok || desc.ID != vendorID {
					t.Errorf("Lookup(%q) = (%v, %v), want %q", alias, desc.ID, ok, vendorID)
					return
				}
				if gotAlias := reg.ResolveModelAlias(vendorID, "fast"); gotAlias == "" {
					t.Errorf("ResolveModelAlias(%q, fast) returned empty", vendorID)
					return
				}
				if gotAdapters := reg.AdapterVendors("ide"); len(gotAdapters) != 2 {
					t.Errorf("AdapterVendors(ide) = %v, want 2 entries", gotAdapters)
					return
				}
				if !reg.SupportsUsageIngest(vendorregistry.VendorClaudeCode) {
					t.Errorf("SupportsUsageIngest(claude_code) = false")
					return
				}
				if reg.SupportsPromptProfile(vendorID) != (i%2 == 0) {
					t.Errorf("SupportsPromptProfile(%q) mismatch at iteration %d", vendorID, i)
					return
				}
				if len(reg.List()) < 11 {
					t.Errorf("List() unexpectedly shrunk below built-in count")
					return
				}
			}
		})
	}
	wg.Wait()
}
