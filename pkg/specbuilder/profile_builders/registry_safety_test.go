package profile_builders

import (
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestVersionedProfileBuilderRegistry_NilZeroDeterministicAndRace(t *testing.T) {
	var nilReg *VersionedProfileBuilderRegistry
	nilReg.Register(NewBaseProfileBuilder("human", "v1_0_0"))
	if _, err := nilReg.GetBuilder("human", "v1_0_0"); err == nil {
		t.Fatalf("expected error from nil GetBuilder")
	}
	if _, err := nilReg.GetLatestVersion("human"); err == nil {
		t.Fatalf("expected error from nil GetLatestVersion")
	}
	if got := nilReg.GetAllNames(); got != nil {
		t.Fatalf("expected nil from nil GetAllNames, got %v", got)
	}
	if got := nilReg.GetVersions("human"); got != nil {
		t.Fatalf("expected nil from nil GetVersions, got %v", got)
	}

	var reg VersionedProfileBuilderRegistry
	reg.Register(nil)
	reg.Register(NewBaseProfileBuilder("", "v1_0_0"))
	reg.Register(NewBaseProfileBuilder("quiet", "custom_alpha"))
	reg.Register(NewBaseProfileBuilder("quiet", "custom_zeta"))
	reg.Register(NewBaseProfileBuilder("human", "v1_0_0"))

	if got := reg.GetAllNames(); !slices.Equal(got, []string{"human", "quiet"}) {
		t.Fatalf("GetAllNames not sorted: %v", got)
	}
	if got := reg.GetVersions("quiet"); !slices.Equal(got, []string{"custom_alpha", "custom_zeta"}) {
		t.Fatalf("GetVersions not sorted: %v", got)
	}
	if latest, err := reg.GetLatestVersion("quiet"); err != nil || latest != "custom_zeta" {
		t.Fatalf("expected deterministic fallback custom_zeta, got %q (err=%v)", latest, err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("profile_builders_test", "register").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				reg.Register(NewBaseProfileBuilder("human", "v1_0_0"))
			}
		})
		goroutinelabels.NewGoroutine("profile_builders_test", "read").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = reg.GetBuilder("human", "v1_0_0")
				_, _ = reg.GetLatestVersion("human")
				_ = reg.GetAllNames()
				_ = reg.GetVersions("human")
			}
		})
	}
	wg.Wait()
}
