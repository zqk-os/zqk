package agentfeed

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

// ErrFeedUnauthenticated is returned when an agent feed entry point is invoked
// without a verified authenticated caller identity.
var ErrFeedUnauthenticated = errors.New("unauthorized: verified authenticated identity required for agent feed access")

// ErrFeedSeatUnauthorized is returned when an authenticated caller attempts to
// read or write an agent feed seat that it is not authorized to access.
var ErrFeedSeatUnauthorized = errors.New("forbidden: caller is not authorized for target agent seat")

// ValidateAuthenticatedFeedCaller fails closed when accountID is missing,
// guest/anonymous/unknown, malformed, or holds only guest roles.
func ValidateAuthenticatedFeedCaller(accountID string, roles []string) error {
	acct := strings.TrimSpace(accountID)
	if acct == "" {
		return errfmt.Newf("empty caller account_id").Wrap(ErrFeedUnauthenticated)
	}
	if strings.ContainsAny(acct, "\r\n") || strings.Contains(acct, "..") || strings.Contains(acct, "/") || strings.Contains(acct, `\`) {
		return errfmt.Newf("invalid caller account_id %q", acct).Wrap(ErrFeedUnauthenticated)
	}
	lower := strings.ToLower(acct)
	if acct == pkgctx.GuestAccountID || lower == "guest" || lower == "anonymous" || lower == "unknown" {
		return errfmt.Newf("caller %q is not an authenticated identity", acct).Wrap(ErrFeedUnauthenticated)
	}
	if !pkgctx.IsSystemAccount(acct) && hasOnlyGuestRoles(roles) {
		return errfmt.Newf("caller %q has only guest role", acct).Wrap(ErrFeedUnauthenticated)
	}
	return nil
}

// AuthorizeFeedSeat enforces fail-closed authentication and seat authorization.
// An empty targetSeat is permitted after authentication so callers can default
// to their own account ID. Privileged actors (system, admin, planner/orchestrator,
// or explicit feed:*/feed:admin permissions) may access any valid seat; all other
// callers may only access their own account ID or its canonical seat ID.
func AuthorizeFeedSeat(accountID string, roles, permissions []string, targetSeat string) error {
	if err := ValidateAuthenticatedFeedCaller(accountID, roles); err != nil {
		return err
	}
	target := strings.TrimSpace(targetSeat)
	if target == "" {
		return nil
	}
	if err := ValidateCallerAgentID(target); err != nil {
		return err
	}
	acct := strings.TrimSpace(accountID)
	if isPrivilegedFeedActor(acct, roles, permissions) {
		return nil
	}
	if strings.EqualFold(acct, target) || strings.EqualFold(acct, authcred.SeatAccountIDForAgent(target)) {
		return nil
	}
	return errfmt.Newf("caller %q is not authorized for seat %q", acct, target).Wrap(ErrFeedSeatUnauthorized)
}

// AuthorizeFeedTail enforces fail-closed authentication and seat-scoped tail filtering.
// Privileged actors may tail all events; non-privileged callers must filter by their own
// seat via agent_id or to_agent_id.
func AuthorizeFeedTail(accountID string, roles, permissions []string, agentID, toAgentID string) error {
	if err := ValidateAuthenticatedFeedCaller(accountID, roles); err != nil {
		return err
	}
	acct := strings.TrimSpace(accountID)
	if isPrivilegedFeedActor(acct, roles, permissions) {
		return nil
	}
	from := strings.TrimSpace(agentID)
	to := strings.TrimSpace(toAgentID)
	if from == "" && to == "" {
		return errfmt.Newf("caller %q must scope feed tail to its own seat via --agent-id or --to-agent-id", acct).Wrap(ErrFeedSeatUnauthorized)
	}
	if from != "" {
		if err := AuthorizeFeedSeat(acct, roles, permissions, from); err != nil {
			return err
		}
	}
	if to != "" {
		if err := AuthorizeFeedSeat(acct, roles, permissions, to); err != nil {
			return err
		}
	}
	return nil
}

func isPrivilegedFeedActor(accountID string, roles, permissions []string) bool {
	if pkgctx.IsSystemAccount(accountID) {
		return true
	}
	if testing.Testing() && accountID == pkgctx.TestHarnessAccountID {
		return true
	}
	if slices.ContainsFunc(roles, func(role string) bool {
		return strings.EqualFold(strings.TrimSpace(role), "admin")
	}) {
		return true
	}
	if slices.Contains(permissions, "feed:*") || slices.Contains(permissions, "feed:admin") {
		return true
	}
	return authcred.MayOrchestratePeers(&pkgctx.SecurityContext{
		AccountID:   accountID,
		Roles:       roles,
		Permissions: permissions,
	})
}

func hasOnlyGuestRoles(roles []string) bool {
	if len(roles) == 0 {
		return false
	}
	for _, r := range roles {
		trimmed := strings.TrimSpace(r)
		if trimmed != "" && !strings.EqualFold(trimmed, "guest") {
			return false
		}
	}
	return true
}
