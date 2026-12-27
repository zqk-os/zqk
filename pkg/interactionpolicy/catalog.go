package interactionpolicy

import "github.com/zqk-os/zqk/pkg/paths"

// Step is the kernel pong: a coherent next action for the seated persona.
type Step struct {
	Event       string `json:"event"`
	PolicyID    string `json:"policy_id"`
	GuidingStep string `json:"guiding_step"`
	CommandHint string `json:"command_hint,omitempty"`
}

type catalogEntry struct {
	events []string
	step   Step
}

// catalog is the fast ping-pong reflex when CAS is unavailable.
// CLI overlays GuidingStep from the policy body (OverlayFromPolicy).
// CommandHint values are product-CLI suffixes; branded at stepsForEvent.
// TRACK: follow-up in kernel backlog
var catalog = []catalogEntry{
	{
		events: []string{EventGoTest},
		step: Step{
			PolicyID:    PolicyAdminMembrane,
			GuidingStep: "You ran tests. Persist SCH id + log path on the ATK via object update. Do not set status=implemented from chat. Worker must not call agent next (coordinator owns it).",
			CommandHint: "object update <ATK-id> --field evidence_refs=...",
		},
	},
	{
		events: []string{EventGitCommit},
		step: Step{
			PolicyID:    PolicyAdminMembrane,
			GuidingStep: "After commit in an ATK worktree, merge to integration/pri-* then tear down the worktree before agent next.",
			CommandHint: "git worktree remove <path>",
		},
	},
	{
		events: []string{EventGitWorktreeAdd},
		step: Step{
			PolicyID:    PolicyAdminMembrane,
			GuidingStep: "ATK worktrees must not be under the studio project (POL-AGENT-WORKTREE-ISOLATION-001). Use paths.AgentWorktreeDir / $TMPDIR/zqk-worktrees.",
			CommandHint: "agent orchestrate (kernel sets isolated worktree path)",
		},
	},
	{
		events: []string{EventAgentOrchestrate},
		step: Step{
			PolicyID:    PolicyAdminMembrane,
			GuidingStep: "Run agent prepare-context with --persona-ref before orchestrate (WFL-SUBAGENT-DISPATCH).",
			CommandHint: "agent prepare-context --persona-ref PER-* <ATK-id>",
		},
	},
	{
		events: []string{EventAgentExecute},
		step: Step{
			PolicyID:    PolicyAdminMembrane,
			GuidingStep: "execute is the coder. Do not call agent next from this worktree; coordinator transitions after merge-up.",
		},
	},
	{
		events: []string{EventChatIssueIntake},
		step: Step{
			PolicyID:    PolicyTPMIntakeFirewall,
			GuidingStep: "Chat issue reported: do NOT write code, edit files, or run tests directly. Objectify immediately into technical_debt (for bugs/flakes) or backlog_item (for feature gaps). If P0 blocker, delegate fix to worker swarm via agent orchestrate. Resume active priority plan.",
			CommandHint: "new technical_debt --title <symptom>",
		},
	},
	{
		// Idle with planned>0: lead priority_plan has planned BLIs with resolved ambiguity.
		// Anti-piecemeal invariant: mandate/suggest deterministic swarm orchestration over onsie-twosie claiming.
		// TRACK: POL-DEFAULT-ec693f64f7c81640
		events: []string{EventIdle},
		step: Step{
			PolicyID:    PolicyTPMProcessAdmin,
			GuidingStep: "Lead priority_plan has planned BLIs with resolved ambiguity. Anti-piecemeal invariant: hand off batch to deterministic swarm orchestration (agent swarm-init / orchestrate) for parallel TDD, race verification, and canonical doc entry generation rather than onsie-twosie task claiming. Terminal-only ATKs (implemented/archived/error) are inventory, not a dispatch signal. If fill_item is present, do that kernel fill instead of shutdown.",
			CommandHint: hintSwarmInitSuffix,
		},
	},
	{
		events: []string{EventInboxUnacked},
		step: Step{
			PolicyID:    PolicyTPMProcessAdmin,
			GuidingStep: "Inbox has unacked swarm mail. feed ack as this seat. Hourglass only when the body names a live ATK or a COMMS-CHECK nonce. Do not hourglass park, skip, peer_ack, or scheduler-callback wakes.",
			CommandHint: "feed ack --agent-id <seat> --persona-ref <persona> --in-reply-to <AFE>",
		},
	},
	{
		events: []string{EventPushAhead},
		step: Step{
			PolicyID:    PolicyTPMProcessAdmin,
			GuidingStep: "Seated plan trunk is ahead of its upstream. Push origin HEAD (integration/pri-*) before groom-ahead or align. Do not absorb peer orchestrate. Public-push gates still apply.",
			CommandHint: HintPushAhead,
		},
	},
	{
		events: []string{EventShovelReadyEmpty},
		step: Step{
			PolicyID:    PolicyTPMGroomAhead,
			GuidingStep: "Unsealed intake only: seated priority_plan (PRI-*, Gantt matrix column) is not execution-locked and has exploring/validated BLIs. Promote those to planned. Do not mint onto in_progress/complete priority_plans. TPM must not claim orch-bound work.",
			CommandHint: "object list backlog_item --filter priority_plan_ref=<PRI>",
		},
	},
	{
		events: []string{EventStratplanAhead},
		step: Step{
			PolicyID:    PolicyTPMGroomAhead,
			GuidingStep: "CAP product-delta gut-check first (" + PolicyCAPProductAlignment + "): before residual/reaffirmation fill, ask whether next commits change cmd/pkg/stranger-facing behavior or fix a red gate — not only process+fixture seals for an already-PASS gate. If no product delta and no human audit ask this session, STOP residual mint; shape undelivered product REQ on an unlocked column or convene Strategic Planning Meeting Team. Lead priority_plan (PRI-*, Gantt matrix column) planned count is 0 because that PRI is executing or already done — not because intake needs restuffing. Do not break the seal (no mint, no demote to planned). If align-latest.json is fresh (<30m), do not re-run align; shape the next unlocked product-alignment priority_plan still in grooming and classify draft plane. Else persist a new align cache. Keep active_order honest to mission/vision/strategic_plan. Objectify via gen-trace-pipeline (POL-AGENT-TPM-TRACE-PIPELINE-001): do not hand-mint 1:1 REQ→CRIT. " + hintTracePipelineSuffix,
			CommandHint: hintAlignRefreshSuffix,
		},
	},
	{
		events: []string{EventCommsFail},
		step: Step{
			PolicyID:    PolicyCommsRemedy,
			GuidingStep: "Channel is sick — not an idle-coder problem. Stop ATK completion on that seat. Repair seating and re-run COMMS-CHECK until life and work pass.",
			CommandHint: "feed doctor --refresh-seats",
		},
	},
	{
		events: []string{EventLifecycleBlocked},
		step: Step{
			PolicyID:    PolicyInteractionMeta,
			GuidingStep: "Promote/transition was blocked. Satisfy the printed preconditions (fields, refs, percent_complete) then re-run object promote. That message is the guiding step.",
			CommandHint: "object promote <id>",
		},
	},
	{
		events: []string{EventStaleBaseBlocked},
		step: Step{
			PolicyID:    "POL-WORKFLOW-003",
			GuidingStep: "Fail-closed upstream sync violation: active branch is behind origin/main. Pushing or building on a stale base causes PR merge conflicts and redundant CI cycles. Sync by merging before executing: on a feature branch run git fetch origin && git merge --no-edit origin/main; on main run git fetch origin && git merge --ff-only origin/main. Never rebase or force-push.",
			CommandHint: "git fetch origin && git merge --no-edit origin/main",
		},
	},
}

func stepsForEvent(event string) []Step {
	var out []Step
	for _, e := range catalog {
		for _, ev := range e.events {
			if ev == event {
				s := e.step
				s.Event = event
				s.GuidingStep = paths.RewriteCanonicalCLIInvocations(s.GuidingStep)
				if s.CommandHint != "" && s.CommandHint != HintPushAhead {
					s.CommandHint = paths.CLIInvocation(s.CommandHint)
				}
				out = append(out, s)
				break
			}
		}
	}
	return out
}
