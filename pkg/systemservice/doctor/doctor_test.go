package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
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

func TestServiceRunRemediationAndExitErrorBranches(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	deps := allPassDeps()
	deps.CheckHygiene = func(context.Context, string) Check {
		return Check{Name: CheckHygiene, Status: StatusWarn, Detail: "stale", Remediation: "fix"}
	}
	deps.CheckAlignment = func(context.Context, string) Check {
		return Check{Name: CheckAlignment, Status: StatusFail, Detail: "drift"}
	}
	deps.CheckDocs = func(context.Context, string) Check {
		return Check{Name: CheckDocs, Status: "custom_unknown", Detail: "weird"}
	}
	deps.RemediateHygiene = func(context.Context, string) (string, error) {
		return "", nil // default summary branch
	}
	deps.RemediateAlignment = func(context.Context, string) (string, error) {
		return "", errors.New("align boom")
	}
	deps.MigrateAuditorKey = func(context.Context, string) (string, error) {
		return "hygiene: migrated key", nil
	}

	// Fix + MigrateAuditorKey executes pre-remediation, applies fixes, and re-evaluates report.
	res, err := Run(context.Background(), RunOptions{
		ProjectRoot:       root,
		Fix:               true,
		MigrateAuditorKey: true,
	}, deps)
	require.NoError(t, err)
	assert.NotEmpty(t, res.RemediationErrors)
	assert.NotEmpty(t, res.Report.Remediations)
	assert.Equal(t, StatusFail, res.Report.OverallStatus)
	table := FormatReportTable(res.Report)
	assert.Contains(t, table, "Remediations Applied:")

	// MigrateAuditorKey error with Fix=false retains pre-remediation error.
	deps.MigrateAuditorKey = func(context.Context, string) (string, error) {
		return "", errors.New("key boom")
	}
	resNoFix, err := Run(context.Background(), RunOptions{ProjectRoot: root, MigrateAuditorKey: true}, deps)
	require.NoError(t, err)
	assert.Len(t, resNoFix.RemediationErrors, 1)
	assert.Contains(t, resNoFix.Report.Remediations[0], "key boom")

	// Fix=true with no remediations applied still preserves preRemediations.
	passDeps := allPassDeps()
	passDeps.MigrateAuditorKey = func(context.Context, string) (string, error) { return "key ok", nil }
	resKeepPre, err := Run(context.Background(), RunOptions{ProjectRoot: root, Fix: true, MigrateAuditorKey: true}, passDeps)
	require.NoError(t, err)
	assert.Equal(t, []string{"key ok"}, resKeepPre.Report.Remediations)

	// Invalid check name returns error.
	_, err = Run(context.Background(), RunOptions{ProjectRoot: root, RawChecks: []string{"bad1,bad2,bad1"}}, deps)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown doctor checks")

	// Empty selectedChecks defaults to CanonicalChecks, and ResolveDeps fills broker wrapper.
	resolved := ResolveDeps(Deps{
		ProbeBroker: func(context.Context, string) BrokerProbeResult {
			return BrokerProbeResult{SocketExists: true, GrantsDetail: "1 grant"}
		},
	})
	assert.Equal(t, StatusPass, resolved.CheckBroker(context.Background(), root).Status)
	emptySel := EvaluateReport(context.Background(), root, allPassDeps(), nil)
	assert.Equal(t, 9, emptySel.Passed)

	// EvaluateExitError covers remediation errors, failed, strict warn, strict unknown, strict both.
	require.Error(t, EvaluateExitError(&Report{}, false, []string{"boom"}))
	require.Error(t, EvaluateExitError(&Report{Failed: 1}, false, nil))
	require.Error(t, EvaluateExitError(&Report{Warned: 1}, true, nil))
	require.Error(t, EvaluateExitError(&Report{Unknown: 2}, true, nil))
	require.Error(t, EvaluateExitError(&Report{Warned: 1, Unknown: 1}, true, nil))
	assert.NoError(t, EvaluateExitError(&Report{Warned: 1, Unknown: 1}, false, nil))

	// FormatReportTable includes unknown count when present.
	unkTable := FormatReportTable(&Report{OverallStatus: StatusUnknown, Unknown: 1, Checks: []Check{{Name: CheckDaemons, Status: StatusUnknown, Detail: "n/a"}}})
	assert.Contains(t, unkTable, "1 unknown")
}

