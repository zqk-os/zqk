package interactionpolicy

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
)

// Result is the ping-pong payload for CLI / hooks.
type Result struct {
	Matched bool   `json:"matched"`
	Event   string `json:"event"`
	Step    *Step  `json:"step,omitempty"`
}

// Evaluate returns the catalog step for event, preferring any step whose
// PolicyID is bound on the persona and falling back to the catalog default
// when no bound policy matches (so binding custom policies never silences
// default guiding-step guidance).
func Evaluate(persona map[string]any, event string) Result {
	event = strings.TrimSpace(event)
	out := Result{Event: event}
	if event == "" {
		return out
	}
	candidates := stepsForEvent(event)
	if len(candidates) == 0 {
		return out
	}
	bound := objects.CollectPersonaInteractionPolicyRefs(persona)
	if len(bound) > 0 {
		allow := make(map[string]struct{}, len(bound))
		for _, id := range bound {
			allow[id] = struct{}{}
		}
		for _, s := range candidates {
			if _, ok := allow[s.PolicyID]; ok {
				cp := s
				out.Matched = true
				out.Step = &cp
				return out
			}
		}
	}
	s := candidates[0]
	out.Matched = true
	out.Step = &s
	return out
}
