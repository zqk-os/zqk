package agentprompt

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// Issue #3575: a seal check cut short by the idle watchdog must name the cancellation cause
// instead of reading as a seal mismatch, while real mismatches stay fail-closed.
func TestWrapSkillSealError_DistinguishesCancellation_GH3575(t *testing.T) {
	sealErr := errors.New("context canceled")
	watchdog := errors.New("idle watchdog: no output for 10s")

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(watchdog)
	interrupted := wrapSkillSealError(ctx, sealErr)
	if !errors.Is(interrupted, ErrSkillSealVerificationInterrupted) {
		t.Fatalf("cancelled verification must wrap ErrSkillSealVerificationInterrupted, got %v", interrupted)
	}
	if !errors.Is(interrupted, sealErr) {
		t.Fatalf("cancelled verification must keep the underlying error, got %v", interrupted)
	}
	for _, want := range []string{watchdog.Error(), "idle_shutdown_duration"} {
		if !strings.Contains(interrupted.Error(), want) {
			t.Errorf("interrupted error %q must mention %q", interrupted, want)
		}
	}

	mismatch := wrapSkillSealError(context.Background(), sealErr)
	if errors.Is(mismatch, ErrSkillSealVerificationInterrupted) {
		t.Fatalf("live-context failure must not be reported as interrupted: %v", mismatch)
	}
	if !strings.Contains(mismatch.Error(), "skill seal verification failed (fail-closed)") || !errors.Is(mismatch, sealErr) {
		t.Fatalf("seal mismatch must stay fail-closed and wrapped, got %v", mismatch)
	}
}

func TestSkillSealError_GH3575_ASTAuditorZeroHighMedium(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"builder.go", "task_envelope.go", "skill_seal_error.go", "skill_seal_error_test.go"} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", file, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