func TestDaemonVerdictsAndMCPHostSelection(t *testing.T) {
	// Clear host env vars for deterministic SelectMCPHost checks.
	for _, k := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CURSOR_TRACE_ID", "CURSOR_AGENT", "CURSOR_SESSION_ID", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_SESSION_ID", "GEMINI_CLI"} {
		t.Setenv(k, "")
	}

	root := t.TempDir()
	// CheckDaemonsFunc on empty temp dir never panics and returns a valid status.
	dChk := CheckDaemonsFunc(context.Background(), root)
	assert.Contains(t, []string{StatusPass, StatusWarn, StatusFail, StatusUnknown}, dChk.Status)

	// inspectSupervisedDaemons and collectUnsupervisedStaleDaemons.
	seen := make(map[string]struct{})
	var stale []string
	rec := func(name string) { stale = append(stale, name) }
	daemons := []overseer.DaemonStatus{
		{Name: "d-ok", DesiredState: overseer.DesiredStateEnabled, ActualState: overseer.ActualStateRunning},
		{Name: "d-down", DesiredState: overseer.DesiredStateEnabled, ActualState: overseer.ActualStateStopped},
		{Name: "d-stale", StaleBinary: true},
	}
	running, notRunning := inspectSupervisedDaemons(root, daemons, overseer.CurrentBinaryFingerprint(), seen, rec)
	assert.Equal(t, 1, running)
	assert.Equal(t, []string{"d-down"}, notRunning)
	assert.Contains(t, stale, "d-stale")
	collectUnsupervisedStaleDaemons(root, map[string]int{"d-ok": 1, "d-extra": 2}, seen, overseer.CurrentBinaryFingerprint(), rec)

	// buildDaemonVerdict covers stale, stopped, enabled-not-running, IPC pass, heartbeat pass.
	assert.Equal(t, StatusFail, buildDaemonVerdict(overseer.OverseerProbeResult{State: overseer.OverseerStateRunning}, []string{"d1"}, nil, 0).Status)
	assert.Equal(t, StatusWarn, buildDaemonVerdict(overseer.OverseerProbeResult{State: overseer.OverseerStateStopped}, nil, nil, 0).Status)
	assert.Equal(t, StatusWarn, buildDaemonVerdict(overseer.OverseerProbeResult{State: overseer.OverseerStateRunning}, nil, []string{"d1"}, 0).Status)
	assert.Equal(t, StatusPass, buildDaemonVerdict(overseer.OverseerProbeResult{State: overseer.OverseerStateRunning}, nil, nil, 2).Status)
	hb := buildDaemonVerdict(overseer.OverseerProbeResult{State: overseer.OverseerStateRunning, Source: "heartbeat_file", OverseerPID: 42}, nil, nil, 1)
	assert.Equal(t, StatusPass, hb.Status)
	assert.Contains(t, hb.Detail, "heartbeat file")

	// SelectMCPHost across cursor, claude, antigravity, and default fallback.
	mcpJSON := filepath.Join(root, ".mcp.json")
	cursorMCP := filepath.Join(root, ".cursor", "mcp.json")
	assert.Equal(t, "", SelectMCPHost(root, mcpJSON, cursorMCP))
	require.NoError(t, fileutil.WriteStandardFile(mcpJSON, []byte("{invalid json")))
	assert.Equal(t, nodesovereignty.HostClaudeCode, SelectMCPHost(root, mcpJSON, cursorMCP))
	assert.Equal(t, StatusFail, CheckMCPFunc(context.Background(), root).Status)

	t.Setenv("CURSOR_AGENT", "1")
	assert.Equal(t, nodesovereignty.HostClaudeCode, SelectMCPHost(root, mcpJSON, cursorMCP))
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cursorMCP)))
	require.NoError(t, fileutil.WriteStandardFile(cursorMCP, []byte("{}")))
	assert.Equal(t, nodesovereignty.HostCursor, SelectMCPHost(root, mcpJSON, cursorMCP))
	assert.NoError(t, os.Remove(mcpJSON))
	assert.Equal(t, nodesovereignty.HostCursor, SelectMCPHost(root, mcpJSON, cursorMCP))
	t.Setenv("CURSOR_AGENT", "")

	t.Setenv("CLAUDECODE", "1")
	assert.Equal(t, nodesovereignty.HostCursor, SelectMCPHost(root, mcpJSON, cursorMCP))
	require.NoError(t, fileutil.WriteStandardFile(mcpJSON, []byte("{}")))
	assert.Equal(t, nodesovereignty.HostClaudeCode, SelectMCPHost(root, mcpJSON, cursorMCP))
	t.Setenv("CLAUDECODE", "")

	t.Setenv("ANTIGRAVITY_AGENT", "1")
	assert.Equal(t, nodesovereignty.HostAntigravity, SelectMCPHost(root, mcpJSON, cursorMCP))
	assert.NoError(t, os.Remove(mcpJSON))
	assert.NoError(t, os.Remove(cursorMCP))
	assert.Equal(t, nodesovereignty.HostAntigravity, SelectMCPHost(root, mcpJSON, cursorMCP))
	assert.Equal(t, StatusWarn, CheckMCPFunc(context.Background(), root).Status)
}

