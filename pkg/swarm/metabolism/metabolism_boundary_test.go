package metabolism

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/swarm/pack"
	"gopkg.in/yaml.v3"
)

type failingStreamA struct {
	err error
}

func (f failingStreamA) RecordKernelMutation(_, _ string, _ map[string]any) error {
	return f.err
}

func TestHolonURN_And_ReceptorRegistry_BoundaryCases(t *testing.T) {
	t.Parallel()

	if _, err := ComputeHolonURN("  ", "1.0.0", "sha256:abc", nil); err == nil {
		t.Fatal("expected error for blank pack name")
	}
	if _, err := ComputeHolonURN("demo", "not-semver", "sha256:abc", nil); err == nil {
		t.Fatal("expected error for invalid semver")
	}

	invalidURNs := []string{
		"invalid",
		"urn:other:pack:demo:1.0.0:abcdef1234567890",
		"urn:zqk:pack::1.0.0:abcdef1234567890",
		"urn:zqk:pack:demo:1.0.0:",
		"urn:zqk:pack:demo:v1.0:abcdef1234567890",
	}
	for _, raw := range invalidURNs {
		if _, err := ParseHolonURN(raw); !errors.Is(err, ErrInvalidHolonURN) {
			t.Fatalf("ParseHolonURN(%q) err = %v, want ErrInvalidHolonURN", raw, err)
		}
	}

	reg := NewReceptorRegistry()
	if _, ok := reg.GetLineage("urn:zqk:pack:unknown:1.0.0:0000000000000000"); ok {
		t.Fatal("expected false for unknown URN lineage")
	}
	if err := reg.Close("urn:zqk:pack:unknown:1.0.0:0000000000000000", "lease-x", "ok"); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("Close unknown URN err = %v, want ErrLeaseNotFound", err)
	}

	urn := "urn:zqk:pack:demo:1.0.0:0123456789abcdef"
	lease, err := reg.Acquire(urn, "sess-1")
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if err := reg.Release(urn, "wrong-lease"); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("Release mismatched lease err = %v, want ErrLeaseNotFound", err)
	}
	if err := reg.Release(urn, lease.LeaseID); err != nil {
		t.Fatalf("Release active lease failed: %v", err)
	}

	lin, ok := reg.GetLineage(urn)
	if !ok || lin.State != StateClosed || len(lin.History) != 1 || lin.History[0].Outcome != "aborted" {
		t.Fatalf("unexpected lineage after Release: ok=%v lin=%+v", ok, lin)
	}
}

func TestMetabolismEngine_LifecycleAndErrorBoundaries(t *testing.T) {
	t.Parallel()

	engine := NewMetabolismEngine(nil)

	// Nil digest and nil lease are safe no-ops for both CompleteIngestion and AbortIngestion.
	if err := engine.CompleteIngestion(nil, "done"); err != nil {
		t.Fatalf("CompleteIngestion(nil) failed: %v", err)
	}
	if err := engine.CompleteIngestion(&MetabolicDigest{}, "done"); err != nil {
		t.Fatalf("CompleteIngestion(empty) failed: %v", err)
	}
	if err := engine.AbortIngestion(nil); err != nil {
		t.Fatalf("AbortIngestion(nil) failed: %v", err)
	}
	if err := engine.AbortIngestion(&MetabolicDigest{}); err != nil {
		t.Fatalf("AbortIngestion(empty) failed: %v", err)
	}

	// Empty PackDir and missing manifest errors.
	if _, err := engine.Ingest(IngestionOptions{}); err == nil {
		t.Fatal("expected error for empty PackDir")
	}
	if _, err := engine.Ingest(IngestionOptions{PackDir: t.TempDir()}); err == nil {
		t.Fatal("expected error for missing swarm.yaml")
	}

	// Valid unsealed pack: VerifySeal=true fails, VerifySeal=false succeeds and AbortIngestion releases lease.
	packDir := t.TempDir()
	if err := pack.EnsureSampleSwarm(filepath.Join(packDir, "swarm.yaml")); err != nil {
		t.Fatalf("EnsureSampleSwarm: %v", err)
	}
	if _, err := engine.Ingest(IngestionOptions{PackDir: packDir, VerifySeal: true}); err == nil {
		t.Fatal("expected VerifySeal failure on unsealed pack")
	}

	outDir := filepath.Join(t.TempDir(), "exhaust")
	digest, err := engine.Ingest(IngestionOptions{
		PackDir:   packDir,
		OutputDir: outDir,
		Parameters: map[string]interface{}{
			"goal_metric": "pass_rate",
			"goal_target": "99",
		},
	})
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	if digest.Router.OutputDir() != filepath.Clean(outDir) {
		t.Fatalf("Router.OutputDir() = %q, want %q", digest.Router.OutputDir(), filepath.Clean(outDir))
	}

	if err := engine.AbortIngestion(digest); err != nil {
		t.Fatalf("AbortIngestion active digest failed: %v", err)
	}

	// After abort, re-ingestion succeeds and CompleteIngestion closes it cleanly.
	digest2, err := engine.Ingest(IngestionOptions{
		PackDir:   packDir,
		OutputDir: outDir,
		Parameters: map[string]interface{}{
			"baseline": "92%",
		},
	})
	if err != nil {
		t.Fatalf("second Ingest after abort failed: %v", err)
	}
	if err := engine.CompleteIngestion(digest2, "converged"); err != nil {
		t.Fatalf("CompleteIngestion failed: %v", err)
	}
}

