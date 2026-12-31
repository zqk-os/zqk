package whatsnext

import (
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/guard"
)

// WhatsNextDelegation surfaces an operator-signed delegation grant applicable to
// the querying seat or persona, so authority is learned from the seat's own kernel.
type WhatsNextDelegation struct {
	ID                        string     `json:"id" yaml:"id"`
	Delegator                 string     `json:"delegator" yaml:"delegator"`
	DelegateSeat              string     `json:"delegate_seat,omitempty" yaml:"delegate_seat,omitempty"`
	DelegatePersona           string     `json:"delegate_persona,omitempty" yaml:"delegate_persona,omitempty"`
	AllowedInstructionClasses []string   `json:"allowed_instruction_classes" yaml:"allowed_instruction_classes"`
	Exclusions                []string   `json:"exclusions,omitempty" yaml:"exclusions,omitempty"`
	ExpiresAt                 *time.Time `json:"expires_at,omitempty" yaml:"expires_at,omitempty"`
	Status                    string     `json:"status" yaml:"status"`
	Verified                  bool       `json:"verified" yaml:"verified"`
	VerifyCommand             string     `json:"verify_command" yaml:"verify_command"`
}

// LoadSeatDelegations loads delegation grants applicable to agentID and/or personaIDs
// from projectRoot's delegation grant store, verified against registered trust anchors.
func LoadSeatDelegations(projectRoot, agentID string, personaIDs []string) []WhatsNextDelegation {
	root := strings.TrimSpace(projectRoot)
	seat := strings.TrimSpace(agentID)
	if root == "" || (seat == "" && len(personaIDs) == 0) {
		return nil
	}
	store, err := guard.NewDelegationGrantStore(root)
	if err != nil {
		return nil
	}
	results, err := store.ApplicableDelegationsForSeat(seat, personaIDs, time.Now().UTC())
	if err != nil || len(results) == 0 {
		return nil
	}
	out := make([]WhatsNextDelegation, 0, len(results))
	for _, r := range results {
		if r == nil || r.Grant == nil {
			continue
		}
		out = append(out, WhatsNextDelegation{
			ID:                        r.Grant.ID,
			Delegator:                 r.Grant.Delegator,
			DelegateSeat:              r.Grant.DelegateSeat,
			DelegatePersona:           r.Grant.DelegatePersona,
			AllowedInstructionClasses: r.Grant.AllowedInstructionClasses,
			Exclusions:                r.Grant.Exclusions,
			ExpiresAt:                 r.Grant.ExpiresAt,
			Status:                    r.Status,
			Verified:                  r.Valid,
			VerifyCommand:             fmt.Sprintf("zqk grant verify %s", r.Grant.ID),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
