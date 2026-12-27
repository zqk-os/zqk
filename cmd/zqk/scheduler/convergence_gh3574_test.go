package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

const gh3574SessionID = "CVS-GH3574-PROMO-1"

// runGH3574ConvergenceSub runs one `zqk convergence <sub>` invocation against root and returns its output.
func runGH3574ConvergenceSub(t *testing.T, root, sub string, args ...string) (string, error) {
	t.Helper()
	found, _, findErr := NewSchedulerConvergenceCmd().Find([]string{sub})
	require.NoError(t, findErr)
	if found.Flags().Lookup("format") == nil {
		found.Flags().String("format", "table", "")
	}
	var buf bytes.Buffer
	found.SetOut(&buf)
	found.SetErr(&buf)
	found.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cli.SetContext(found, cli.ContextForProjectRoot(root))
	require.NoError(t, found.Flags().Parse(args))
	err := runTestFailuresConvergenceWithArgs(cli.ContextForProjectRoot(root), found, found.Flags().Args())
	return buf.String(), err
}

// appendGH3574TestRunLine appends the health line shape `zqk test run <tcID>` records.
func appendGH3574TestRunLine(root, tcID, outcome string) {
	cmdStr := "zqk test run " + tcID
	event := schedpkg.JobLogEventCompleted
	if outcome != "pass" {
		event = schedpkg.JobLogEventFailed
	}
	entry := schedpkg.BuildTestBundleHealthEntry(tcID, event, outcome, 0, schedpkg.FingerprintBundleCommand(cmdStr), []string{cmdStr}, "", "", nil)
	entry["source"] = "zqk_test_run"
	schedpkg.AppendTestBundleHealthEvent(root, tcID, entry)
}

// TestConvergencePromotionReadiness_FailsClosedUntilHealthIsGreen_GH3574 reproduces GH-3574: promotion-readiness
// exited 0 when no health lines existed (and when bundles were failing); measure's message named only
// `zqk test run`, which did not record health lines.
func TestConvergencePromotionReadiness_FailsClosedUntilHealthIsGreen_GH3574(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)
	require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
		objects.FieldKeyID:              gh3574SessionID,
		objects.FieldKeyKind:            objects.KindConvergenceSession,
		objects.FieldKeyTitle:           "GH-3574 promotion readiness session",
		objects.FieldKeyDescription:     "Promotion readiness must fail closed until bundle health is green.",
		objects.FieldKeyStatus:          "active",
		objects.FieldKeyCurrentPhase:    "c5_verify",
		objects.FieldKeyHypothesis:      "Health lines from zqk test run drive readiness",
		objects.FieldKeyDesiredEndState: "Promotion readiness exits 0 only when green",
		"outcome_character":             "expected",
	}))

	out, err := runGH3574ConvergenceSub(t, proj.Root, "measure", "--session-id", gh3574SessionID)
	require.NoError(t, err, "measure stays informational when no health file exists")
	assert.Contains(t, out, "zqk test run <TEST_CASE_ID>")
	assert.Contains(t, out, "zqk scheduler start", "missing-health message must name scheduler test-bundle jobs")

	out, err = runGH3574ConvergenceSub(t, proj.Root, "promotion-readiness", gh3574SessionID)
	require.Error(t, err, "promotion-readiness must exit non-zero without health lines (out: %s)", out)
	assert.True(t, errors.Is(err, ErrConvergencePromotionNotReady), "want typed ErrConvergencePromotionNotReady, got %v", err)

	appendGH3574TestRunLine(proj.Root, "TST-GH3574-A", "test_fail")
	_, err = runGH3574ConvergenceSub(t, proj.Root, "promotion-readiness", gh3574SessionID)
	require.Error(t, err, "promotion-readiness must exit non-zero while a fingerprint is failing")
	assert.True(t, errors.Is(err, ErrConvergencePromotionNotReady))
	assert.Contains(t, err.Error(), "latest outcome fail")

	appendGH3574TestRunLine(proj.Root, "TST-GH3574-A", "pass")
	out, err = runGH3574ConvergenceSub(t, proj.Root, "promotion-readiness", gh3574SessionID)
	require.NoError(t, err, "promotion-readiness must exit 0 once health is green (out: %s)", out)
	assert.Contains(t, out, "Ready for session completion (bundle-health gates only): true")

	_, err = runGH3574ConvergenceSub(t, proj.Root, "measure", "--format", "json", "--session-id", gh3574SessionID, "--persist-session")
	require.NoError(t, err)
	obj, err := sp.Read(context.Background(), sec, gh3574SessionID)
	require.NoError(t, err)
	after, ok := obj["after_state_snapshot"].(map[string]any)
	require.True(t, ok, "after_state_snapshot not persisted: %#v", obj["after_state_snapshot"])
	assert.Equal(t, "2", fmt.Sprint(after["lines_in_window"]), "persist must store the test-run health lines")
}

func TestConvergencePromotionReadiness_MeasureSubcommandNeverGated_GH3574(t *testing.T) {
	assert.NoError(t, promotionReadinessGate(&cobra.Command{Use: "measure"}, &convergenceMeasureResult{healthMissing: true}))
	assert.NoError(t, promotionReadinessGate(&cobra.Command{Use: "promotion-readiness"}, nil), "nil result means non-health surface")
	err := promotionReadinessGate(&cobra.Command{Use: "promotion-readiness [SESSION_ID]"}, &convergenceMeasureResult{
		snap: &schedpkg.TestBundleConvergenceSnapshot{DeltaAssessment: "unknown"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delta_assessment=unknown")
}

func TestConvergenceGH3574TouchedFiles_ASTAuditorZeroViolations(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"test_failures_convergence.go", "test_failures.go", "convergence_gh3574_test.go"} {
		violations, err := auditor.AuditFile(file)
		require.NoError(t, err, "AuditFile(%s)", file)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
