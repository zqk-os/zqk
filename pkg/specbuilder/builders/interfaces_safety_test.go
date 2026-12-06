package builders

import (
	"reflect"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
)

type stubSpecBuilder struct {
	ontology string
	version  string
}

func (s stubSpecBuilder) Build() *objects.Spec { return nil }
func (s stubSpecBuilder) GetVersion() string   { return s.version }
func (s stubSpecBuilder) GetOntology() string  { return s.ontology }

func TestVersionedBuilderRegistry_SafetyConcurrencyAndDeterminism(t *testing.T) {
	t.Parallel()

	// Nil receiver guards.
	var nilReg *VersionedBuilderRegistry
	nilReg.Register(stubSpecBuilder{ontology: "goal", version: "v1_0_0"})
	if _, err := nilReg.GetBuilder("goal", "v1_0_0"); err == nil {
		t.Fatalf("expected error on nil registry GetBuilder")
	}
	if _, err := nilReg.GetLatestVersion("goal"); err == nil {
		t.Fatalf("expected error on nil registry GetLatestVersion")
	}
	if got := nilReg.GetAllOntologies(); got != nil {
		t.Fatalf("expected nil ontologies on nil registry")
	}
	if got := nilReg.GetVersions("goal"); got != nil {
		t.Fatalf("expected nil versions on nil registry")
	}

	// Zero-value registry lazily initializes and ignores nil/blank registrations.
	var reg VersionedBuilderRegistry
	reg.Register(nil)
	reg.Register(stubSpecBuilder{ontology: " ", version: "v1_0_0"})
	reg.Register(stubSpecBuilder{ontology: "goal", version: " "})

	reg.Register(stubSpecBuilder{ontology: "zeta", version: "v1_0_0"})
	reg.Register(stubSpecBuilder{ontology: "alpha", version: "beta"})
	reg.Register(stubSpecBuilder{ontology: "alpha", version: "gamma"})

	if got, want := reg.GetAllOntologies(), []string{"alpha", "zeta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("GetAllOntologies = %v, want sorted %v", got, want)
	}
	if got, want := reg.GetVersions("alpha"), []string{"beta", "gamma"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("GetVersions = %v, want sorted %v", got, want)
	}
	latest, err := reg.GetLatestVersion("alpha")
	if err != nil || latest != "gamma" {
		t.Fatalf("GetLatestVersion fallback = (%q, %v), want (\"gamma\", nil)", latest, err)
	}

	// Concurrent Register + reads are race-free.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("builder-registry-safety-test", "concurrent registry read/write").StartSimple(func() {
			defer wg.Done()
			reg.Register(stubSpecBuilder{ontology: "goal", version: "v2_0_0"})
			_ = reg.GetAllOntologies()
			_ = reg.GetVersions("goal")
			_, _ = reg.GetLatestVersion("goal")
			_, _ = reg.GetBuilder("goal", "2.0.0")
		})
	}
	wg.Wait()
}
