package interactionpolicy

import (
	"fmt"
	"strings"
)

// TurnContinue is the vendor-agnostic "seat turn ended → keep going?" decision.
// Host adapters (Cursor stop hook, Claude block, etc.) only specialize delivery.
type TurnContinue struct {
	Continue bool   `json:"continue"`
	Message  string `json:"message,omitempty"`
	Event    string `json:"event,omitempty"`
	Key      string `json:"key,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// TurnContinueInput is compiled ambient + guiding hunger for one seat stop.
type TurnContinueInput struct {
	InboxUnacked          int
	OutboxAwaitingPeerAck int
	GuidingEvent          string
	GuidingStep           string
	CommandHint           string
	PolicyID              string
	CapLoopActive         bool
	SteeringNudge         string
	FillItemCommandHint   string
	GutCheck              GutCheckVerdict
}

const (
	reasonInboxUnacked       = "inbox_unacked"
	reasonCapKeepWorking     = "cap_keep_working"
	reasonGuidingKeepWork    = "guiding_keep_working"
	reasonNoDrive            = "no_drive"
	reasonRemintHintStrip    = "remint_hint_stripped"
	reasonHourglassKeepWork  = "hourglass_keep_working"
	reasonProductDeltaStop   = "product_delta_gut_check_stop"
	defaultInboxContinue     = "Inbox has unacked swarm mail. Ack as this seat, then keep working (do not end the turn while peers await)."
	defaultCapContinue       = "CAP loop active. Query workflow whats-next and advance without idling."
	defaultHourglassContinue = "Hourglass open (outbox awaiting peer_ack). Do NOT remint agent swarm-init / ORCHESTRATE_PLAN. await_peer_ack_keep_working: advance fill_item / local TPM work; ring peers only via feed steer|wake --await-peer-ack."
	// Remint strip must also scrub GuidingStep swarm-init prose
	// or CAP refuses remint, burns Cursor stop loop_limit, then sits idle until a human intervenes.
	defaultRemintStrippedContinue = "Seat-worker/scheduler owns ORCHESTRATE_PLAN and swarm-init — do NOT remint from chat. Query workflow whats-next; advance fill_item / absorb peer lands / process-admin; keep CAP moving."
	capLoopPreamble               = "CONTINUOUS AUTONOMOUS PROGRESSION (CAP LOOP): "
)

// CommandHintIsDispatchRemint reports hints that belong on seat-worker/scheduler
// dispatch, not host chat remint (ORCHESTRATE_PLAN / swarm-init / directed steer).
func CommandHintIsDispatchRemint(hint string) bool {
	h := strings.TrimSpace(hint)
	if h == "" {
		return false
	}
	low := strings.ToLower(h)
	return strings.Contains(h, "ORCHESTRATE_PLAN") ||
		strings.Contains(h, "feed steer --to-agent-id") ||
		strings.Contains(h, HintOrchestratePrefix) ||
		strings.Contains(low, "swarm-init") ||
		strings.Contains(low, hintSwarmInitSuffix) ||
		strings.Contains(low, HintSwarmInitText)
}

// CompileTurnContinue decides whether a seat host must auto-continue the turn.
// Ping-pong invariant (POL-AGENT-INTERACTION-POLICY-001): never silence when
// hunger exists. Idle with planned work / CAP active still continues; remint
// dispatch hints are stripped so chat is not the scheduler. Open peer-ack
// hourglass suppresses swarm-init / ORCHESTRATE remint (await_peer_ack_keep_working).
func CompileTurnContinue(in TurnContinueInput) TurnContinue {
	ev := strings.TrimSpace(in.GuidingEvent)
	step := strings.TrimSpace(in.GuidingStep)
	hint := strings.TrimSpace(in.CommandHint)
	pol := strings.TrimSpace(in.PolicyID)
	fill := strings.TrimSpace(in.FillItemCommandHint)
	stripped := false
	if CommandHintIsDispatchRemint(hint) {
		hint = ""
		stripped = true
		step = scrubDispatchRemintProse(step)
	}
	hourglass := in.OutboxAwaitingPeerAck > 0
	if hourglass {
		// Never re-issue dispatch remints while peers owe acks on directed steers.
		hint = ""
		stripped = true
		step = defaultHourglassContinue
		if fill != "" {
			step = step + " fill_item: " + fill + " (prefer kernel-integrity heal-dangling --apply over stale autofix dangling wording; no residual mint)."
		}
	}

	// CAP product-delta gut-check (POL-AGENT-CAP-PRODUCT-ALIGNMENT-001): theater risk
	// overrides keep-working fill/groom prose so hourglass cannot license residual mint.
	gutStop := in.CapLoopActive && in.GutCheck.TheaterRisk && in.InboxUnacked == 0
	if gutStop {
		step = AppendGutCheck(step, in.GutCheck)
		hint = HintProductReplenish()
		if hourglass && fill != "" {
			step = step + " fill_item: " + fill + " (no residual mint; draft heal only)."
		}
		pol = PolicyCAPProductAlignment
	}

	// Host auto-continue is for CAP / swarm seats only. Ordinary IDE chats must
	// be allowed to stop (marker/plan absent and empty inbox → no drive).
	if in.InboxUnacked == 0 && !in.CapLoopActive {
		return TurnContinue{Continue: false, Reason: reasonNoDrive, Event: ev}
	}

	if in.InboxUnacked > 0 {
		if step == "" {
			step = defaultInboxContinue
		}
		msg := formatContinueMessage(pol, step, hint, in.SteeringNudge, in.CapLoopActive)
		key := fmt.Sprintf("%s|%s|%s", pol, EventInboxUnacked, hint)
		return TurnContinue{
			Continue: true,
			Message:  msg,
			Event:    EventInboxUnacked,
			Key:      key,
			Reason:   reasonInboxUnacked,
		}
	}

	if step == "" {
		step = defaultCapContinue
		if ev == "" {
			ev = EventIdle
		}
	}

	msg := formatContinueMessage(pol, step, hint, in.SteeringNudge, in.CapLoopActive)
	if ev == "" {
		ev = EventIdle
	}
	key := fmt.Sprintf("%s|%s|%s|hg=%d|gc=%d", pol, ev, hint, in.OutboxAwaitingPeerAck, boolInt(gutStop))
	reason := resolveContinueReason(in.CapLoopActive, gutStop, hourglass, stripped)
	return TurnContinue{
		Continue: true,
		Message:  msg,
		Event:    ev,
		Key:      key,
		Reason:   reason,
	}
}

func formatContinueMessage(policyID, step, hint, steeringNudge string, capLoopActive bool) string {
	msg := joinPolicy(policyID, step)
	if hint != "" && !strings.Contains(msg, hint) {
		msg = msg + " Next: " + hint
	}
	if n := strings.TrimSpace(steeringNudge); n != "" {
		msg = msg + n
	}
	if capLoopActive {
		msg = capLoopPreamble + msg
	}
	return msg
}

func resolveContinueReason(capLoopActive, gutStop, hourglass, stripped bool) string {
	switch {
	case gutStop:
		return reasonProductDeltaStop
	case hourglass:
		return reasonHourglassKeepWork
	case stripped:
		return reasonRemintHintStrip
	case capLoopActive:
		return reasonCapKeepWorking
	default:
		return reasonGuidingKeepWork
	}
}

func joinPolicy(policyID, step string) string {
	if policyID == "" {
		return step
	}
	if strings.HasPrefix(step, policyID) {
		return step
	}
	return policyID + ": " + step
}

// scrubDispatchRemintProse replaces catalog idle text that still tells chat to
// hand off via swarm-init/orchestrate after CommandHint was stripped. Leaving
// that prose in the followup is what makes CAP refuse → stop → loop_limit out.
func scrubDispatchRemintProse(step string) string {
	s := strings.TrimSpace(step)
	if s == "" {
		return defaultRemintStrippedContinue
	}
	low := strings.ToLower(s)
	if strings.Contains(low, "swarm-init") ||
		strings.Contains(low, "swarm init") ||
		strings.Contains(low, "orchestrate") ||
		strings.Contains(low, "anti-piecemeal") ||
		strings.Contains(low, "hand off batch") {
		return defaultRemintStrippedContinue
	}
	return s
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
