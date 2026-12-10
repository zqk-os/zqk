package trait_builders

import (
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
)

type stubTraitBuilder struct {
	name    string
	version string
}

func (s *stubTraitBuilder) Build() *objects.TraitDefinition {
	return &objects.TraitDefinition{Name: s.name}
}
func (s *stubTraitBuilder) GetVersion() string { return s.version }
func (s *stubTraitBuilder) GetName() string    { return s.name }

func TestVersionedTraitBuilderRegistryConcurrencyNilAndOrder(t *testing.T) {
	var nilReg *VersionedTraitBuilderRegistry
	nilReg.Register(&stubTraitBuilder{name: "a", version: "v1_0_0"})
	if _, err := nilReg.GetBuilder("a", "v1_0_0"); err == nil {
		t.Fatalf("expected error from nil GetBuilder")
	}
	if _, err := nilReg.GetLatestVersion("a"); err == nil {
		t.Fatalf("expected error from nil GetLatestVersion")
	}
	if nilReg.GetAllNames() != nil || nilReg.GetVersions("a") != nil {
		t.Fatalf("expected nil slices from nil registry")
	}

	zero := &VersionedTraitBuilderRegistry{}
	zero.Register(nil)
	zero.Register(&stubTraitBuilder{name: "zeta", version: "alpha"})
	zero.Register(&stubTraitBuilder{name: "zeta", version: "omega"})
	zero.Register(&stubTraitBuilder{name: "alpha", version: "v1_0_0"})

	if got := zero.GetAllNames(); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Fatalf("expected sorted trait names [alpha zeta], got %v", got)
	}
	if got := zero.GetVersions("zeta"); !slices.Equal(got, []string{"alpha", "omega"}) {
		t.Fatalf("expected sorted versions [alpha omega], got %v", got)
	}
	if latest, err := zero.GetLatestVersion("zeta"); err != nil || latest != "omega" {
		t.Fatalf("expected deterministic non-semver fallback 'omega', got %q, err=%v", latest, err)
	}

	reg := NewVersionedTraitBuilderRegistry()
	var wg sync.WaitGroup
	for i := range 8 {
		idx := i
		goroutinelabels.NewGoroutine("test_trait_reg_race", "concurrent trait registry access").
			WithWaitGroup(&wg).
			StartSimple(func() {
				b := &stubTraitBuilder{name: "tr", version: "v1_0_0"}
				if idx%2 == 0 {
					b.version = "v2_0_0"
				}
				for range 30 {
					reg.Register(b)
					_, _ = reg.GetBuilder("tr", b.version)
					_, _ = reg.GetLatestVersion("tr")
					_ = reg.GetAllNames()
					_ = reg.GetVersions("tr")
				}
			})
	}
	wg.Wait()
}
