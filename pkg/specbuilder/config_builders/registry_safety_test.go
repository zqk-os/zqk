package config_builders

import (
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type stubConfigBuilder struct {
	fileName string
	version  string
}

func (s *stubConfigBuilder) Build() ([]byte, error) { return []byte("ok: true\n"), nil }
func (s *stubConfigBuilder) GetVersion() string     { return s.version }
func (s *stubConfigBuilder) GetFileName() string    { return s.fileName }

func TestVersionedConfigBuilderRegistryConcurrencyNilAndOrder(t *testing.T) {
	var nilReg *VersionedConfigBuilderRegistry
	nilReg.Register(&stubConfigBuilder{fileName: "a", version: "v1_0_0"})
	if _, err := nilReg.GetBuilder("a", "v1_0_0"); err == nil {
		t.Fatalf("expected error from nil GetBuilder")
	}
	if _, err := nilReg.GetLatestVersion("a"); err == nil {
		t.Fatalf("expected error from nil GetLatestVersion")
	}
	if nilReg.GetAllFileNames() != nil || nilReg.GetVersions("a") != nil {
		t.Fatalf("expected nil slices from nil registry")
	}

	zero := &VersionedConfigBuilderRegistry{}
	zero.Register(nil)
	zero.Register(&stubConfigBuilder{fileName: "zeta", version: "alpha"})
	zero.Register(&stubConfigBuilder{fileName: "zeta", version: "omega"})
	zero.Register(&stubConfigBuilder{fileName: "alpha", version: "v1_0_0"})

	if got := zero.GetAllFileNames(); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Fatalf("expected sorted file names [alpha zeta], got %v", got)
	}
	if got := zero.GetVersions("zeta"); !slices.Equal(got, []string{"alpha", "omega"}) {
		t.Fatalf("expected sorted versions [alpha omega], got %v", got)
	}
	if latest, err := zero.GetLatestVersion("zeta"); err != nil || latest != "omega" {
		t.Fatalf("expected deterministic non-semver fallback 'omega', got %q, err=%v", latest, err)
	}

	reg := NewVersionedConfigBuilderRegistry()
	var wg sync.WaitGroup
	for i := range 8 {
		idx := i
		goroutinelabels.NewGoroutine("test_cfg_reg_race", "concurrent config registry access").
			WithWaitGroup(&wg).
			StartSimple(func() {
				b := &stubConfigBuilder{fileName: "cfg", version: "v1_0_0"}
				if idx%2 == 0 {
					b.version = "v2_0_0"
				}
				for range 30 {
					reg.Register(b)
					_, _ = reg.GetBuilder("cfg", b.version)
					_, _ = reg.GetLatestVersion("cfg")
					_ = reg.GetAllFileNames()
					_ = reg.GetVersions("cfg")
				}
			})
	}
	wg.Wait()
}
