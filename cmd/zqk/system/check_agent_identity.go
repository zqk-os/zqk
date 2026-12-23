package system

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const agentSeatWriteStarWarningObjID = "AGENT-SEAT-WRITE-STAR-WARNING"

type agentIdentityCheckCache struct {
	ctx              context.Context
	projectRoot      string
	sp               storage.ObjectStorageProvider
	seatsState       *AgentSeatsState
	seatsLoaded      bool
	writeStarByAcc   map[string]string
	provisionedCache map[string]string
}

func newAgentIdentityCheckCache(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) *agentIdentityCheckCache {
	return &agentIdentityCheckCache{
		ctx:              ctx,
		projectRoot:      projectRoot,
		sp:               sp,
		writeStarByAcc:   make(map[string]string),
		provisionedCache: make(map[string]string),
	}
}

func (c *agentIdentityCheckCache) getSeatsState() *AgentSeatsState {
	if c.seatsLoaded {
		return c.seatsState
	}
	c.seatsLoaded = true
	if state, err := loadAgentSeatsState(c.projectRoot); err == nil {
		c.seatsState = &state
	}
	return c.seatsState
}

func (c *agentIdentityCheckCache) writeStarReason(accountID string) string {
	trimmed := strings.TrimSpace(accountID)
	if trimmed == emptyValue {
		return emptyValue
	}
	if reason, cached := c.writeStarByAcc[trimmed]; cached {
		return reason
	}
	reason := accountHasWriteStar(c.ctx, trimmed, c.sp)
	c.writeStarByAcc[trimmed] = reason
	return reason
}

func (c *agentIdentityCheckCache) resolveProvisionedSeat(agentID string) string {
	wantedSlug := sanitizeSeatSlug(agentID)
	if cached, ok := c.provisionedCache[wantedSlug]; ok {
		return cached
	}
	state := c.getSeatsState()
	if state == nil || len(state.Seats) == 0 {
		c.provisionedCache[wantedSlug] = emptyValue
		return emptyValue
	}
	if wantedSlug != emptyValue {
		for _, seat := range state.Seats {
			accID := strings.TrimSpace(seat.AccountID)
			if accID == emptyValue || sanitizeSeatSlug(seat.SeatName) != wantedSlug {
				continue
			}
			if c.writeStarReason(accID) == emptyValue {
				c.provisionedCache[wantedSlug] = accID
				return accID
			}
			c.provisionedCache[wantedSlug] = emptyValue
			return emptyValue
		}
	}
	for _, seat := range state.Seats {
		accID := strings.TrimSpace(seat.AccountID)
		if accID == emptyValue {
			continue
		}
		if c.writeStarReason(accID) == emptyValue {
			c.provisionedCache[wantedSlug] = accID
			return accID
		}
	}
	c.provisionedCache[wantedSlug] = emptyValue
	return emptyValue
}

func isActiveAgentSession(sess map[string]any) bool {
	if objects.GetString(sess, objects.FieldKeyStatus) != "active" {
		return false
	}
	return objects.GetString(sess, objects.FieldKeySessionType) == "agent_worker" ||
		objects.GetString(sess, objects.FieldKeyAgentID) != emptyValue ||
		objects.GetString(sess, objects.FieldKeyHostSessionID) != emptyValue
}

