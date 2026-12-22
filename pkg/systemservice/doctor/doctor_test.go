package doctor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/docman"
)

func allPassDeps() Deps {
	pass := func(name string) CheckFunc {
		return func(context.Context, string) Check {
			return Check{Name: name, Status: StatusPass, Detail: "ok"}
		}
	}
	return Deps{
		CheckDaemons:   pass(CheckDaemons),
		CheckMCP:       pass(CheckMCP),
		CheckSkills:    pass(CheckSkills),
		CheckAlignment: pass(CheckAlignment),
		CheckHygiene:   pass(CheckHygiene),
		CheckDisk:      pass(CheckDisk),
		CheckBroker:    pass(CheckBroker),
		CheckFeed:      pass(CheckFeed),
		CheckDocs:      pass(CheckDocs),
	}
}

func TestParseChecksAndEvaluateReport(t *testing.T) {
	t.Parallel()

	checks, err := ParseChecks(nil)
	require.NoError(t, err)
	assert.Equal(t, CanonicalChecks(), checks)

	filtered, err := ParseChecks([]string{"feed,broker", "daemons"})
	require.NoError(t, err)
	assert.Equal(t, []string{CheckDaemons, CheckBroker, CheckFeed}, filtered)

	_, err = ParseChecks([]string{"unknown_one"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown doctor check")

	_, err = ParseChecks([]string{" , "})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no valid doctor checks")

	root := t.TempDir()
	deps := allPassDeps()
	res, err := Run(context.Background(), RunOptions{ProjectRoot: root}, deps)
	require.NoError(t, err)
	require.NotNil(t, res.Report)
	assert.Equal(t, StatusPass, res.Report.OverallStatus)
	assert.Equal(t, 9, res.Report.Passed)
	assert.NoError(t, EvaluateExitError(res.Report, true, nil))

	table := FormatReportTable(res.Report)
	assert.Contains(t, table, "System Doctor Diagnostics (PASS)")
	assert.Contains(t, table, "Summary: 9 passed, 0 warned, 0 failed")
}

func TestBrokerProbeAndDocVerificationMapping(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Nil broker probe fails safely to StatusUnknown without panicking.
	unknownChk := CheckBrokerWithProbe(context.Background(), root, nil)
	assert.Equal(t, StatusUnknown, unknownChk.Status)
	assert.Contains(t, unknownChk.Detail, "not configured")

	// Absent socket passes gracefully.
	passAbsent := CheckBrokerWithProbe(context.Background(), root, func(context.Context, string) BrokerProbeResult {
		return BrokerProbeResult{SocketExists: false, GrantsDetail: "0 grants"}
	})
	assert.Equal(t, StatusPass, passAbsent.Status)

	// Failures fail with broker doctor remediation.
	failChk := EvaluateBrokerProbeResult(BrokerProbeResult{Failures: []string{"bad audit chain"}})
	assert.Equal(t, StatusFail, failChk.Status)
	assert.Contains(t, failChk.Remediation, "broker doctor")

	// Warnings warn with broker doctor remediation.
	warnChk := EvaluateBrokerProbeResult(BrokerProbeResult{SocketExists: true, Warnings: []string{"stale socket"}})
	assert.Equal(t, StatusWarn, warnChk.Status)
	assert.Contains(t, warnChk.Remediation, "broker doctor")

	// Doc verification mapping covers nil, zero, missing, drifted, and clean.
	assert.Equal(t, StatusPass, MapDocVerificationToCheck(nil).Status)
	assert.Equal(t, StatusPass, MapDocVerificationToCheck(&docman.VerificationResult{}).Status)
	assert.Equal(t, StatusFail, MapDocVerificationToCheck(&docman.VerificationResult{TotalChecked: 2, Missing: 1}).Status)
	assert.Equal(t, StatusWarn, MapDocVerificationToCheck(&docman.VerificationResult{TotalChecked: 2, Drifted: 1}).Status)
	assert.Equal(t, StatusPass, MapDocVerificationToCheck(&docman.VerificationResult{TotalChecked: 2}).Status)
}

func TestNegativeAdversarialBoundaries(t *testing.T) {
	t.Parallel()

	// Empty project root fails closed across Run, checks, and remediations.
	var nilCtx context.Context
	_, err := Run(context.Background(), RunOptions{ProjectRoot: ""}, allPassDeps())
	require.Error(t, err)

	for _, chk := range []Check{
		CheckDaemonsFunc(nilCtx, ""),
		CheckMCPFunc(nilCtx, ""),
		CheckSkillsFunc(nilCtx, ""),
		CheckAlignmentFunc(nilCtx, ""),
		CheckHygieneFunc(nilCtx, ""),
		CheckDiskFunc(nilCtx, ""),
		CheckBrokerWithProbe(nilCtx, "", nil),
		CheckFeedFunc(nilCtx, ""),
		CheckDocsFunc(nilCtx, ""),
	} {
		assert.Equal(t, StatusFail, chk.Status, "check %s must fail closed on empty root", chk.Name)
	}

	_, err = RemediateHygieneFunc(nilCtx, "")
	require.Error(t, err)
	_, err = RemediateMigrateAuditorKeyFunc(nilCtx, "")
	require.Error(t, err)
	_, err = RemediateAlignmentFunc(nilCtx, "")
	require.Error(t, err)
	_, err = RemediateDaemonsFunc(nilCtx, "")
	require.Error(t, err)
	_, err = RemediateDocsFunc(nilCtx, "")
	require.Error(t, err)

	// Nil report and unknown checks never panic or trigger automatic daemon remediation.
	applied, remErrs := ApplyRemediations(nilCtx, "", nil, Deps{})
	assert.Empty(t, applied)
	assert.Empty(t, remErrs)
	assert.Contains(t, FormatReportTable(nil), "UNKNOWN")
	require.Error(t, EvaluateExitError(nil, false, nil))

	remediated := false
	deps := allPassDeps()
	deps.RemediateDaemons = func(context.Context, string) (string, error) {
		remediated = true
		return "recycled", nil
	}
	report := &Report{
		ProjectRoot:   t.TempDir(),
		OverallStatus: StatusUnknown,
		Unknown:       1,
		Checks:        []Check{{Name: CheckDaemons, Status: StatusUnknown, Detail: "sandboxed"}},
	}
	applied, remErrs = ApplyRemediations(context.Background(), report.ProjectRoot, report, deps)
	assert.False(t, remediated)
	assert.Empty(t, applied)
	assert.Empty(t, remErrs)
	require.Error(t, EvaluateExitError(report, true, nil))
}
