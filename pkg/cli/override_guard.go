package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// NonInteractiveOverrideHooks decouples pkg/cli from pkg/guard to avoid test import cycles.
type NonInteractiveOverrideHooks struct {
	AuthorizeDelegation func(projectRoot, actorID string, personas []string, lifecycle bool, now time.Time) (grantID string, err error)
	AppendAuditEntry    func(projectRoot, eventType, actor string, payload map[string]any) error
}

var (
	nonInteractiveOverrideHooksMu sync.RWMutex
	nonInteractiveOverrideHooks   NonInteractiveOverrideHooks
)

// RegisterNonInteractiveOverrideHooks registers the delegation-grant and audit-journal hooks used by EnforceGuardOverride.
func RegisterNonInteractiveOverrideHooks(hooks NonInteractiveOverrideHooks) {
	nonInteractiveOverrideHooksMu.Lock()
	defer nonInteractiveOverrideHooksMu.Unlock()
	nonInteractiveOverrideHooks = hooks
}

func currentNonInteractiveOverrideHooks() NonInteractiveOverrideHooks {
	nonInteractiveOverrideHooksMu.RLock()
	defer nonInteractiveOverrideHooksMu.RUnlock()
	return nonInteractiveOverrideHooks
}

const (
	overridePolicyKey        = "cli.allow_non_interactive_override"
	overrideAuditEventType   = "guard_override"
	overrideAuthMethodGrant  = "delegation_grant"
	overrideAuthMethodPolicy = "project_policy"
)

// OverrideRequest names the guarded change an --override asks to bypass.
type OverrideRequest struct {
	TargetID   string
	TargetKind string
	// Guard is the human-readable name of the refusing guard, e.g. "manual status update guard".
	Guard  string
	Fields []string
	// Lifecycle is true when the guarded fields belong to the lifecycle state machine.
	Lifecycle   bool
	ReasonCode  string
	ProjectRoot string
}

type nonInteractiveOverrideAuthority struct {
	Method  string
	Seat    string
	Persona string
	GrantID string
	Policy  string
}

func (a *nonInteractiveOverrideAuthority) authorityLabel() string {
	if a.Method == overrideAuthMethodGrant {
		return fmt.Sprintf("delegation grant %s", a.GrantID)
	}
	return fmt.Sprintf("project policy %s", a.Policy)
}

// OverrideBlockedError reports a non-interactive --override that was refused. The guarded
// change was not applied; DebtID names the technical_debt recorded for review, or is
// empty when RecordErr explains why none could be recorded.
type OverrideBlockedError struct {
	Request   OverrideRequest
	DebtID    string
	RecordErr error
}

func (e *OverrideBlockedError) Error() string {
	refusal := nonTTYOverrideRefusal(e.Request)
	if e.DebtID != "" {
		return fmt.Sprintf("%s. Recorded technical debt %s for review; the change to %s was not applied", refusal, e.DebtID, e.Request.TargetID)
	}
	return fmt.Sprintf("%s. Recording technical debt failed: %v; the change to %s was not applied", refusal, e.RecordErr, e.Request.TargetID)
}

func (e *OverrideBlockedError) Unwrap() error { return e.RecordErr }

