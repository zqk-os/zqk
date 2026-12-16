package agentprompt

import (
	"context"
	"fmt"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

// Cap stage prompt_template ids (kernel objects). Shared preamble is prepended
// on every lap so agents re-imprint CAP posture — TRACK: /
// REQ-CAP-STAGE-PROMPTS-001 / CRIT-CAP-STAGE-PROMPTS-001.
const (
	CapStagePreambleTemplateID        = "PROMPT-CAP-STAGE-PREAMBLE"
	CapStagePlanningTemplateID        = "PROMPT-CAP-STAGE-PLANNING"
	CapStageDesignTemplateID          = "PROMPT-CAP-STAGE-DESIGN"
	CapStageGroomingTemplateID        = "PROMPT-CAP-STAGE-GROOMING"
	CapStageOrchestratingTemplateID   = "PROMPT-CAP-STAGE-ORCHESTRATING"
	CapStageReviewTemplateID          = "PROMPT-CAP-STAGE-REVIEW"
	CapStageMetricsTemplateID         = "PROMPT-CAP-STAGE-METRICS"
	CapStageSelfImprovementTemplateID = "PROMPT-CAP-STAGE-SELF-IMPROVEMENT"
	CapStageSentinelStageTemplateID   = "PROMPT-CAP-STAGE-SENTINEL"
)

// CapStagePromptTemplateIDs maps CapStages labels → prompt_template ids.
var CapStagePromptTemplateIDs = map[string]string{
	"cap_stage_planning":         CapStagePlanningTemplateID,
	"cap_stage_design":           CapStageDesignTemplateID,
	"cap_stage_grooming":         CapStageGroomingTemplateID,
	"cap_stage_orchestrating":    CapStageOrchestratingTemplateID,
	"cap_stage_review":           CapStageReviewTemplateID,
	"cap_stage_metrics":          CapStageMetricsTemplateID,
	"cap_stage_self_improvement": CapStageSelfImprovementTemplateID,
	"cap_stage_sentinel":         CapStageSentinelStageTemplateID,
}

// CapStageWakeOptions optional substitutions for stage AGI bodies.
type CapStageWakeOptions struct {
	PlanID string
	CvsID  string
}

// BuildCapStageWakePrompt loads shared preamble + stage template bodies from the kernel.
// Falls back to a minimal inline contract if objects are missing (fail-open for CAP ticks).
func BuildCapStageWakePrompt(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, stage string, opts CapStageWakeOptions) (string, error) {
	stage = strings.TrimSpace(stage)
	if stage == "" {
		return "", fmt.Errorf("cap stage required")
	}
	preamble := readPromptBody(ctx, sp, secCtx, CapStagePreambleTemplateID)
	if preamble == "" {
		preamble = fallbackCapPreamble()
	}
	stageID := CapStagePromptTemplateIDs[stage]
	stageBody := ""
	if stageID != "" {
		stageBody = readPromptBody(ctx, sp, secCtx, stageID)
	}
	if stageBody == "" {
		stageBody = fallbackCapStageBody(stage)
	}

	var sb strings.Builder
	sb.WriteString(preamble)
	sb.WriteString("\n\n---\n")
	sb.WriteString(stageBody)
	if opts.PlanID != "" {
		sb.WriteString("\n\nplan_id: ")
		sb.WriteString(opts.PlanID)
	}
	if opts.CvsID != "" {
		sb.WriteString("\nparent_cvs_id: ")
		sb.WriteString(opts.CvsID)
	}
	sb.WriteString("\ncap_stage: ")
	sb.WriteString(stage)
	return sb.String(), nil
}

// CapStageTemplateCoverage reports missing CapStages map entries (for tests / audit).
func CapStageTemplateCoverage() (missing []string) {
	for _, stage := range whatsnext.CapStages {
		if CapStagePromptTemplateIDs[stage] == "" {
			missing = append(missing, stage)
		}
	}
	return missing
}

func readPromptBody(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id string) string {
	if sp == nil || id == "" {
		return ""
	}
	obj, err := sp.Read(ctx, secCtx, id)
	if err != nil || obj == nil {
		return ""
	}
	body, _ := obj[objects.FieldKeyPromptBody].(string)
	return strings.TrimSpace(body)
}

func fallbackCapPreamble() string {
	return paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
		"CAP loop posture (%s / CAP_LOOP_CONTRACT):\n"+
			"- Honor docs/architecture/CAP_LOOP_CONTRACT.md (`zqk explain CAP_LOOP_CONTRACT`).\n"+
			"- No forged cap_cycle advances; every transition requires persisted kernel artifacts or fresh verification evidence.\n"+
			"- Zero-trust completions: verify with real command output before marking work complete.\n"+
			"- Notify hourglass (`POL-AGENT-ORCH-HOURGLASS-001`): directed peer steers/wakes require `--await-peer-ack`.\n"+
			"- TPM process-admin altitude (`POL-AGENT-TPM-PROCESS-ADMIN-001`): TPM plans, grooms, mints/promotes kernel objects via CLI, and orchestrates peers; TPM does not cut peer ATKs or edit application source files.\n"+
			"- Maintain the 3-plan runway (`POL-AGENT-THREE-PLAN-RUNWAY-001`, `POL-AGENT-TPM-GROOM-AHEAD-001`) and plan-scoped branch/PR discipline (`POL-CODE-BRANCH-001`, `POL-WORKFLOW-002`).",
		objects.JobIDCapOrchestrator,
	))
}

