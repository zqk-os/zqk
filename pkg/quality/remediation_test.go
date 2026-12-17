package quality

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/swarm/metabolism"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow"
)

func TestFindingToRemediationBLI_Success(t *testing.T) {
	finding := metabolism.Finding{
		ID:          "DEFECT-CONCURRENCY-001",
		Lens:        "L-CONCURRENCY",
		Severity:    "E0",
		Title:       "Data Race in Session Cache Lookup",
		Description: "Concurrent map read and write detected by race detector during burst requests.",
		Evidence:    "WARNING: DATA RACE Write at 0x00c00010a088 by goroutine 7",
		Remediation: "Guard session cache read/writes with sync.RWMutex or migrate to sync.Map.",
		Files:       []string{"pkg/session/cache.go"},
	}

	bundle, err := FindingToRemediationBLI(finding, "MLS-DEFECT-REMEDIATION-WAVE1")
	if err != nil {
		t.Fatalf("FindingToRemediationBLI failed: %v", err)
	}

	// 1. Verify Backlog Item fields
	bli := bundle.BacklogItem
	if bli[objects.FieldKeyPriority] != "p0" {
		t.Errorf("expected p0 for E0 severity, got %v", bli[objects.FieldKeyPriority])
	}
	if bli[objects.FieldKeyStatus] != objects.ObjectStatusPlanned {
		t.Errorf("expected planned status, got %v", bli[objects.FieldKeyStatus])
	}
	mlsRefs, _ := bli[objects.FieldKeyMilestoneRefs].([]string)
	if len(mlsRefs) == 0 || mlsRefs[0] != "MLS-DEFECT-REMEDIATION-WAVE1" {
		t.Errorf("unexpected milestone refs: %v", mlsRefs)
	}

	// 2. Verify Three-Fold Criteria & Quality Gate
	req := bundle.Requirement
	criteria := bundle.Criteria
	if len(criteria) != 3 {
		t.Fatalf("expected 3 criteria, got %d", len(criteria))
	}

	if err := workflow.CheckShovelReadyQuality(req, criteria); err != nil {
		t.Fatalf("synthesized remediation failed quality gate: %v", err)
	}

	// 3. Verify Test Case
	tst := bundle.TestCase
	tstCritRefs, _ := tst[objects.FieldKeyCriteriaRefs].([]string)
	if len(tstCritRefs) != 3 {
		t.Errorf("expected test case to link all 3 criteria, got %d", len(tstCritRefs))
	}
}

func TestFindingToRemediationBLI_InvalidFindingFails(t *testing.T) {
	invalid := metabolism.Finding{}
	_, err := FindingToRemediationBLI(invalid, "MLS-1")
	if err == nil {
		t.Fatal("expected error on empty finding, got nil")
	}
}

func TestFindingToRemediationBLI_StatusesMatchLifecycles(t *testing.T) {
	finding := metabolism.Finding{
		ID:          "DEFECT-LIFECYCLE-001",
		Lens:        "L-VALIDATION",
		Severity:    "E1",
		Title:       "Illegal Status Literal in Remediation Bundle",
		Description: "Synthesized objects must only carry statuses defined by their kind lifecycle.",
		Evidence:    "status_literal_correspondence_test.go:401",
		Remediation: "Use awaiting_verification for synthesized criteria.",
	}

	bundle, err := FindingToRemediationBLI(finding, "MLS-DEFECT-REMEDIATION-WAVE1")
	if err != nil {
		t.Fatalf("FindingToRemediationBLI failed: %v", err)
	}

	lcDir := t.TempDir()
	for _, src := range []string{
		filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir, "kernel", "base_object_lifecycle.yaml"),
		filepath.Join("..", "..", "packs", "work", "lifecycles", "backlog_item_lifecycle.yaml"),
		filepath.Join("..", "..", "packs", "work", "lifecycles", "criteria_lifecycle.yaml"),
		filepath.Join("..", "..", "packs", "work", "lifecycles", "requirement_lifecycle.yaml"),
		filepath.Join("..", "..", "packs", "work", "lifecycles", "test_case_lifecycle.yaml"),
	} {
		data, readErr := fileutil.ReadFile(src)
		if readErr != nil {
			t.Fatalf("read lifecycle %s: %v", src, readErr)
		}
		if writeErr := fileutil.WriteFile(filepath.Join(lcDir, filepath.Base(src)), data, paths.FilePerm600); writeErr != nil {
			t.Fatalf("write lifecycle %s: %v", src, writeErr)
		}
	}

	loader := objects.NewLifecycleLoader(lcDir)
	allObjects := append([]map[string]any{bundle.Requirement, bundle.TestCase, bundle.BacklogItem}, bundle.Criteria...)
	for _, obj := range allObjects {
		kind, _ := obj[objects.FieldKeyKind].(string)
		status, _ := obj[objects.FieldKeyStatus].(string)
		valid, err := loader.IsValidStatus(kind, status)
		if err != nil {
			t.Fatalf("IsValidStatus(%q, %q) error: %v", kind, status, err)
		}
		if !valid {
			t.Errorf("object %v (%s) has illegal status %q for its lifecycle", obj[objects.FieldKeyID], kind, status)
		}
	}

	for _, crit := range bundle.Criteria {
		if got := crit[objects.FieldKeyStatus]; got != objects.ObjectStatusAwaitingVerification {
			t.Errorf("expected criteria %v status %q, got %v", crit[objects.FieldKeyID], objects.ObjectStatusAwaitingVerification, got)
		}
	}
}
