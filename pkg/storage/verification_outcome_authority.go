package storage

import (
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// criteriaVerificationOutcomeStatuses are criteria lifecycle statuses that represent
// verification outcomes and must only be written with system security context (unless bypass env is set).
const criteriaStatusComplete = "complete"

// isCriteriaVerificationOutcomeStatus reports whether s is a verification-outcome status for criteria
// (after normalization). Accepts common casing variants before lifecycle normalization.
func isCriteriaVerificationOutcomeStatus(s string) bool {
	if s == "" {
		return false
	}
	ls := strings.ToLower(strings.TrimSpace(s))
	return ls == objects.ObjectStatusValidated || ls == criteriaStatusComplete
}

func allowVerificationOutcomeTestBypass(inTesting bool) bool {
	return inTesting && zqkenv.TestBypassAuth().Get() == "1"
}

// checkCriteriaVerificationOutcomeAuthority enforces that only the system account (or test bypass)
// may set criteria status to validated or complete.
func checkCriteriaVerificationOutcomeAuthority(kind string, secCtx *pkgctx.SecurityContext, newStatus string) error {
	return checkCriteriaVerificationOutcomeAuthorityWithTestMode(kind, secCtx, newStatus, testing.Testing())
}

func hasSystemVerificationAuthority(secCtx *pkgctx.SecurityContext, inTesting bool) bool {
	if secCtx != nil && (secCtx.AccountID == pkgctx.SystemAccountID || secCtx.AccountID == pkgctx.TestHarnessAccountID) {
		return true
	}
	return allowVerificationOutcomeTestBypass(inTesting)
}

func checkCriteriaVerificationOutcomeAuthorityWithTestMode(kind string, secCtx *pkgctx.SecurityContext, newStatus string, inTesting bool) error {
	if kind != objects.KindCriteria || !isCriteriaVerificationOutcomeStatus(newStatus) {
		return nil
	}
	if hasSystemVerificationAuthority(secCtx, inTesting) {
		return nil
	}

	return errfmt.Errorf(
		ConstMiscPermissionDeniedOnlySystemMaySetCriteria,
		strings.ToLower(strings.TrimSpace(newStatus)),
	)
}

// checkConvergenceSessionErrorStatusAuthority enforces that only the system account (or test bypass)
// may set convergence_session status to error (lifecycle marks this status as system-managed).
func checkConvergenceSessionErrorStatusAuthority(kind string, secCtx *pkgctx.SecurityContext, newStatus string) error {
	return checkConvergenceSessionErrorStatusAuthorityWithTestMode(kind, secCtx, newStatus, testing.Testing())
}

func checkConvergenceSessionErrorStatusAuthorityWithTestMode(kind string, secCtx *pkgctx.SecurityContext, newStatus string, inTesting bool) error {
	if kind != objects.KindConvergenceSession {
		return nil
	}
	ls := strings.ToLower(strings.TrimSpace(newStatus))
	if ls != objects.ObjectStatusError {
		return nil
	}
	if hasSystemVerificationAuthority(secCtx, inTesting) {
		return nil
	}

	return errfmt.Errorf(
		ConstMiscPermissionDeniedOnlySystemMaySetConverge,
		ls,
	)
}

// checkVerificationOutcomeAuthority runs criteria outcome checks and convergence_session system-status checks.
func checkVerificationOutcomeAuthority(kind string, secCtx *pkgctx.SecurityContext, newStatus string) error {
	if err := checkCriteriaVerificationOutcomeAuthority(kind, secCtx, newStatus); err != nil {
		return err
	}
	return checkConvergenceSessionErrorStatusAuthority(kind, secCtx, newStatus)
}
