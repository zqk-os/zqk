package system

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const agentSeatWriteStarWarningObjID = "AGENT-SEAT-WRITE-STAR-WARNING"

func isActiveAgentSession(sess map[string]any) bool {
	if objects.GetString(sess, objects.FieldKeyStatus) != "active" {
		return false
	}
	return objects.GetString(sess, objects.FieldKeySessionType) == "agent_worker" ||
		objects.GetString(sess, objects.FieldKeyAgentID) != emptyValue ||
		objects.GetString(sess, objects.FieldKeyHostSessionID) != emptyValue
}

func resolveProvisionedAgentSeatAccount(ctx context.Context, projectRoot, agentID string, sp storage.ObjectStorageProvider) string {
	state, err := loadAgentSeatsState(projectRoot)
	if err != nil || len(state.Seats) == 0 {
		return emptyValue
	}
	wantedSlug := sanitizeSeatSlug(agentID)
	if wantedSlug != emptyValue {
		for _, seat := range state.Seats {
			accID := strings.TrimSpace(seat.AccountID)
			if accID == emptyValue {
				continue
			}
			if sanitizeSeatSlug(seat.SeatName) != wantedSlug {
				continue
			}
			// Exact seat match: only honor verified non-admin bindings.
			if accountHasWriteStar(ctx, accID, sp) == emptyValue {
				return accID
			}
			return emptyValue
		}
		// Align with zqksession.resolveAgentWorkerAccountID: when the live seat id is not
		// yet registered in agent_seats.json, fall through to any verified non-admin seat
		// so post-onboard hosts do not keep tripping AGENT-SEAT-WRITE-STAR-WARNING.
	}
	// Host-session / unmatched seat: honor provisioned non-admin seat state.
	for _, seat := range state.Seats {
		accID := strings.TrimSpace(seat.AccountID)
		if accID == emptyValue {
			continue
		}
		if accountHasWriteStar(ctx, accID, sp) == emptyValue {
			return accID
		}
	}
	return emptyValue
}

func resolveActiveAgentAccountID(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) string {
	// 1. Explicit ZQK_ACCOUNT_ID override always takes precedence.
	if accID := strings.TrimSpace(zqkenv.AccountID().Get()); accID != emptyValue {
		return accID
	}
	// 2. Provisioned per-seat binding in .zqk/state/agent_seats.json.
	if seatAcc := resolveProvisionedAgentSeatAccount(ctx, projectRoot, zqkenv.AgentID().Get(), sp); seatAcc != emptyValue {
		return seatAcc
	}
	// 3. Process security context or workspace credentials fallback.
	if sec := pkgctx.GetSecurityContext(ctx); sec != nil && sec.AccountID != emptyValue {
		return sec.AccountID
	}
	credPath := paths.CredentialsPath(projectRoot)
	if raw := authcred.ReadCredentialToken(credPath); raw != emptyValue {
		if authcred.IsSignedCredentialEnvelope(raw) {
			if verified, err := authcred.VerifyCredentialEnvelope(raw, projectRoot); err == nil && verified.AccountID != emptyValue {
				return verified.AccountID
			}
		} else if authcred.IsBareAccountToken(raw) {
			return raw
		}
	}
	return pkgctx.SystemAccountID
}