// EnforceGuardOverride applies --override friction for a named guard. On a TTY the human
// types the confirmation phrase, process debt is recorded, and the override is allowed.
// Without a TTY, the override is allowed only when the seat holds a valid delegation grant
// covering overrides or when project policy explicitly enables non-interactive overrides;
// in that case both an applied-override technical_debt and an audit journal entry are written.
// Otherwise a blocked-attempt technical_debt is recorded and *OverrideBlockedError is returned.
func EnforceGuardOverride(cmd *cobra.Command, ctx context.Context, secCtx *pkgctx.SecurityContext, store OverrideStorage, req OverrideRequest) error {
	if err := checkOverrideGates(req.ReasonCode); err != nil {
		return err
	}
	errOut := overrideErrOut(cmd)
	if stdinIsTerminal() {
		if err := confirmOverridePhrase(errOut); err != nil {
			return err
		}
		description := fmt.Sprintf("Manual --override of the %s on field(s) [%s] was applied after interactive confirmation. Target: %s (%s). Reason: %s",
			req.Guard, strings.Join(req.Fields, ", "), req.TargetID, req.TargetKind, req.ReasonCode)
		return recordConfirmedOverrideDebt(ctx, secCtx, store, errOut, req.TargetID, req.TargetKind, req.ReasonCode, description)
	}
	projectRoot := resolveOverrideProjectRoot(req.ProjectRoot, store)
	auth, err := resolveNonInteractiveOverrideAuthority(ctx, secCtx, projectRoot, req.Lifecycle)
	if err != nil {
		return err
	}
	if auth != nil {
		return applyAuthorizedNonInteractiveOverride(ctx, secCtx, store, errOut, projectRoot, req, auth)
	}
	debtID, err := recordOverrideDebt(ctx, secCtx, store, blockedOverrideDebtObject(req))
	if err == nil {
		fmt.Fprintln(errOut, color.YellowString(fmt.Sprintf(strutil.GlyphWarning+" Blocked --override recorded as technical debt: %s", debtID)))
	}
	return &OverrideBlockedError{Request: req, DebtID: debtID, RecordErr: err}
}

// PreviewGuardOverride returns the refusal EnforceGuardOverride would raise without
// prompting or recording anything, so --dry-run can preview an override.
func PreviewGuardOverride(req OverrideRequest) error {
	return PreviewGuardOverrideWithContext(context.Background(), nil, req.ProjectRoot, req)
}

// PreviewGuardOverrideWithContext previews EnforceGuardOverride with caller identity
// and projectRoot so authorized non-interactive seats pass --dry-run without recording anything.
func PreviewGuardOverrideWithContext(ctx context.Context, secCtx *pkgctx.SecurityContext, projectRoot string, req OverrideRequest) error {
	if err := checkOverrideGates(req.ReasonCode); err != nil {
		return err
	}
	if stdinIsTerminal() {
		return nil
	}
	auth, err := resolveNonInteractiveOverrideAuthority(ctx, secCtx, projectRoot, req.Lifecycle)
	if err != nil {
		return err
	}
	if auth != nil {
		return nil
	}
	return fmt.Errorf("%s. Without --dry-run this records a technical_debt for review and still refuses; no technical debt was recorded and nothing was applied", nonTTYOverrideRefusal(req))
}

func resolveOverrideProjectRoot(reqProjectRoot string, store OverrideStorage) string {
	if root := strings.TrimSpace(reqProjectRoot); root != "" {
		return root
	}
	if store != nil {
		if rootProvider, ok := store.(interface{ GetProjectRoot() string }); ok {
			return strings.TrimSpace(rootProvider.GetProjectRoot())
		}
	}
	return ""
}

func resolveNonInteractiveOverrideAuthority(ctx context.Context, secCtx *pkgctx.SecurityContext, projectRoot string, lifecycle bool) (*nonInteractiveOverrideAuthority, error) {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return nil, nil
	}
	idRec := pkgctx.BuildIdentityRecord(ctx, secCtx)
	var personas []string
	if idRec.PersonaID != "" {
		personas = []string{idRec.PersonaID}
	}
	seat := effectiveOverrideSeat(idRec.AgentID, idRec.AccountID)

	hooks := currentNonInteractiveOverrideHooks()
	var grantID string
	var err error
	if hooks.AuthorizeDelegation != nil {
		grantID, err = hooks.AuthorizeDelegation(root, idRec.AgentID, personas, lifecycle, time.Now().UTC())
		if err != nil {
			return nil, err
		}
		if grantID == "" && idRec.AccountID != "" && idRec.AccountID != idRec.AgentID &&
			!pkgctx.IsSystemAccount(idRec.AccountID) && idRec.AccountID != pkgctx.GuestAccountID {
			grantID, err = hooks.AuthorizeDelegation(root, idRec.AccountID, personas, lifecycle, time.Now().UTC())
			if err != nil {
				return nil, err
			}
		}
	}
	if grantID != "" {
		return &nonInteractiveOverrideAuthority{
			Method:  overrideAuthMethodGrant,
			Seat:    seat,
			Persona: idRec.PersonaID,
			GrantID: grantID,
		}, nil
	}
	if config.CLINonInteractiveOverrideAllowed(root) {
		return &nonInteractiveOverrideAuthority{
			Method:  overrideAuthMethodPolicy,
			Seat:    seat,
			Persona: idRec.PersonaID,
			Policy:  overridePolicyKey,
		}, nil
	}
	return nil, nil
}

