package metabolism

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/swarm/pack"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMetabolismEngineAndRouterEdgeCoverage(t *testing.T) {
	t.Parallel()

	// ExportPromptTemplate YAML round-trip.
	raw, err := ExportPromptTemplate(PromptTemplateObject{
		ID:       "TPL-1",
		Template: "Hello {{.Target}}",
		Metadata: map[string]string{"file": "templates/hello.yaml"},
	})
	if err != nil || !strings.Contains(string(raw), "TPL-1") {
		t.Fatalf("ExportPromptTemplate() = (%q, %v)", string(raw), err)
	}

	// NewMetabolismEngine(nil) creates a default ReceptorRegistry.
	eng := NewMetabolismEngine(nil)
	if err := eng.CompleteIngestion(nil, "ok"); err != nil {
		t.Fatalf("CompleteIngestion(nil) err = %v", err)
	}
	if err := eng.AbortIngestion(nil); err != nil {
		t.Fatalf("AbortIngestion(nil) err = %v", err)
	}

	// Acquire a receptor lease and abort via AbortIngestion (exercises AbortIngestion + receptor.Release).
	urn, err := ComputeHolonURN("pack", "1.0.0", "target", map[string]any{"k": "v"})
	if err != nil {
		t.Fatalf("ComputeHolonURN() err = %v", err)
	}
	lease, err := eng.receptors.Acquire(urn.String(), "agent-1")
	if err != nil {
		t.Fatalf("receptors.Acquire() err = %v", err)
	}
	if err := eng.AbortIngestion(&MetabolicDigest{
		URN:   urn,
		Lease: lease,
	}); err != nil {
		t.Fatalf("AbortIngestion(active) err = %v", err)
	}

	// ParseHolonURN invalid inputs.
	if _, err := ParseHolonURN("invalid-urn"); err == nil {
		t.Fatal("ParseHolonURN(invalid) expected error, got nil")
	}
	if _, err := ParseHolonURN("urn:zqk:holon:onlyone"); err == nil {
		t.Fatal("ParseHolonURN(short) expected error, got nil")
	}

	// DualStreamRouter.OutputDir() + MkdirAll error guard.
	root := t.TempDir()
	outDir := filepath.Join(root, "exhaust")
	router, err := NewDualStreamRouter(outDir, nil)
	if err != nil {
		t.Fatalf("NewDualStreamRouter() err = %v", err)
	}
	if router.OutputDir() != outDir {
		t.Fatalf("OutputDir() = %q, want %q", router.OutputDir(), outDir)
	}
	blocker := filepath.Join(root, "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewDualStreamRouter(filepath.Join(blocker, "sub"), nil); err == nil {
		t.Fatal("NewDualStreamRouter(file ancestor) expected error, got nil")
	}

	// resolveTaskTemplate: all 4 priority tiers + convention fallbacks.
	templates := []PromptTemplateObject{
		{ID: "TPL-EXPLICIT", Template: "explicit-body", Metadata: map[string]string{"file": "templates/explicit.yaml"}},
		{ID: "TPL-MAPPED", Template: "mapped-body", Metadata: map[string]string{"file": "templates/mapped.yaml"}},
		{ID: "TPL-DIRECT", Template: "direct-body", Metadata: map[string]string{"file": "templates/direct-task.yaml"}},
		{ID: "TPL-KICKOFF", Template: "kickoff-body", Metadata: map[string]string{"file": "templates/wave-kickoff.yaml"}},
		{ID: "TPL-ADV", Template: "adv-body", Metadata: map[string]string{"file": "templates/arch-adv.yaml"}},
		{ID: "TPL-SPEC", Template: "spec-body", Metadata: map[string]string{"file": "templates/arch-spec.yaml"}},
		{ID: "TPL-INT", Template: "integrator-body", Metadata: map[string]string{"file": "templates/integrator-spec.yaml"}},
	}
	manifest := &pack.SwarmPackage{
		TemplateMapping: map[string]string{
			"mapped-task": "TPL-MAPPED",
		},
	}

	if got := resolveTaskTemplate(pack.TaskConfig{ID: "t1", Template: "templates/explicit.yaml"}, manifest, templates); got != "explicit-body" {
		t.Fatalf("resolveTaskTemplate(Template) = %q", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "t2", PromptTemplate: "TPL-EXPLICIT"}, manifest, templates); got != "explicit-body" {
		t.Fatalf("resolveTaskTemplate(PromptTemplate) = %q", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "mapped-task"}, manifest, templates); got != "mapped-body" {
		t.Fatalf("resolveTaskTemplate(TemplateMapping) = %q", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "direct-task"}, manifest, templates); got != "direct-body" {
		t.Fatalf("resolveTaskTemplate(direct ID) = %q", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "wave-1-preflight"}, manifest, templates); got != "kickoff-body" {
		t.Fatalf("resolveTaskTemplate(preflight) = %q", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "wave-2-arch-critique"}, manifest, templates); got != "adv-body" {
		t.Fatalf("resolveTaskTemplate(critique) = %q", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "wave-2-arch"}, manifest, templates); got != "spec-body" {
		t.Fatalf("resolveTaskTemplate(spec) = %q", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "wave-5-merge", Role: "lead_integrator"}, manifest, templates); got != "integrator-body" {
		t.Fatalf("resolveTaskTemplate(lead_integrator) = %q", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "unmatched-xyz"}, manifest, templates); got != "" {
		t.Fatalf("resolveTaskTemplate(unmatched) = %q, want empty", got)
	}
}
