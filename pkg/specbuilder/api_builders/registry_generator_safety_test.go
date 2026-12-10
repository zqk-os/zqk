package api_builders

import (
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type stubAPISpecBuilder struct {
	fileName string
	version  string
	data     []byte
}

func (s *stubAPISpecBuilder) Build() ([]byte, error) { return s.data, nil }
func (s *stubAPISpecBuilder) GetVersion() string     { return s.version }
func (s *stubAPISpecBuilder) GetFileName() string    { return s.fileName }

func TestVersionedAPISpecGenBuilderRegistryConcurrencyNilAndOrder(t *testing.T) {
	var nilReg *VersionedAPISpecGenBuilderRegistry
	nilReg.Register(&stubAPISpecBuilder{fileName: "a", version: "v1_0_0"})
	if _, err := nilReg.GetBuilder("a", "v1_0_0"); err == nil {
		t.Fatalf("expected error from nil GetBuilder")
	}
	if _, err := nilReg.GetLatestVersion("a"); err == nil {
		t.Fatalf("expected error from nil GetLatestVersion")
	}
	if nilReg.GetAllFileNames() != nil || nilReg.GetVersions("a") != nil {
		t.Fatalf("expected nil slices from nil registry")
	}

	// Zero-value registry must initialize lazily and ignore Register(nil).
	zero := &VersionedAPISpecGenBuilderRegistry{}
	zero.Register(nil)
	zero.Register(&stubAPISpecBuilder{fileName: "zeta", version: "alpha"})
	zero.Register(&stubAPISpecBuilder{fileName: "zeta", version: "omega"})
	zero.Register(&stubAPISpecBuilder{fileName: "alpha", version: "v1_0_0"})

	if got := zero.GetAllFileNames(); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Fatalf("expected sorted file names [alpha zeta], got %v", got)
	}
	if got := zero.GetVersions("zeta"); !slices.Equal(got, []string{"alpha", "omega"}) {
		t.Fatalf("expected sorted versions [alpha omega], got %v", got)
	}
	if latest, err := zero.GetLatestVersion("zeta"); err != nil || latest != "omega" {
		t.Fatalf("expected deterministic non-semver fallback 'omega', got %q, err=%v", latest, err)
	}

	// Race test concurrent Register + reads.
	reg := NewVersionedAPISpecGenBuilderRegistry()
	var wg sync.WaitGroup
	for i := range 8 {
		idx := i
		goroutinelabels.NewGoroutine("test_api_reg_race", "concurrent api spec registry access").
			WithWaitGroup(&wg).
			StartSimple(func() {
				b := &stubAPISpecBuilder{fileName: "svc", version: "v1_0_0", data: []byte("ok: true\n")}
				if idx%2 == 0 {
					b.version = "v2_0_0"
				}
				for range 30 {
					reg.Register(b)
					_, _ = reg.GetBuilder("svc", b.version)
					_, _ = reg.GetLatestVersion("svc")
					_ = reg.GetAllFileNames()
					_ = reg.GetVersions("svc")
				}
			})
	}
	wg.Wait()
}

func TestAPIGeneratorContainmentAndNilGuards(t *testing.T) {
	var nilGen *APIGenerator
	if err := nilGen.EnsureOutputDir(); err == nil {
		t.Fatalf("expected error from nil EnsureOutputDir")
	}
	if err := nilGen.GenerateAPI("a", "v1_0_0"); err == nil {
		t.Fatalf("expected error from nil GenerateAPI")
	}
	if err := nilGen.GenerateLatestAPI("a"); err == nil {
		t.Fatalf("expected error from nil GenerateLatestAPI")
	}
	if err := nilGen.GenerateAllAPIs(); err == nil {
		t.Fatalf("expected error from nil GenerateAllAPIs")
	}

	reg := NewVersionedAPISpecGenBuilderRegistry()
	reg.Register(&stubAPISpecBuilder{fileName: "../../escaped", version: "v1_0_0", data: []byte("evil: true\n")})
	gen := &APIGenerator{
		registry:  reg,
		outputDir: t.TempDir(),
	}
	if err := gen.GenerateAPI("../../escaped", "v1_0_0"); err == nil {
		t.Fatalf("expected safepath containment error for traversal fileName")
	}

	blankGen := &APIGenerator{registry: reg, outputDir: "   "}
	if err := blankGen.EnsureOutputDir(); err == nil {
		t.Fatalf("expected error for blank outputDir")
	}
}