func effectiveOverrideSeat(agentID, accountID string) string {
	if s := strings.TrimSpace(agentID); s != "" {
		return s
	}
	if a := strings.TrimSpace(accountID); a != "" {
		return a
	}
	return pkgctx.SystemAccountID
}

func applyAuthorizedNonInteractiveOverride(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	store OverrideStorage,
	errOut io.Writer,
	projectRoot string,
	req OverrideRequest,
	auth *nonInteractiveOverrideAuthority,
) error {
	fields := strings.Join(req.Fields, ", ")
	title := fmt.Sprintf("Non-interactive --override on %s [%s] applied by %s (Reason: %s)", req.TargetID, fields, auth.Seat, req.ReasonCode)
	description := fmt.Sprintf("Non-interactive --override of the %s on field(s) [%s] was applied under %s. Target: %s (%s). Seat: %s. Reason: %s",
		req.Guard, fields, auth.authorityLabel(), req.TargetID, req.TargetKind, auth.Seat, req.ReasonCode)
	if err := recordConfirmedOverrideDebtWithTitle(ctx, secCtx, store, errOut, title, req.TargetID, req.TargetKind, description); err != nil {
		return err
	}
	payload := map[string]any{
		"target_id":       req.TargetID,
		"target_kind":     req.TargetKind,
		"guard":           req.Guard,
		"fields":          req.Fields,
		"lifecycle":       req.Lifecycle,
		"reason_code":     req.ReasonCode,
		"seat":            auth.Seat,
		"authority":       auth.Method,
		"non_interactive": true,
	}
	if auth.Persona != "" {
		payload["persona"] = auth.Persona
	}
	if auth.GrantID != "" {
		payload["grant_id"] = auth.GrantID
	}
	if auth.Policy != "" {
		payload["policy"] = auth.Policy
	}
	if hooks := currentNonInteractiveOverrideHooks(); hooks.AppendAuditEntry != nil {
		if err := hooks.AppendAuditEntry(projectRoot, overrideAuditEventType, auth.Seat, payload); err != nil {
			return fmt.Errorf("record override audit event: %w", err)
		}
	}
	return nil
}

func nonTTYOverrideRefusal(req OverrideRequest) string {
	fields := strings.Join(req.Fields, ", ")
	exe := brand.ExecutableName()
	if req.Lifecycle {
		scope := ""
		if fields != "" {
			scope = fmt.Sprintf(" for field(s) [%s]", fields)
		}
		return fmt.Sprintf("lifecycle --override is blocked without an interactive TTY%s; use %s object promote/demote, or obtain an operator-signed delegation grant (e.g. %s grant delegation issue --class lifecycle:override) or enable %s in project policy", scope, exe, exe, overridePolicyKey)
	}
	return fmt.Sprintf("--override of the %s on field(s) [%s] is blocked without an interactive TTY; obtain an operator-signed delegation grant (e.g. %s grant delegation issue --class object:override) or enable %s in project policy", req.Guard, fields, exe, overridePolicyKey)
}

func blockedOverrideDebtObject(req OverrideRequest) map[string]any {
	fields := strings.Join(req.Fields, ", ")
	title := fmt.Sprintf("Blocked --override on %s [%s] by %s (Reason: %s)", req.TargetID, fields, req.Guard, req.ReasonCode)
	description := fmt.Sprintf("A non-interactive --override of the %s on field(s) [%s] was refused and the change was not applied. Target: %s (%s). Reason: %s. Review whether the guard should allow this change, or apply it through the supported command or an interactive --override.",
		req.Guard, fields, req.TargetID, req.TargetKind, req.ReasonCode)
	return overrideDebtObject(title, description, req.TargetID, req.TargetKind)
}
