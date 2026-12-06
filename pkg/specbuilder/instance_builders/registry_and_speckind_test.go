package instance_builders

import (
	"slices"
	"testing"
)

func TestVersionedInstanceBuilderRegistry_CRUDAndVersions(t *testing.T) {
	t.Parallel()

	reg := NewVersionedInstanceBuilderRegistry(nil)

	if _, err := reg.GetBuilder("missing", "1.0.0"); err == nil {
		t.Fatalf("expected error for unknown kind")
	}
	if _, err := reg.GetLatestVersion("missing"); err == nil {
		t.Fatalf("expected error for unknown kind in GetLatestVersion")
	}

	b1 := NewBaseInstanceBuilder("widget", "1.0.0", []string{"id", "kind"}, nil)
	b2 := NewBaseInstanceBuilder("widget", "2.1.0", []string{"id", "kind"}, nil)
	b3 := NewBaseInstanceBuilder("gadget", "1.5.0", []string{"id", "kind"}, nil)
	reg.Register(b1)
	reg.Register(b2)
	reg.Register(b3)

	got, err := reg.GetBuilder("widget", "2.1.0")
	if err != nil || got != b2 {
		t.Fatalf("GetBuilder(widget, 2.1.0) = %v, err=%v", got, err)
	}
	if _, err := reg.GetBuilder("widget", "9.9.9"); err == nil {
		t.Fatalf("expected error for unknown version")
	}

	latest, err := reg.GetLatestVersion("widget")
	if err != nil || latest != "2.1.0" {
		t.Fatalf("GetLatestVersion(widget) = %q, err=%v", latest, err)
	}

	kinds := reg.GetAllKinds()
	slices.Sort(kinds)
	if !slices.Equal(kinds, []string{"gadget", "widget"}) {
		t.Fatalf("GetAllKinds() = %v, want [gadget widget]", kinds)
	}

	if compareVersions("1.0.0", "1.0.0") != 0 {
		t.Fatalf("expected 0 for equal versions")
	}
	if compareVersions("2.0.0", "1.0.0") <= 0 {
		t.Fatalf("expected >0 for 2.0.0 > 1.0.0")
	}
	if compareVersions("1.0.0", "2.0.0") >= 0 {
		t.Fatalf("expected <0 for 1.0.0 < 2.0.0")
	}
}

func TestGlobalRegistryHelpers(t *testing.T) {
	orig := globalInstanceBuilderRegistry
	t.Cleanup(func() { globalInstanceBuilderRegistry = orig })

	b := NewBaseInstanceBuilder("ephemeral_test_kind", "1.0.0", []string{"id"}, nil)
	RegisterBuilder(b)

	reg := GetGlobalRegistry()
	if reg == nil {
		t.Fatalf("expected non-nil global registry")
	}
	if got, err := reg.GetBuilder("ephemeral_test_kind", "1.0.0"); err != nil || got != b {
		t.Fatalf("expected registered builder in global registry, got=%v err=%v", got, err)
	}

	SetSpecRegistry(nil)
	if reg.specRegistry != nil {
		t.Fatalf("expected specRegistry to be nil")
	}
}

func TestSpecKindHelpers_MissingSpecFallbackAndNewForKind(t *testing.T) {
	t.Parallel()

	order := FieldOrderFromSpec("definitely_nonexistent_kind_xyz")
	if len(order) != len(specKindSystemFields.order) {
		t.Fatalf("expected system field prefix fallback, got %v", order)
	}

	if _, err := SchemaVersionForKind("definitely_nonexistent_kind_xyz"); err == nil {
		t.Fatalf("expected error for missing kind spec")
	}

	b := NewForKind("definitely_nonexistent_kind_xyz", "2.0.0")
	if b.GetKind() != "definitely_nonexistent_kind_xyz" || b.GetSchemaVersion() != "2.0.0" {
		t.Fatalf("unexpected NewForKind builder: kind=%q version=%q", b.GetKind(), b.GetSchemaVersion())
	}
}
