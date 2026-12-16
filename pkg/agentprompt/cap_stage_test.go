package agentprompt

import (
	"context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func TestCapStageTemplateCoverage_complete(t *testing.T) {
	if missing := CapStageTemplateCoverage(); len(missing) != 0 {
		t.Fatalf("CapStages missing template ids: %v", missing)
	}
	if len(CapStagePromptTemplateIDs) != len(whatsnext.CapStages) {
		t.Fatalf("map size %d != CapStages %d", len(CapStagePromptTemplateIDs), len(whatsnext.CapStages))
	}
}

func TestBuildCapStageWakePrompt_fallbackWithoutStorage(t *testing.T) {
	sec := pkgctx.NewSystemSecurityContext()
	got, err := BuildCapStageWakePrompt(context.Background(), nil, sec, "cap_stage_design", CapStageWakeOptions{
		PlanID: "PRI-test",
		CvsID:  "CVS-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CAP loop", "cap_stage_design", "PRI-test", "CVS-test", "cap_stage:"} {
		if !strings.Contains(got, want) {
			t.Fatalf("fallback body missing %q:\n%s", want, got)
		}
	}
}

func TestBuildCapStageWakePrompt_requiresStage(t *testing.T) {
	_, err := BuildCapStageWakePrompt(context.Background(), nil, pkgctx.NewSystemSecurityContext(), "", CapStageWakeOptions{})
	if err == nil {
		t.Fatal("expected error for empty stage")
	}
}

func TestBuildCapStageWakePrompt_substantiveContractsAll8Stages(t *testing.T) {
	sec := pkgctx.NewSystemSecurityContext()
	for _, stage := range whatsnext.CapStages {
		got, err := BuildCapStageWakePrompt(context.Background(), nil, sec, stage, CapStageWakeOptions{
			PlanID: "PRI-runway-1445",
			CvsID:  "CVS-lap-1445",
		})
		if err != nil {
			t.Fatalf("stage %s: unexpected error: %v", stage, err)
		}
		for _, want := range []string{
			"CAP_LOOP_CONTRACT",
			"POL-AGENT-THREE-PLAN-RUNWAY-001",
			"POL-AGENT-TPM-PROCESS-ADMIN-001",
			"OBJECTIVE:",
			"EXIT ARTIFACTS:",
			stage,
			"PRI-runway-1445",
			"CVS-lap-1445",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("stage %s wake prompt missing %q:\n%s", stage, want, got)
			}
		}
		if stage == "cap_stage_planning" {
			for _, want := range []string{"Council of Personas", "--agent-id", "COUNCIL_OF_PERSONAS"} {
				if !strings.Contains(got, want) {
					t.Errorf("cap_stage_planning wake prompt missing %q:\n%s", want, got)
				}
			}
		}
	}
}
