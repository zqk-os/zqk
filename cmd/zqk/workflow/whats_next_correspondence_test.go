package workflow

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestBuildWhatsNextCorrespondence_requiresAgentID(t *testing.T) {
	corr := buildWhatsNextCorrespondence(t.TempDir(), "", "PER-1", []string{"PER-1"}, nil)
	if corr == nil || corr.SkipReason != "agent_id_required" {
		t.Fatalf("corr=%+v", corr)
	}
}

func TestBuildWhatsNextCorrespondence_withActiveTask(t *testing.T) {
	corr := buildWhatsNextCorrespondence(t.TempDir(), "peer-agent-01", "PER-1", nil, map[string]any{
		objects.FieldKeyID:     "ATK-1",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		objects.FieldKeyTitle:  "Do thing",
	})
	if corr.ActiveAgentTask == nil || corr.ActiveAgentTask.ID != "ATK-1" {
		t.Fatalf("active=%+v", corr.ActiveAgentTask)
	}
	if corr.NextActionHint != agentfeed.HintStandbyForbidden && corr.SkipReason == "" {
		// empty feed → continue upgraded to standby_forbidden when task active
		if corr.NextActionHint != agentfeed.HintStandbyForbidden {
			t.Fatalf("hint=%q skip=%q", corr.NextActionHint, corr.SkipReason)
		}
	}
}

// #1315a: Community kernels without Studio-only policies must not cite nonexistent
// POL-AGENT-TPM-PROCESS-ADMIN-001 in whats-next guiding step or table output.
func TestCompileWhatsNextDrive_OmitsNonexistentPolicyIDInCommunityKernel(t *testing.T) {
	t.Setenv(zqkenv.Persona().Name(), "")
	communityStore := &mockWhatsNextStorage{data: map[string]map[string]any{}}
	out := whatsNextOut{
		PriorityPlan:          &whatsNextPriorityPlan{ID: "PRI-STARTER-COMMUNITY-001", Title: "Starter", Status: objects.ObjectStatusActive},
		BacklogCountsByStatus: map[string]int{"planned": 2},
	}

	compileWhatsNextDrive(&out, context.Background(), communityStore, "", nil)
	if out.GuidingStep == nil {
		t.Fatal("expected guiding step for shovel-ready batch")
	}
	if out.GuidingStep.PolicyID != "" {
		t.Fatalf("expected empty PolicyID when policy does not exist in storage, got %q", out.GuidingStep.PolicyID)
	}
	if !strings.Contains(out.GuidingStep.GuidingStep, "Shovel-ready batch detected on PRI-STARTER-COMMUNITY-001") {
		t.Fatalf("expected shovel-ready batch guidance to stay intact, got %q", out.GuidingStep.GuidingStep)
	}

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	if err := writeWhatsNextTable(cmd, out); err != nil {
		t.Fatalf("writeWhatsNextTable failed: %v", err)
	}
	rendered := buf.String()
	if strings.Contains(rendered, interactionpolicy.PolicyTPMProcessAdmin) {
		t.Fatalf("table output must not cite nonexistent %s:\n%s", interactionpolicy.PolicyTPMProcessAdmin, rendered)
	}
	if !strings.Contains(rendered, "  Shovel-ready batch detected on PRI-STARTER-COMMUNITY-001") {
		t.Fatalf("expected guiding step without dangling colon prefix:\n%s", rendered)
	}
}

// #1315b: whats-next --help example must use a seeded community persona (PER-COMMUNITY-*)
// instead of nonexistent PER-DEFAULT-AGENT.
func TestWhatsNextHelp_UsesSeededCommunityPersona(t *testing.T) {
	t.Parallel()
	cmd := NewWhatsNextCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("whats-next --help failed: %v", err)
	}
	helpText := buf.String()
	if strings.Contains(helpText, "PER-DEFAULT-AGENT") {
		t.Fatalf("whats-next --help must not cite PER-DEFAULT-AGENT:\n%s", helpText)
	}
	if !strings.Contains(helpText, "PER-COMMUNITY-CODE-CRAFTSMAN") {
		t.Fatalf("whats-next --help should cite PER-COMMUNITY-CODE-CRAFTSMAN:\n%s", helpText)
	}
}

// #1315c: When Correspondence (seat) skips with agent_id_required, render a concrete
// hint showing how to pass --agent-id or set ZQK_AGENT_ID.
func TestWriteWhatsNextTable_AgentIDRequiredIncludesActionableHint(t *testing.T) {
	t.Parallel()
	out := whatsNextOut{
		Correspondence: &whatsNextCorrespondence{
			SkipReason: "agent_id_required",
		},
	}
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	if err := writeWhatsNextTable(cmd, out); err != nil {
		t.Fatalf("writeWhatsNextTable failed: %v", err)
	}
	rendered := buf.String()
	wantHint := "skip: agent_id_required (pass --agent-id claude-code or set " + zqkenv.AgentID().Name() + ")"
	if !strings.Contains(rendered, wantHint) {
		t.Fatalf("expected %q in table output, got:\n%s", wantHint, rendered)
	}
}
