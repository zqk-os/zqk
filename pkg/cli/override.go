package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	goroutinelabels "github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"golang.org/x/term"
)

// OverrideStorage defines the minimal interface needed to create process debt objects.
type OverrideStorage interface {
	Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
}

// OverrideConfirmationPhrase is the exact text a human must type on a TTY to proceed.
const OverrideConfirmationPhrase = "I acknowledge this bypass introduces process debt"

// EnforceOverrideFriction validates reason-code length, prompts for interactive confirmation,
// blocks in CI unless configured, blocks non-TTY (agent/pipe) callers, and records process debt.
//
// Order: CheckOverrideFrictionPreconditions (tray → CI → reason length → non-TTY deny)
// → TTY phrase → record TDE.
// Product surface stays brand-agnostic: no studio policy/object IDs in errors or help.
func EnforceOverrideFriction(
	cmd *cobra.Command,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	store OverrideStorage,
	targetID string,
	targetKind string,
	reasonCode string,
) error {
	if err := checkOverrideGates(reasonCode); err != nil {
		return err
	}
	errOut := overrideErrOut(cmd)
	if stdinIsTerminal() {
		if err := confirmOverridePhrase(errOut); err != nil {
			return err
		}
		description := fmt.Sprintf("Manual status override bypassed state machine. Target: %s (%s). Reason: %s", targetID, targetKind, reasonCode)
		return recordConfirmedOverrideDebt(ctx, secCtx, store, errOut, targetID, targetKind, reasonCode, description)
	}
	projectRoot := resolveOverrideProjectRoot("", store)
	req := OverrideRequest{
		TargetID:    targetID,
		TargetKind:  targetKind,
		Guard:       "manual status update guard",
		Fields:      []string{objects.FieldKeyStatus},
		Lifecycle:   true,
		ReasonCode:  reasonCode,
		ProjectRoot: projectRoot,
	}
	auth, err := resolveNonInteractiveOverrideAuthority(ctx, secCtx, projectRoot, true)
	if err != nil {
		return err
	}
	if auth != nil {
		return applyAuthorizedNonInteractiveOverride(ctx, secCtx, store, errOut, projectRoot, req, auth)
	}
	return errors.New(nonTTYOverrideRefusal(OverrideRequest{Lifecycle: true}))
}

func overrideErrOut(cmd *cobra.Command) io.Writer {
	if cmd != nil {
		return cmd.ErrOrStderr()
	}
	return os.Stderr
}

// confirmOverridePhrase requires the human at the TTY to type OverrideConfirmationPhrase.
func confirmOverridePhrase(errOut io.Writer) error {
	fmt.Fprintln(errOut, color.YellowString(strutil.GlyphWarning+"  WARNING: Bypassing lifecycle validation will introduce technical debt and requires manual remediation."))
	fmt.Fprintln(errOut, color.YellowString("To proceed, you must type the following confirmation phrase exactly:"))
	fmt.Fprintf(errOut, "  %q\n\n", OverrideConfirmationPhrase)
	fmt.Fprintf(errOut, "Type the phrase: ")

	// Cursor/IDE parent is not zqk; TimeoutHook
	// idle watchdog (~10s default) cancels OperationContext while the human types the phrase.
	stopPulse := pulseMeaningfulActivityWhileWaiting()
	reader := bufio.NewReader(os.Stdin)
	input, err := reader.ReadString('\n')
	stopPulse()
	process.TouchMeaningfulActivity()
	if err != nil {
		return fmt.Errorf("failed to read confirmation input: %w", err)
	}
	if strings.TrimSpace(input) != OverrideConfirmationPhrase {
		return fmt.Errorf("override aborted: confirmation phrase did not match exactly")
	}
	fmt.Fprintln(errOut, color.GreenString(strutil.GlyphSuccess+" Confirmation accepted."))
	return nil
}

// recordConfirmedOverrideDebt records process debt for an override that is allowed to
// proceed. A storage failure only warns: the confirmed override still applies.
func recordConfirmedOverrideDebt(ctx context.Context, secCtx *pkgctx.SecurityContext, store OverrideStorage, errOut io.Writer, targetID, targetKind, reasonCode, description string) error {
	title := fmt.Sprintf("Snap-remedy on %s (Reason: %s)", targetID, reasonCode)
	return recordConfirmedOverrideDebtWithTitle(ctx, secCtx, store, errOut, title, targetID, targetKind, description)
}

func recordConfirmedOverrideDebtWithTitle(ctx context.Context, secCtx *pkgctx.SecurityContext, store OverrideStorage, errOut io.Writer, title, targetID, targetKind, description string) error {
	if store == nil {
		return errOverrideStorageNil
	}
	debtID, err := recordOverrideDebt(ctx, secCtx, store, overrideDebtObject(title, description, targetID, targetKind))
	if err != nil {
		fmt.Fprintln(errOut, color.RedString(fmt.Sprintf(strutil.GlyphWarning+" WARNING: Failed to record technical debt in storage: %v", err)))
		return nil
	}
	fmt.Fprintln(errOut, color.YellowString(fmt.Sprintf(strutil.GlyphWarning+" WARNING: Manual status override detected. Process debt recorded: %s", debtID)))
	return nil
}

