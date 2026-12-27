package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// OverrideRequest names the guarded change an --override asks to bypass.
type OverrideRequest struct {
	TargetID   string
	TargetKind string
	// Guard is the human-readable name of the refusing guard, e.g. "manual status update guard".
	Guard  string
	Fields []string
	// Lifecycle is true when the guarded fields belong to the lifecycle state machine.
	Lifecycle  bool
	ReasonCode string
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
// Without a TTY the override is never allowed: a technical_debt naming the object, fields,
// guard, and reason is recorded so the block is reviewed, its ID is printed, and an
// *OverrideBlockedError is returned.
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
	debtID, err := recordOverrideDebt(ctx, secCtx, store, blockedOverrideDebtObject(req))
	if err == nil {
		fmt.Fprintln(errOut, color.YellowString(fmt.Sprintf(strutil.GlyphWarning+" Blocked --override recorded as technical debt: %s", debtID)))
	}
	return &OverrideBlockedError{Request: req, DebtID: debtID, RecordErr: err}
}

// PreviewGuardOverride returns the refusal EnforceGuardOverride would raise without
// prompting or recording anything, so --dry-run can preview an override.
func PreviewGuardOverride(req OverrideRequest) error {
	if err := checkOverrideGates(req.ReasonCode); err != nil {
		return err
	}
	if stdinIsTerminal() {
		return nil
	}
	return fmt.Errorf("%s. Without --dry-run this records a technical_debt for review and still refuses; no technical debt was recorded and nothing was applied", nonTTYOverrideRefusal(req))
}

func nonTTYOverrideRefusal(req OverrideRequest) string {
	fields := strings.Join(req.Fields, ", ")
	if req.Lifecycle {
		scope := ""
		if fields != "" {
			scope = fmt.Sprintf(" for field(s) [%s]", fields)
		}
		return fmt.Sprintf("lifecycle --override is blocked without an interactive TTY%s; use %s object promote/demote. Automated callers must not bypass the state machine", scope, brand.ExecutableName())
	}
	return fmt.Sprintf("--override of the %s on field(s) [%s] is blocked without an interactive TTY. Automated callers cannot bypass guards", req.Guard, fields)
}

func blockedOverrideDebtObject(req OverrideRequest) map[string]any {
	fields := strings.Join(req.Fields, ", ")
	title := fmt.Sprintf("Blocked --override on %s [%s] by %s (Reason: %s)", req.TargetID, fields, req.Guard, req.ReasonCode)
	description := fmt.Sprintf("A non-interactive --override of the %s on field(s) [%s] was refused and the change was not applied. Target: %s (%s). Reason: %s. Review whether the guard should allow this change, or apply it through the supported command or an interactive --override.",
		req.Guard, fields, req.TargetID, req.TargetKind, req.ReasonCode)
	return overrideDebtObject(title, description, req.TargetID, req.TargetKind)
}