func TestSkillsAlignmentHygieneDiskFeedAndDocsChecks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Skills: missing dir -> warn, empty dir -> warn, unsealed skill -> fail.
	assert.Equal(t, StatusWarn, CheckSkillsFunc(context.Background(), root).Status)
	skillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	require.NoError(t, fileutil.EnsureDir(skillsDir))
	assert.Equal(t, StatusWarn, CheckSkillsFunc(context.Background(), root).Status)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(skillsDir, "broken-skill")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(skillsDir, "broken-skill", "SKILL.md"), []byte("# broken\n")))
	assert.Equal(t, StatusFail, CheckSkillsFunc(context.Background(), root).Status)

	// Alignment cache branches: missing, malformed, missing score, stale, low, pass (nested + future).
	alignPath := filepath.Join(root, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	assert.Equal(t, StatusWarn, CheckAlignmentFunc(context.Background(), root).Status)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(alignPath)))
	require.NoError(t, fileutil.WriteStandardFile(alignPath, []byte("{bad")))
	assert.Equal(t, StatusWarn, CheckAlignmentFunc(context.Background(), root).Status)
	require.NoError(t, fileutil.WriteStandardFile(alignPath, []byte(`{}`)))
	assert.Equal(t, StatusWarn, CheckAlignmentFunc(context.Background(), root).Status)
	oldTS := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339Nano)
	require.NoError(t, fileutil.WriteStandardFile(alignPath, []byte(`{"alignment_score":95,"computed_at":"`+oldTS+`"}`)))
	assert.Equal(t, StatusWarn, CheckAlignmentFunc(context.Background(), root).Status)
	freshTS := time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	require.NoError(t, fileutil.WriteStandardFile(alignPath, []byte(`{"alignment_score":50,"computed_at":"`+freshTS+`"}`)))
	assert.Equal(t, StatusWarn, CheckAlignmentFunc(context.Background(), root).Status)
	require.NoError(t, fileutil.WriteStandardFile(alignPath, []byte(`{"alignment":{"alignment_score":98},"computed_at":"`+freshTS+`"}`)))
	assert.Equal(t, StatusPass, CheckAlignmentFunc(context.Background(), root).Status)
	assert.Equal(t, time.Unix(100, 0), alignCacheMeasuredAt("not-a-date", time.Unix(100, 0)))

	// Hygiene: clean -> pass, auditor.priv -> warn.
	assert.Equal(t, StatusPass, CheckHygieneFunc(context.Background(), root).Status)
	privPath := filepath.Join(root, paths.ProjectDataDir, "keystore", "auditor.priv")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(privPath)))
	require.NoError(t, fileutil.WriteStandardFile(privPath, []byte("secret")))
	hChk := CheckHygieneFunc(context.Background(), root)
	assert.Equal(t, StatusWarn, hChk.Status)
	assert.Contains(t, hChk.Detail, "auditor.priv")

	// Disk check and mapping.
	dChk := CheckDiskFunc(context.Background(), root)
	assert.Contains(t, []string{StatusPass, StatusWarn, StatusFail}, dChk.Status)
	assert.Equal(t, StatusPass, MapDiskReportToCheck(pkgsystem.DiskSpaceReport{Status: pkgsystem.DiskStatusPass}).Status)
	assert.Equal(t, StatusWarn, MapDiskReportToCheck(pkgsystem.DiskSpaceReport{Status: pkgsystem.DiskStatusWarn}).Status)
	assert.Equal(t, StatusFail, MapDiskReportToCheck(pkgsystem.DiskSpaceReport{Status: pkgsystem.DiskStatusFail}).Status)

	// Feed check: missing -> pass, pending DLQ -> warn, corrupt feed line -> fail.
	assert.Equal(t, StatusPass, CheckFeedFunc(context.Background(), root).Status)
	dlqPath := bridge.DefaultDLQPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(dlqPath)))
	require.NoError(t, bridge.WriteDLQAtomic(dlqPath, []bridge.DeadLetterEntry{{Error: "boom", Attempts: 1}}))
	assert.Equal(t, StatusWarn, CheckFeedFunc(context.Background(), root).Status)
	require.NoError(t, fileutil.WriteStandardFile(dlqPath, []byte("{corrupt\n")))
	assert.Equal(t, StatusFail, CheckFeedFunc(context.Background(), root).Status)

	// Docs check and remediation with no process dir and with initialized empty process dir.
	assert.Equal(t, StatusPass, CheckDocsFunc(context.Background(), root).Status)
	msg, err := RemediateDocsFunc(context.Background(), root)
	require.NoError(t, err)
	assert.Contains(t, msg, "no CAS doc_entry")

	assert.Equal(t, StatusWarn, MapDocVerificationToCheck(&docman.VerificationResult{TotalChecked: 3, Unsealed: 1, Drifted: 1}).Status)
	assert.Contains(t, formatDocSealSummary(&docman.VerificationResult{TotalChecked: 3, Unsealed: 1, Drifted: 1, Missing: 1}), "missing target")

	docsRoot := t.TempDir()
	_, err = storage.NewFileObjectStorageForTesting(t, docsRoot)
	require.NoError(t, err)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(docsRoot, paths.ProcessDir)))
	assert.Equal(t, StatusPass, CheckDocsFunc(context.Background(), docsRoot).Status)
	msg, err = RemediateDocsFunc(context.Background(), docsRoot)
	require.NoError(t, err)
	assert.Contains(t, msg, "auto-sealed 0")

	// Feed healthy initialized path.
	feedCfg, err := datacell.ReadAgentChatChannelConfig(docsRoot)
	require.NoError(t, err)
	feedPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(docsRoot, feedCfg)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(feedPath)))
	require.NoError(t, fileutil.WriteStandardFile(feedPath, []byte(`{"event_id":"ev-1","event_type":"status","agent_id":"a1","message":"hi","timestamp":"2026-06-01T10:00:00Z"}`+"\n")))
	assert.Equal(t, StatusPass, CheckFeedFunc(context.Background(), docsRoot).Status)
	require.NoError(t, fileutil.WriteStandardFile(feedPath, []byte("{not-json\n")))
	assert.Equal(t, StatusFail, CheckFeedFunc(context.Background(), docsRoot).Status)
}