func resolveActiveAgentAccountIDWithCache(cache *agentIdentityCheckCache) string {
	if accID := strings.TrimSpace(zqkenv.AccountID().Get()); accID != emptyValue {
		return accID
	}
	if seatAcc := cache.resolveProvisionedSeat(zqkenv.AgentID().Get()); seatAcc != emptyValue {
		return seatAcc
	}
	if sec := pkgctx.GetSecurityContext(cache.ctx); sec != nil && sec.AccountID != emptyValue {
		return sec.AccountID
	}
	credPath := paths.CredentialsPath(cache.projectRoot)
	if raw := authcred.ReadCredentialToken(credPath); raw != emptyValue {
		if authcred.IsSignedCredentialEnvelope(raw) {
			if verified, err := authcred.VerifyCredentialEnvelope(raw, cache.projectRoot); err == nil && verified.AccountID != emptyValue {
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
	results, err := checkAgentHostWriteStarAccountsWithContext(ctx, projectRoot, sp)
	if err != nil {
		return nil
	}
	return results
}

func checkAgentHostWriteStarAccountsWithContext(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) ([]CheckResult, error) {
	if projectRoot == emptyValue {
		return nil, nil
	}
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cache := newAgentIdentityCheckCache(ctx, projectRoot, sp)
	flaggedAccounts := make(map[string]string)

	isAgentEnv := strings.TrimSpace(zqkenv.AgentID().Get()) != emptyValue ||
		zqkenv.ResolveHostSessionID() != emptyValue ||
		strings.TrimSpace(zqkenv.ParentSessionID().Get()) != emptyValue
	if isAgentEnv {
		accID := resolveActiveAgentAccountIDWithCache(cache)
		if reason := cache.writeStarReason(accID); reason != emptyValue {
			flaggedAccounts[accID] = reason
		}
	}

	if state := cache.getSeatsState(); state != nil {
		for _, seat := range state.Seats {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if reason := cache.writeStarReason(seat.AccountID); reason != emptyValue {
				flaggedAccounts[seat.AccountID] = reason
			}
		}
	}

	if err := checkActiveSessionsWriteStarAccounts(ctx, cache, sp, flaggedAccounts); err != nil {
		return nil, err
	}

	return formatAgentSeatWriteStarWarnings(projectRoot, flaggedAccounts), nil
}

func checkActiveSessionsWriteStarAccounts(ctx context.Context, cache *agentIdentityCheckCache, sp storage.ObjectStorageProvider, flaggedAccounts map[string]string) error {
	if sp == nil {
		return nil
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	res, err := sp.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindZqkSession})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if res == nil {
		return nil
	}
	for _, sess := range res.Objects {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !isActiveAgentSession(sess) {
			continue
		}
		sessID := objects.GetString(sess, objects.FieldKeyID)
		if sessID != emptyValue {
			if fresh, rerr := sp.Read(ctx, secCtx, sessID); rerr == nil && fresh != nil {
				sess = fresh
			} else if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if !isActiveAgentSession(sess) {
			continue
		}
		accID := objects.GetString(sess, objects.FieldKeyAccountID)
		reason := cache.writeStarReason(accID)
		if reason == emptyValue {
			continue
		}
		seatAgentID := objects.GetString(sess, objects.FieldKeyAgentID)
		if provisioned := cache.resolveProvisionedSeat(seatAgentID); provisioned != emptyValue {
			continue
		}
		flaggedAccounts[accID] = reason
	}
	return nil
}

func formatAgentSeatWriteStarWarnings(projectRoot string, flaggedAccounts map[string]string) []CheckResult {
	if len(flaggedAccounts) == 0 {
		return nil
	}
	results := make([]CheckResult, 0, len(flaggedAccounts))
	fixCmd := paths.CLIUsage("system agent-onboard")
	statePath := agentSeatsStatePath(projectRoot)
	for accID, reason := range flaggedAccounts {
		results = append(results, CheckResult{
			ObjectID:   agentSeatWriteStarWarningObjID,
			ObjectKind: "system",
			FilePath:   statePath,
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

// appendAgentIdentityCheckResultsWithContext appends agent seat write:* warnings to system check results.
func appendAgentIdentityCheckResultsWithContext(ctx context.Context, cmd *cobra.Command, projectRoot string, results []CheckResult) ([]CheckResult, error) {
	var sp storage.ObjectStorageProvider
	if cmd != nil {
		if ctx == nil {
			ctx = cmd.Context()
		}
		if rawSP := cli.GetStorageProvider(ctx); rawSP != nil {
			sp, _ = rawSP.(storage.ObjectStorageProvider)
		}
	}
	warnings, err := checkAgentHostWriteStarAccountsWithContext(ctx, projectRoot, sp)
	if err != nil {
		return nil, err
	}
	if len(warnings) == 0 {
		return results, nil
	}
	return append(results, warnings...), nil
}