// checkAgentHostWriteStarAccounts emits a Tier 2 warning when an agent host or agent seat
// is seated on an account with write:* (such as ACC-SYSTEM or an admin-privileged account).
func checkAgentHostWriteStarAccounts(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) []CheckResult {
	if projectRoot == emptyValue {
		return nil
	}
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}

	flaggedAccounts := make(map[string]string) // accountID -> reason

	// 1. Check active agent process environment + provisioned seat binding / credentials.
	isAgentEnv := strings.TrimSpace(zqkenv.AgentID().Get()) != emptyValue ||
		zqkenv.ResolveHostSessionID() != emptyValue ||
		strings.TrimSpace(zqkenv.ParentSessionID().Get()) != emptyValue
	if isAgentEnv {
		accID := resolveActiveAgentAccountID(ctx, projectRoot, sp)
		if reason := accountHasWriteStar(ctx, accID, sp); reason != emptyValue {
			flaggedAccounts[accID] = reason
		}
	}

	// 2. Check persisted agent seat bindings (.zqk/state/agent_seats.json).
	if state, err := loadAgentSeatsState(projectRoot); err == nil {
		for _, seat := range state.Seats {
			if reason := accountHasWriteStar(ctx, seat.AccountID, sp); reason != emptyValue {
				flaggedAccounts[seat.AccountID] = reason
			}
		}
	}

	// 3. Check active agent_worker zqk_session objects in storage.
	if sp != nil {
		secCtx := pkgctx.NewSystemSecurityContext()
		if res, err := sp.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindZqkSession}); err == nil && res != nil {
			for _, sess := range res.Objects {
				if !isActiveAgentSession(sess) {
					continue
				}
				// Re-read by ID so stale secondary status indexes cannot false-positive
				// completed agent_worker sessions as still active (blocks pre-commit on exit 3).
				sessID := objects.GetString(sess, objects.FieldKeyID)
				if sessID != emptyValue {
					if fresh, rerr := sp.Read(ctx, secCtx, sessID); rerr == nil && fresh != nil {
						sess = fresh
					}
				}
				if !isActiveAgentSession(sess) {
					continue
				}
				accID := objects.GetString(sess, objects.FieldKeyAccountID)
				reason := accountHasWriteStar(ctx, accID, sp)
				if reason == emptyValue {
					continue
				}
				// After scoped seating, stale agent_worker rows may still carry ACC-SYSTEM
				// while agent_seats.json already binds that seat (or a fallback) to a
				// non-admin account. Treat provisioned seating as converged for check
				// purposes; onboard reconcile retires the residue.
				seatAgentID := objects.GetString(sess, objects.FieldKeyAgentID)
				if provisioned := resolveProvisionedAgentSeatAccount(ctx, projectRoot, seatAgentID, sp); provisioned != emptyValue {
					continue
				}
				flaggedAccounts[accID] = reason
			}
		}
	}

	if len(flaggedAccounts) == 0 {
		return nil
	}

	var results []CheckResult
	fixCmd := paths.CLIUsage("system agent-onboard")
	for accID, reason := range flaggedAccounts {
		results = append(results, CheckResult{
			ObjectID:   agentSeatWriteStarWarningObjID,
			ObjectKind: "system",
			FilePath:   agentSeatsStatePath(projectRoot),
			Issues: []Issue{
				{
					Tier:        2,
					Category:    categorySecurity,
					Message:     fmt.Sprintf("Agent host is seated on account %s which grants write:* (%s). Run `%s` to provision scoped non-admin per-seat agent accounts.", accID, reason, fixCmd),
					AutoFixable: false,
					FixCommand:  fixCmd,
				},
			},
		})
	}
	return results
}

func accountHasWriteStar(ctx context.Context, accountID string, sp storage.ObjectStorageProvider) string {
	accountID = strings.TrimSpace(accountID)
	if accountID == emptyValue {
		return emptyValue
	}
	if pkgctx.IsSystemAccount(accountID) {
		return "system account has implicit write:*"
	}
	if sp == nil {
		return emptyValue
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	accObj, err := sp.Read(ctx, secCtx, accountID)
	if err != nil || accObj == nil {
		return emptyValue
	}
	roles := extractStringSlice(accObj[objects.FieldKeyRoles])
	if slices.Contains(roles, "admin") {
		return "account has admin role (write:*)"
	}
	for _, roleRef := range roles {
		roleObj, rerr := sp.Read(ctx, secCtx, roleRef)
		if rerr != nil || roleObj == nil {
			continue
		}
		perms := extractStringSlice(roleObj[objects.FieldKeyPermissions])
		if slices.Contains(perms, "write:*") || slices.Contains(perms, "*") {
			return fmt.Sprintf("role %s grants write:*", roleRef)
		}
	}
	return emptyValue
}

func extractStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != emptyValue {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}

// appendAgentIdentityCheckResults appends agent seat write:* warnings to system check results.
func appendAgentIdentityCheckResults(cmd *cobra.Command, projectRoot string, results []CheckResult) []CheckResult {
	var ctx context.Context
	var sp storage.ObjectStorageProvider
	if cmd != nil {
		ctx = cmd.Context()
		if rawSP := cli.GetStorageProvider(ctx); rawSP != nil {
			sp, _ = rawSP.(storage.ObjectStorageProvider)
		}
	}
	warnings := checkAgentHostWriteStarAccounts(ctx, projectRoot, sp)
	if len(warnings) == 0 {
		return results
	}
	return append(results, warnings...)
}