var fallbackCapStageContracts = map[string]string{
	"cap_stage_planning": "STAGE: cap_stage_planning (Stage 1 of 8)\n" +
		"OBJECTIVE: Orient with `" + paths.CLIInvocation("workflow whats-next --format json --agent-id <seat>") + "` and Glossary (`" + paths.CLIInvocation("explain COUNCIL_OF_PERSONAS") + "`), convene the Council of Personas Strategic Planning Meeting (`PER-COMMUNITY-TPM`, `PER-COMMUNITY-SYSTEM-ARCHITECT`, `PER-COMMUNITY-SOFTWARE-ENGINEER`, `PER-COMMUNITY-QA-AUDITOR`, `PER-DEFAULT-OPERATOR`) before minting/prioritizing the 3-plan runway (or when runway depth <= 1) to assess current state, marketplace viability & user-adoption gaps, and target roadmap, and align mission, milestones, and the 3-plan execution runway (POL-AGENT-THREE-PLAN-RUNWAY-001).\n" +
		"EXIT ARTIFACTS: Council of Personas alignment reflected in persisted `priority_plan` objects with runway depth >= 3 priority plans (1 active lead + 2 upcoming groomed/shaped columns) verified via `" + paths.CLIInvocation("workflow whats-next --format json --agent-id <seat>") + "`; do not advance without persisted plan alignment.",
	"cap_stage_design": "STAGE: cap_stage_design (Stage 2 of 8)\n" +
		"OBJECTIVE: Author verifiable architecture/spec docs under docs/architecture/ or docs/specs/, register `decision` and timeless `requirement` objects with Three-Fold Proof `criteria` (Static Floor, Operational Proof, Negative Boundary) and 1:1 `test_case` bindings.\n" +
		"EXIT ARTIFACTS: Registered `decision`, `requirement`, `criteria`, and `test_case` IDs in the kernel graph; do not advance without verifiable specification contracts.",
	"cap_stage_grooming": "STAGE: cap_stage_grooming (Stage 3 of 8)\n" +
		"OBJECTIVE: Slice each upcoming `priority_plan` into 2–5 atomic shovel-ready `backlog_item` objects (1–3 criteria each), promote intentional drafts to CAS, and eliminate grooming no-ops when `planned=0` on a wrapping column (POL-AGENT-TPM-GROOM-AHEAD-001).\n" +
		"EXIT ARTIFACTS: Ordered shovel-ready `planned` BLI IDs linked to criteria; do not advance with zero shovel-ready work unless wrapping the active column.",
	"cap_stage_orchestrating": "STAGE: cap_stage_orchestrating (Stage 4 of 8)\n" +
		"OBJECTIVE: Lock the lead `priority_plan` in `in_progress` on a plan-scoped branch from `origin/main` (POL-CODE-BRANCH-001), dispatch atomic BLIs to peer craftsmen with prepared context (TPM does not edit source code per POL-AGENT-TPM-PROCESS-ADMIN-001), and track directed wakes with `--await-peer-ack` (POL-AGENT-ORCH-HOURGLASS-001).\n" +
		"EXIT ARTIFACTS: Claimed BLI/ATK IDs, active branch/worktree references, and registered hourglass ack tracking; do not advance until peer deliverables are submitted.",
	"cap_stage_review": "STAGE: cap_stage_review (Stage 5 of 8)\n" +
		"OBJECTIVE: Execute zero-trust verification (`go test -race`, `" + paths.CLIInvocation("system check") + "`, `" + paths.CLIInvocation("test run") + "`), verify every claimed criterion against fresh passing output, and package one cohesive PR per `priority_plan` (POL-WORKFLOW-002).\n" +
		"EXIT ARTIFACTS: Passing verification evidence, verified criterion/test transitions, and PR URL/number; do not advance without zero-trust verification evidence.",
	"cap_stage_metrics": "STAGE: cap_stage_metrics (Stage 6 of 8)\n" +
		"OBJECTIVE: Record quantitative delivery throughput, test pass/flake rates, 3-plan runway depth, and open `technical_debt` counts against the active convergence session (CVS).\n" +
		"EXIT ARTIFACTS: Persisted metrics snapshot linked to the active CVS / `priority_plan`; do not advance without recorded lap telemetry.",
	"cap_stage_self_improvement": "STAGE: cap_stage_self_improvement (Stage 7 of 8)\n" +
		"OBJECTIVE: Cluster open `technical_debt` and recurring lap friction to mint `technical_debt` entries or codify preventive invariants into `policy`, `prompt_template`, or `agent_skill` objects.\n" +
		"EXIT ARTIFACTS: Objectified `technical_debt` / `policy` / `prompt_template` updates (or explicit clean-lap audit note); do not advance without completing the friction audit.",
	"cap_stage_sentinel": "STAGE: cap_stage_sentinel (Stage 8 of 8)\n" +
		"OBJECTIVE: Run full end-of-lap integrity checks (`" + paths.CLIInvocation("system check") + "`), reconcile stale daemon locks, orphan drafts, and unacknowledged feed items, confirm `main` fast-forwarded to `origin/main`, and prepare clean handoff to `cap_stage_planning`.\n" +
		"EXIT ARTIFACTS: Clean `" + paths.CLIInvocation("system check") + "` verification and reconciled draft/feed state; advance to `cap_stage_planning` only after sentinel checks pass fail-closed.",
}

func fallbackCapStageBody(stage string) string {
	if body, ok := fallbackCapStageContracts[stage]; ok {
		return body
	}
	return "STAGE: " + stage + "\nExecute this CAP stage per CAP_LOOP_CONTRACT delivery evidence; do not advance without artifacts."
}