func TestExportPromptTemplate_And_DualStreamRouterErrors(t *testing.T) {
	t.Parallel()

	tpl := PromptTemplateObject{
		ID:       "TPL-DEMO-REVIEW",
		Kind:     "prompt_template",
		Title:    "Review Prompt",
		Template: "Review {{target}}",
		Metadata: map[string]string{"file": "review.yaml"},
	}
	raw, err := ExportPromptTemplate(tpl)
	if err != nil {
		t.Fatalf("ExportPromptTemplate failed: %v", err)
	}
	var decoded PromptTemplateObject
	if err := yaml.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal exported template: %v", err)
	}
	if decoded.ID != tpl.ID || decoded.Template != tpl.Template {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", decoded, tpl)
	}

	outDir := filepath.Join(t.TempDir(), "stream-err")
	router, err := NewDualStreamRouter(outDir, failingStreamA{err: errors.New("stream A unavailable")})
	if err != nil {
		t.Fatalf("NewDualStreamRouter failed: %v", err)
	}
	if router.OutputDir() != filepath.Clean(outDir) {
		t.Fatalf("OutputDir() = %q, want %q", router.OutputDir(), filepath.Clean(outDir))
	}
	if err := router.RouteFinding(Finding{ID: "F-1", Lens: "sec", Severity: "E1", Title: "Issue"}); err == nil || !strings.Contains(err.Error(), "stream A") {
		t.Fatalf("expected Stream A error on RouteFinding, got %v", err)
	}
	if err := router.RouteScorecard(Scorecard{PackURN: "urn:test", SessionID: "s1", Status: "passed"}); err == nil || !strings.Contains(err.Error(), "stream A") {
		t.Fatalf("expected Stream A error on RouteScorecard, got %v", err)
	}
}

func TestResolveTaskTemplate_AllPrecedenceTiers(t *testing.T) {
	t.Parallel()

	templates := []PromptTemplateObject{
		{ID: "TPL-EXPLICIT", Template: "explicit-body", Metadata: map[string]string{"file": "explicit.yaml"}},
		{ID: "TPL-MAPPED", Template: "mapped-body", Metadata: map[string]string{"file": "mapped.yml"}},
		{ID: "TPL-DIRECT", Template: "direct-body", Metadata: map[string]string{"file": "task-direct.yaml"}},
		{ID: "TPL-KICKOFF", Template: "kickoff-body", Metadata: map[string]string{"file": "wave-kickoff.md"}},
		{ID: "TPL-ADV", Template: "adv-body", Metadata: map[string]string{"file": "arch-adv.md"}},
		{ID: "TPL-SPEC", Template: "spec-body", Metadata: map[string]string{"file": "build-spec.md"}},
		{ID: "TPL-INT", Template: "integrator-body", Metadata: map[string]string{"file": "integrator-spec.md"}},
	}

	manifest := &pack.SwarmPackage{
		TemplateMapping: map[string]string{
			"task-mapped": "mapped",
		},
	}

	// Tier 1: TemplateRef, Template, PromptTemplate.
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "t1", TemplateRef: "TPL-EXPLICIT"}, manifest, templates); got != "explicit-body" {
		t.Fatalf("TemplateRef got %q, want explicit-body", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "t2", Template: "explicit.yaml"}, manifest, templates); got != "explicit-body" {
		t.Fatalf("Template got %q, want explicit-body", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "t3", PromptTemplate: "templates/explicit.yaml"}, manifest, templates); got != "explicit-body" {
		t.Fatalf("PromptTemplate got %q, want explicit-body", got)
	}

	// Tier 2: TemplateMapping.
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "task-mapped"}, manifest, templates); got != "mapped-body" {
		t.Fatalf("TemplateMapping got %q, want mapped-body", got)
	}

	// Tier 3: Direct ID / filename match.
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "task-direct"}, manifest, templates); got != "direct-body" {
		t.Fatalf("Direct match got %q, want direct-body", got)
	}

	// Tier 4: Convention fallback (preflight -> kickoff, *-critique -> *-adv, stem -> *-spec, lead_integrator -> integrator-spec).
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "wave-1-preflight"}, manifest, templates); got != "kickoff-body" {
		t.Fatalf("preflight fallback got %q, want kickoff-body", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "wave-2-arch-critique"}, manifest, templates); got != "adv-body" {
		t.Fatalf("critique fallback got %q, want adv-body", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "wave-3-build"}, manifest, templates); got != "spec-body" {
		t.Fatalf("stem-spec fallback got %q, want spec-body", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "wave-4-unknown", Role: "lead_integrator"}, manifest, templates); got != "integrator-body" {
		t.Fatalf("lead_integrator fallback got %q, want integrator-body", got)
	}
	if got := resolveTaskTemplate(pack.TaskConfig{ID: "unmatched-task"}, manifest, templates); got != "" {
		t.Fatalf("unmatched task got %q, want empty string", got)
	}
}
