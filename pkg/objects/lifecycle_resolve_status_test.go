package objects

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestResolveStatusForKind_BacklogAliasesAndCanonical(t *testing.T) {
	t.Parallel()
	lifecyclesDir := filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir)
	loader := NewLifecycleLoader(lifecyclesDir)

	cases := []struct {
		name         string
		status       string
		wantValue    string
		wantPrelim   bool
		wantIsPrelim bool
		wantUnknown  bool
	}{
		{name: "canonical conceptual", status: ObjectStatusConceptual, wantValue: ObjectStatusConceptual, wantPrelim: true, wantIsPrelim: true},
		{name: "canonical originated", status: ObjectStatusOriginated, wantValue: ObjectStatusOriginated, wantPrelim: false, wantIsPrelim: false},
		{name: "canonical exploring", status: ObjectStatusExploring, wantValue: ObjectStatusExploring, wantPrelim: false, wantIsPrelim: false},
		{name: "alias proposed", status: ObjectStatusProposed, wantValue: ObjectStatusExploring, wantPrelim: false, wantIsPrelim: false},
		{name: "canonical validated", status: ObjectStatusValidated, wantValue: ObjectStatusValidated, wantPrelim: false, wantIsPrelim: false},
		{name: "canonical roadmap", status: ObjectStatusRoadmap, wantValue: ObjectStatusRoadmap, wantPrelim: false, wantIsPrelim: false},
		{name: "canonical deferred", status: ObjectStatusDeferred, wantValue: ObjectStatusDeferred, wantPrelim: false, wantIsPrelim: false},
		{name: "canonical complete", status: ObjectStatusComplete, wantValue: ObjectStatusComplete, wantPrelim: false, wantIsPrelim: false},
		{name: "alias implemented", status: ObjectStatusImplemented, wantValue: ObjectStatusComplete, wantPrelim: false, wantIsPrelim: false},
		{name: "unknown status", status: "invalid_status", wantUnknown: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := loader.ResolveStatusForKind("backlog_item", tc.status)
			if tc.wantUnknown {
				if err == nil {
					t.Fatalf("ResolveStatusForKind(%q) err=nil, want unknown", tc.status)
				}
				if !errors.Is(err, ErrLifecycleStatusUnknown) {
					t.Fatalf("ResolveStatusForKind(%q) err=%v, want ErrLifecycleStatusUnknown", tc.status, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveStatusForKind(%q): %v", tc.status, err)
			}
			if got.Value != tc.wantValue {
				t.Errorf("Value=%q, want %q", got.Value, tc.wantValue)
			}
			if got.Preliminary != tc.wantPrelim {
				t.Errorf("Preliminary=%v, want %v", got.Preliminary, tc.wantPrelim)
			}

			prelim, err := loader.IsPreliminaryStatusForKind("backlog_item", tc.status)
			if err != nil {
				t.Fatalf("IsPreliminaryStatusForKind(%q): %v", tc.status, err)
			}
			if prelim != tc.wantIsPrelim {
				t.Errorf("IsPreliminaryStatusForKind(%q)=%v, want %v", tc.status, prelim, tc.wantIsPrelim)
			}
		})
	}
}

func TestNormalizeStatusForKind_UsesStatusMapping(t *testing.T) {
	t.Parallel()
	lifecyclesDir := filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir)
	loader := NewLifecycleLoader(lifecyclesDir)

	got, err := loader.NormalizeStatusForKind("backlog_item", ObjectStatusProposed)
	if err != nil {
		t.Fatalf("NormalizeStatusForKind(proposed): %v", err)
	}
	if got != ObjectStatusExploring {
		t.Fatalf("NormalizeStatusForKind(proposed)=%q, want exploring", got)
	}

	got, err = loader.NormalizeStatusForKind("backlog_item", ObjectStatusImplemented)
	if err != nil {
		t.Fatalf("NormalizeStatusForKind(implemented): %v", err)
	}
	if got != ObjectStatusComplete {
		t.Fatalf("NormalizeStatusForKind(implemented)=%q, want complete", got)
	}

	// Sibling statuses that both exist must not collapse via status_mapping.
	got, err = loader.NormalizeStatusForKind("priority_plan", ObjectStatusInProgress)
	if err != nil {
		t.Fatalf("NormalizeStatusForKind(priority_plan in_progress): %v", err)
	}
	if got != ObjectStatusInProgress {
		t.Fatalf("NormalizeStatusForKind(priority_plan in_progress)=%q, want in_progress", got)
	}
}

func TestIsValidTransition_UnknownFromRepairPark(t *testing.T) {
	t.Parallel()
	lifecyclesDir := filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir)
	loader := NewLifecycleLoader(lifecyclesDir)
	ok, err := loader.IsValidTransition("technical_debt", ObjectStatusAccepted, ObjectStatusDeferred)
	if err != nil {
		t.Fatalf("IsValidTransition(accepted→deferred): %v", err)
	}
	if !ok {
		t.Fatal("IsValidTransition(accepted→deferred) = false, want repair-park true")
	}
}

func TestNormalizeStatusForKind_UnknownFailsClosed(t *testing.T) {
	t.Parallel()
	lifecyclesDir := filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir)
	loader := NewLifecycleLoader(lifecyclesDir)

	_, err := loader.NormalizeStatusForKind("technical_debt", ObjectStatusAccepted)
	if err == nil {
		t.Fatal("NormalizeStatusForKind(technical_debt, accepted) err=nil, want unknown")
	}
	if !errors.Is(err, ErrLifecycleStatusUnknown) {
		t.Fatalf("NormalizeStatusForKind(technical_debt, accepted) err=%v, want ErrLifecycleStatusUnknown", err)
	}
}

func TestIsPreliminaryStatusForKind_PersonaAndAgentSkillProposedNotPreliminary(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	// Copy base_object_lifecycle.yaml + persona/agent_skill lifecycles into a self-contained dir.
	for _, src := range []string{
		filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir, "kernel", "base_object_lifecycle.yaml"),
		filepath.Join("..", "..", "packs", "agent", "lifecycles", "persona_lifecycle.yaml"),
		filepath.Join("..", "..", "packs", "agent", "lifecycles", "agent_skill_lifecycle.yaml"),
	} {
		data, err := fileutil.ReadFile(src)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", src, err)
		}
		if err := fileutil.WriteSecureFile(filepath.Join(tmpDir, filepath.Base(src)), data); err != nil {
			t.Fatalf("WriteSecureFile: %v", err)
		}
	}
	loader := NewLifecycleLoader(tmpDir)

	for _, kind := range []string{"persona", "agent_skill"} {
		isPrelimConceptual, err := loader.IsPreliminaryStatusForKind(kind, ObjectStatusConceptual)
		if err != nil {
			t.Fatalf("%s conceptual: %v", kind, err)
		}
		if !isPrelimConceptual {
			t.Errorf("%s conceptual should be preliminary", kind)
		}

		isPrelimProposed, err := loader.IsPreliminaryStatusForKind(kind, ObjectStatusProposed)
		if err != nil {
			t.Fatalf("%s proposed: %v", kind, err)
		}
		if isPrelimProposed {
			t.Errorf("%s proposed should NOT be preliminary (#2721)", kind)
		}
	}

	// Verify agent_skill supports reversible downward demote approved -> proposed (#2721).
	ok, err := loader.IsValidTransition("agent_skill", ObjectStatusApproved, ObjectStatusProposed)
	if err != nil || !ok {
		t.Fatalf("agent_skill approved->proposed: ok=%v err=%v, want true/nil", ok, err)
	}
}
