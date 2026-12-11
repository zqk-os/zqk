package system

import (
	"context"
	"encoding/json"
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
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const agentSeatWriteStarWarningObjID = "AGENT-SEAT-WRITE-STAR-WARNING"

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

	// 1. Check active agent process environment + credentials / security context.
	isAgentEnv := strings.TrimSpace(zqkenv.AgentID().Get()) != emptyValue ||
		zqkenv.ResolveHostSessionID() != emptyValue ||
		strings.TrimSpace(zqkenv.ParentSessionID().Get()) != emptyValue
	if isAgentEnv {
		accID := strings.TrimSpace(zqkenv.AccountID().Get())
		if accID == emptyValue {
			if sec := pkgctx.GetSecurityContext(ctx); sec != nil && sec.AccountID != emptyValue {
				accID = sec.AccountID
			}
		}
		if accID == emptyValue {
			credPath := paths.CredentialsPath(projectRoot)
			if raw := authcred.ReadCredentialToken(credPath); raw != emptyValue {
				if authcred.IsSignedCredentialEnvelope(raw) {
					if verified, err := authcred.VerifyCredentialEnvelope(raw, projectRoot); err == nil && verified.AccountID != emptyValue {
						accID = verified.AccountID
					}
				} else if authcred.IsBareAccountToken(raw) {
					accID = raw
				}
			}
		}
		if accID == emptyValue {
			accID = pkgctx.SystemAccountID
		}
		if reason := accountHasWriteStar(ctx, accID, sp); reason != emptyValue {
			flaggedAccounts[accID] = reason
		}
	}

	// 2. Check persisted agent seat bindings (.zqk/state/agent_seats.json).
	if data, err := fileutil.ReadFile(agentSeatsStatePath(projectRoot)); err == nil {
		var state AgentSeatsState
		if json.Unmarshal(data, &state) == nil {
			for _, seat := range state.Seats {
				if reason := accountHasWriteStar(ctx, seat.AccountID, sp); reason != emptyValue {
					flaggedAccounts[seat.AccountID] = reason
				}
			}
		}
	}

	// 3. Check active agent_worker zqk_session objects in storage.
	if sp != nil {
		secCtx := pkgctx.NewSystemSecurityContext()
		if res, err := sp.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindZqkSession}); err == nil && res != nil {
			for _, sess := range res.Objects {
				if objects.GetString(sess, objects.FieldKeyStatus) != "active" {
					continue
				}
				isAgentSess := objects.GetString(sess, objects.FieldKeySessionType) == "agent_worker" ||
					objects.GetString(sess, objects.FieldKeyAgentID) != emptyValue ||
					objects.GetString(sess, objects.FieldKeyHostSessionID) != emptyValue
				if !isAgentSess {
					continue
				}
				accID := objects.GetString(sess, objects.FieldKeyAccountID)
				if reason := accountHasWriteStar(ctx, accID, sp); reason != emptyValue {
					flaggedAccounts[accID] = reason
				}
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