var errOverrideStorageNil = errors.New("override storage is nil: cannot record process debt")

func overrideDebtObject(title, description, targetID, targetKind string) map[string]any {
	debtObj := map[string]any{
		objects.FieldKeyKind:                 objects.KindTechnicalDebt,
		objects.FieldKeyTitle:                title,
		objects.FieldKeyStatus:               objects.ObjectStatusIdentified,
		objects.FieldKeyDebtType:             "process",
		objects.FieldKeyImpactAssessment:     "high",
		objects.FieldKeyTargetResolutionDate: time.Now().AddDate(0, 0, 30).Format("2006-01-02"),
		objects.FieldKeyDescription:          description,
	}
	if targetKind == objects.KindBacklogItem {
		debtObj[objects.FieldKeyBacklogRef] = targetID
	}
	return debtObj
}

// recordOverrideDebt creates debtObj and returns the ID storage assigned to it.
func recordOverrideDebt(ctx context.Context, secCtx *pkgctx.SecurityContext, store OverrideStorage, debtObj map[string]any) (string, error) {
	if store == nil {
		return "", errOverrideStorageNil
	}
	// Debt create must not inherit a deadline already spent waiting on stdin.
	createBase := ctx
	if createBase == nil {
		createBase = context.Background()
	} else if createBase.Err() != nil {
		createBase = context.WithoutCancel(createBase)
	}
	// Do not arm lifecycle break_glass here. technical_debt is a critical kind;
	// storage refuses IsLifecycleBreakGlass ∧ critical ∧ !AllowCoreObjectDelete with a
	// misleading "break_glass requires --reason-code" error (KMP DECIDE). Status
	// identified is the preliminary origin (draft plane) — no lifecycle bypass needed.
	// TRACK: follow-up in kernel backlog
	createCtx := pkgctx.WithCacheUpdate(createBase, "", objects.KindTechnicalDebt, "")
	if err := store.Create(createCtx, secCtx, debtObj); err != nil {
		return "", err
	}
	return objects.GetString(debtObj, objects.FieldKeyID), nil
}

// CheckOverrideFrictionPreconditions returns the refusal EnforceOverrideFriction would
// raise before its confirmation prompt (tray, CI, reason quality, non-TTY). It never
// prompts and never records process debt, so --dry-run can preview an override.
func CheckOverrideFrictionPreconditions(reasonCode string) error {
	if err := checkOverrideGates(reasonCode); err != nil {
		return err
	}
	// 3. Non-TTY hard deny (agents / pipes).
	if !stdinIsTerminal() {
		return errors.New(nonTTYOverrideRefusal(OverrideRequest{Lifecycle: true}))
	}
	return nil
}

// checkOverrideGates refuses an override from the tray, from CI, or with a reason that
// is too short to review. These refusals never record process debt.
func checkOverrideGates(reasonCode string) error {
	// 0. Indirect execution guard (tray)
	if zqkenv.ExecSource().Get() == "tray" {
		return fmt.Errorf("manual break-glass --override is completely blocked when invoked via indirect runners (Tray). Execute directly in an authenticated shell")
	}

	// 1. CI Block check
	if zqkenv.EnvCI().Get() != emptyValue {
		return fmt.Errorf("manual overrides are completely blocked in CI environments")
	}

	// 2. Justification length & word count check
	trimmed := strings.TrimSpace(reasonCode)
	words := strings.Fields(trimmed)
	if len(trimmed) < 30 || len(words) < 5 {
		return fmt.Errorf("--reason-code must be a descriptive justification of at least 30 characters (minimum 5 words) explaining why this bypass is necessary. Provided: %q (len=%d, words=%d)", reasonCode, len(trimmed), len(words))
	}
	return nil
}

func stdinIsTerminal() bool {
	stdinFd := int(os.Stdin.Fd()) //nolint:gosec // G115: standard input file descriptor fits int for term.IsTerminal
	return term.IsTerminal(stdinFd)
}

// pulseMeaningfulActivityWhileWaiting keeps the CLI idle watchdog from canceling while
// EnforceOverrideFriction blocks on interactive confirmation. Returns a stop func.
func pulseMeaningfulActivityWhileWaiting() (stop func()) {
	process.TouchMeaningfulActivity()
	done := make(chan struct{})
	var once sync.Once
	goroutinelabels.NewGoroutine("override_idle_pulse", "touch meaningful activity during TTY override confirmation").
		StartSimple(func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					process.TouchMeaningfulActivity()
				}
			}
		})
	return func() {
		once.Do(func() {
			close(done)
		})
	}
}
