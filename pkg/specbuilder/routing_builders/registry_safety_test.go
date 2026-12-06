package routing_builders

import (
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestVersionedRoutingRuleBuilderRegistry_NilZeroDeterministicAndRace(t *testing.T) {
	var nilReg *VersionedRoutingRuleBuilderRegistry
	nilReg.Register(NewBaseRoutingRuleBuilder("a.yaml", "v1_0_0"))
	if _, err := nilReg.GetBuilder("a.yaml", "v1_0_0"); err == nil {
		t.Fatalf("expected error from nil GetBuilder")
	}
	if _, err := nilReg.GetLatestVersion("a.yaml"); err == nil {
		t.Fatalf("expected error from nil GetLatestVersion")
	}
	if got := nilReg.GetAllFileNames(); got != nil {
		t.Fatalf("expected nil from nil GetAllFileNames, got %v", got)
	}
	if got := nilReg.GetVersions("a.yaml"); got != nil {
		t.Fatalf("expected nil from nil GetVersions, got %v", got)
	}

	var reg VersionedRoutingRuleBuilderRegistry
	reg.Register(nil)
	reg.Register(NewBaseRoutingRuleBuilder("", "v1_0_0"))
	reg.Register(NewBaseRoutingRuleBuilder("b.yaml", "custom_alpha"))
	reg.Register(NewBaseRoutingRuleBuilder("b.yaml", "custom_zeta"))
	reg.Register(NewBaseRoutingRuleBuilder("a.yaml", "v1_0_0"))

	if got := reg.GetAllFileNames(); !slices.Equal(got, []string{"a.yaml", "b.yaml"}) {
		t.Fatalf("GetAllFileNames not sorted: %v", got)
	}
	if got := reg.GetVersions("b.yaml"); !slices.Equal(got, []string{"custom_alpha", "custom_zeta"}) {
		t.Fatalf("GetVersions not sorted: %v", got)
	}
	if latest, err := reg.GetLatestVersion("b.yaml"); err != nil || latest != "custom_zeta" {
		t.Fatalf("expected deterministic fallback custom_zeta, got %q (err=%v)", latest, err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("routing_builders_test", "register").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				reg.Register(NewBaseRoutingRuleBuilder("a.yaml", "v1_0_0"))
			}
		})
		goroutinelabels.NewGoroutine("routing_builders_test", "read").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = reg.GetBuilder("a.yaml", "v1_0_0")
				_, _ = reg.GetLatestVersion("a.yaml")
				_ = reg.GetAllFileNames()
				_ = reg.GetVersions("a.yaml")
			}
		})
	}
	wg.Wait()
}
