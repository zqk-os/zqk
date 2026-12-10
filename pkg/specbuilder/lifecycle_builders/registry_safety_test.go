package lifecycle_builders

import (
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestVersionedLifecycleBuilderRegistry_NilZeroDeterministicAndRace(t *testing.T) {
	var nilReg *VersionedLifecycleBuilderRegistry
	nilReg.Register(NewBaseLifecycleBuilder("goal", "v1_0_0"))
	if _, err := nilReg.GetBuilder("goal", "v1_0_0"); err == nil {
		t.Fatalf("expected error from nil GetBuilder")
	}
	if _, err := nilReg.GetLatestVersion("goal"); err == nil {
		t.Fatalf("expected error from nil GetLatestVersion")
	}
	if got := nilReg.GetAllObjectTypes(); got != nil {
		t.Fatalf("expected nil from nil GetAllObjectTypes, got %v", got)
	}
	if got := nilReg.GetVersions("goal"); got != nil {
		t.Fatalf("expected nil from nil GetVersions, got %v", got)
	}

	var reg VersionedLifecycleBuilderRegistry
	reg.Register(nil)
	reg.Register(NewBaseLifecycleBuilder("", "v1_0_0"))
	reg.Register(NewBaseLifecycleBuilder("task", "custom_alpha"))
	reg.Register(NewBaseLifecycleBuilder("task", "custom_zeta"))
	reg.Register(NewBaseLifecycleBuilder("goal", "v1_0_0"))

	if got := reg.GetAllObjectTypes(); !slices.Equal(got, []string{"goal", "task"}) {
		t.Fatalf("GetAllObjectTypes not sorted: %v", got)
	}
	if got := reg.GetVersions("task"); !slices.Equal(got, []string{"custom_alpha", "custom_zeta"}) {
		t.Fatalf("GetVersions not sorted: %v", got)
	}
	if latest, err := reg.GetLatestVersion("task"); err != nil || latest != "custom_zeta" {
		t.Fatalf("expected deterministic fallback custom_zeta, got %q (err=%v)", latest, err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("lifecycle_builders_test", "register").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				reg.Register(NewBaseLifecycleBuilder("goal", "v1_0_0"))
			}
		})
		goroutinelabels.NewGoroutine("lifecycle_builders_test", "read").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = reg.GetBuilder("goal", "v1_0_0")
				_, _ = reg.GetLatestVersion("goal")
				_ = reg.GetAllObjectTypes()
				_ = reg.GetVersions("goal")
			}
		})
	}
	wg.Wait()
}