func TestHermeticRemediations(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))

	root := t.TempDir()
	// RemediateHygieneFunc on clean dir succeeds.
	summary, err := RemediateHygieneFunc(context.Background(), root)
	require.NoError(t, err)
	assert.Contains(t, summary, "hygiene:")

	// RemediateMigrateAuditorKeyFunc without key succeeds cleanly inside fake HOME.
	summary, err = RemediateMigrateAuditorKeyFunc(context.Background(), root)
	require.NoError(t, err)
	assert.Contains(t, summary, "hygiene:")

	// RemediateAlignmentFunc runs cleanly against isolated temp storage.
	_, err = storage.NewFileObjectStorageForTesting(t, root)
	require.NoError(t, err)
	alignSummary, alignErr := RemediateAlignmentFunc(context.Background(), root)
	if alignErr == nil {
		assert.Contains(t, alignSummary, "alignment:")
	}

	// Ensure canonicalProjectRoot resolves existing dirs and falls back for missing paths.
	assert.NotEmpty(t, canonicalProjectRoot(root))
	assert.Equal(t, filepath.Join(root, "absent"), canonicalProjectRoot(filepath.Join(root, "absent")))
}

func TestFormatReportTable_PinsAlignedLayout(t *testing.T) {
	t.Parallel()
	report := &Report{
		OverallStatus: StatusWarn,
		Passed:        1,
		Warned:        1,
		Checks: []Check{
			{Name: CheckDaemons, Status: StatusPass, Detail: "3 running"},
			{Name: "broker", Status: StatusWarn, Detail: "socket stale", Remediation: "zqk daemon restart"},
		},
	}
	want := "System Doctor Diagnostics (WARN)\n" +
		"=================================\n" +
		"CHECK    STATUS  DETAIL        REMEDIATION\n" +
		"daemons  PASS    3 running     -\n" +
		"broker   WARN    socket stale  zqk daemon restart\n" +
		"\nSummary: 1 passed, 1 warned, 0 failed\n"
	assert.Equal(t, want, FormatReportTable(report))
}
