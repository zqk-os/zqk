package system

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func writeDoctorTestFile(t *testing.T, path, content string, perm fileutil.FileMode) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(path, []byte(content), perm))
}

func assertDoctorCheckVerdict(t *testing.T, chk DoctorCheck, status, detailSubstr, remediationSubstr string) {
	t.Helper()
	assert.Equal(t, status, chk.Status)
	assert.Contains(t, chk.Detail, detailSubstr)
	if remediationSubstr == "" {
		assert.Empty(t, chk.Remediation)
	} else {
		assert.Contains(t, chk.Remediation, remediationSubstr)
	}
}

func TestSystemDoctor_RealBrokerCheck_CleanPassAndFailures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Clean initialized project (no broker socket, clean grants & audit) -> PASS (graceful degradation).
	cleanRoot := setupInitializedDoctorProject(t)
	cleanChk := checkDoctorBroker(ctx, cleanRoot)
	assert.Equal(t, doctorCheckBroker, cleanChk.Name)
	assertDoctorCheckVerdict(t, cleanChk, DoctorStatusPass, "broker not configured", "")

	// 2. Non-socket regular file at broker socket path -> FAIL with broker doctor hint.
	badSockRoot := setupInitializedDoctorProject(t)
	writeDoctorTestFile(t, pkgbroker.ResolveBrokerSocketPath(badSockRoot), "not-a-socket", paths.FilePerm644)
	assertDoctorCheckVerdict(t, checkDoctorBroker(ctx, badSockRoot), DoctorStatusFail, "not a Unix domain socket", "broker doctor")

	// 3. Broken audit hash chain -> FAIL with broker doctor hint.
	badAuditRoot := setupInitializedDoctorProject(t)
	writeDoctorTestFile(t, pkgbroker.BrokerAuditLogPath(badAuditRoot), "{corrupt-audit-line\n", paths.FilePerm600)
	assertDoctorCheckVerdict(t, checkDoctorBroker(ctx, badAuditRoot), DoctorStatusFail, "audit chain", "broker doctor")

	// 4. Corrupt capability grant store -> FAIL with broker doctor hint.
	badGrantsRoot := setupInitializedDoctorProject(t)
	writeDoctorTestFile(t, filepath.Join(guard.CapabilityGrantsDir(badGrantsRoot), "revocations.json"), "{not-json", paths.FilePerm600)
	assertDoctorCheckVerdict(t, checkDoctorBroker(ctx, badGrantsRoot), DoctorStatusFail, "capability grant store", "broker doctor")
}

func TestSystemDoctor_RealBrokerCheck_InsecureSocketPermissionsAndStaleSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix domain socket permission checks run on unix")
	}
	t.Parallel()
	ctx := context.Background()

	// Use short temp dir so Unix socket path stays under 104-byte sun_path limit on macOS.
	shortRoot, err := fileutil.MkdirTemp("/tmp", "zqk-brk-")
	require.NoError(t, err)
	t.Cleanup(func() {
		if rmErr := fileutil.RemoveAll(shortRoot); rmErr != nil {
			t.Logf("cleanup temp root: %v", rmErr)
		}
	})
	require.NoError(t, fileutil.MkdirAll(filepath.Join(shortRoot, paths.ProjectDataDir), paths.DirPerm755))

	sockPath := pkgbroker.ResolveBrokerSocketPath(shortRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(sockPath), paths.DirPerm755))
	ln, err := net.Listen("unix", sockPath)
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil {
			t.Logf("cleanup unix listener: %v", closeErr)
		}
	})

	// World-readable socket (0644) -> FAIL.
	require.NoError(t, fileutil.Chmod(sockPath, paths.FilePerm644))
	insecureChk := checkDoctorBroker(ctx, shortRoot)
	assert.Equal(t, DoctorStatusFail, insecureChk.Status)
	assert.Contains(t, insecureChk.Detail, "insecure socket permissions")
	assert.Contains(t, insecureChk.Remediation, "broker doctor")

	// Safe 0600 permissions but listener closed (stale socket) -> WARN.
	require.NoError(t, fileutil.Chmod(sockPath, paths.FilePerm600))
	require.NoError(t, ln.Close())
	// Re-create closed socket or verify stale behavior only if socket file persists.
	if fileutil.Exists(sockPath) {
		staleChk := checkDoctorBroker(ctx, shortRoot)
		assert.Equal(t, DoctorStatusWarn, staleChk.Status)
		assert.Contains(t, staleChk.Remediation, "broker doctor")
	}
}

func TestSystemDoctor_RealFeedCheck_PassWarnAndFailPaths(t *testing.T) {
	t.Parallel()

	// 1. Fresh workspace with no feed file and no DLQ -> PASS.
	root := setupInitializedDoctorProject(t)
	ctx := context.Background()
	cleanChk := checkDoctorFeed(ctx, root)
	assert.Equal(t, doctorCheckFeed, cleanChk.Name)
	assertDoctorCheckVerdict(t, cleanChk, DoctorStatusPass, "dlq_depth=0", "")

	// 2. Valid feed JSONL + empty DLQ -> PASS.
	feedPath := datacell.AgentChatChannelEventsJSONLPath(root)
	validLine := `{"event_id":"ev-1","timestamp":"` + time.Now().UTC().Format(time.RFC3339) + `","event_type":"chat","agent_id":"tpm","message":"hello"}` + "\n"
	writeDoctorTestFile(t, feedPath, validLine, paths.FilePerm644)
	assertDoctorCheckVerdict(t, checkDoctorFeed(ctx, root), DoctorStatusPass, "1 event(s) scanned", "")

	// 3. Pending DLQ entry (dlq_depth > 0) -> WARN with feed bridge dlq-list remediation.
	dlqPath := bridge.DefaultDLQPath(root)
	require.NoError(t, bridge.WriteDLQAtomic(dlqPath, []bridge.DeadLetterEntry{
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelSlack,
			Attempts:       3,
			Error:          "timeout",
			Message:        bridge.EgressMessage{Channel: bridge.ChannelSlack, Body: "delivery failed"},
		},
	}))
	assertDoctorCheckVerdict(t, checkDoctorFeed(ctx, root), DoctorStatusWarn, "1 pending dead-letter", "feed bridge dlq-list")

	// 4. Corrupt line in feed log -> FAIL with feed doctor & dlq-list remediation.
	writeDoctorTestFile(t, feedPath, validLine+"not-valid-json\n", paths.FilePerm644)
	failFeedChk := checkDoctorFeed(ctx, root)
	assertDoctorCheckVerdict(t, failFeedChk, DoctorStatusFail, "1 corrupt", "feed doctor")
	assert.Contains(t, failFeedChk.Remediation, "feed bridge dlq-list")

	// 5. Corrupt DLQ file -> FAIL with feed bridge dlq-list remediation.
	corruptDLQRoot := setupInitializedDoctorProject(t)
	writeDoctorTestFile(t, bridge.DefaultDLQPath(corruptDLQRoot), "{broken-dlq\n", paths.FilePerm600)
	assertDoctorCheckVerdict(t, checkDoctorFeed(ctx, corruptDLQRoot), DoctorStatusFail, "bridge DLQ error", "feed bridge dlq-list")
}

func TestSystemDoctor_BrokerAndFeedFilterFormatParityAndStrictMode(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	deps := allPassDoctorDeps()
	deps.checkFeed = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckFeed,
			Status:      DoctorStatusWarn,
			Detail:      "bridge DLQ has 2 pending dead-letter message(s)",
			Remediation: paths.CLIUsage("feed", "bridge", "dlq-list"),
		}
	}

	// Table output with --check broker,feed (default mode exits 0 on warn).
	tableOut, err := runDoctorCmdForTestWithFlagPairs(t, root, deps, [][2]string{
		{doctorFlagCheck, "feed,broker"},
	})
	require.NoError(t, err)
	assert.Contains(t, tableOut, "System Doctor Diagnostics (WARN)")
	assert.Contains(t, tableOut, "broker")
	assert.Contains(t, tableOut, "feed")
	assert.Contains(t, tableOut, "Summary: 1 passed, 1 warned, 0 failed")

	// JSON output preserves canonical order (broker before feed).
	jsonOut, err := runDoctorCmdForTestWithFlagPairs(t, root, deps, [][2]string{
		{doctorFlagCheck, "feed,broker"},
		{"format", "json"},
	})
	require.NoError(t, err)
	var jsonReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &jsonReport))
	require.Len(t, jsonReport.Checks, 2)
	assert.Equal(t, doctorCheckBroker, jsonReport.Checks[0].Name)
	assert.Equal(t, doctorCheckFeed, jsonReport.Checks[1].Name)
	assert.Equal(t, DoctorStatusWarn, jsonReport.OverallStatus)

	// YAML output matches JSON structure.
	yamlOut, err := runDoctorCmdForTestWithFlagPairs(t, root, deps, [][2]string{
		{doctorFlagCheck, "broker,feed"},
		{"format", "yaml"},
	})
	require.NoError(t, err)
	var yamlReport DoctorReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlReport))
	assert.Equal(t, jsonReport.OverallStatus, yamlReport.OverallStatus)
	assert.Equal(t, jsonReport.Passed, yamlReport.Passed)
	assert.Equal(t, jsonReport.Warned, yamlReport.Warned)

	// --strict fails on feed warn.
	_, strictErr := runDoctorCmdForTestWithFlagPairs(t, root, deps, [][2]string{
		{doctorFlagCheck, "broker,feed"},
		{doctorFlagStrict, "true"},
		{"format", "json"},
	})
	require.Error(t, strictErr)
	assert.Contains(t, strictErr.Error(), "strict mode")
}

func assertDoctorFilesASTAuditorClean(t *testing.T, targets ...string) {
	t.Helper()
	auditor := qa.NewASTAuditor()
	for _, target := range targets {
		violations, err := auditor.AuditFile(target)
		require.NoError(t, err, "AST audit failed for %s", target)
		for _, v := range violations {
			assert.NotEqual(t, "high", v.Severity, "%s high AST violation: %s (%s)", target, v.Message, v.Pos)
			assert.NotEqual(t, "medium", v.Severity, "%s medium AST violation: %s (%s)", target, v.Message, v.Pos)
		}
	}
}

func TestSystemDoctor_ExtendedFilesASTAuditorClean(t *testing.T) {
	t.Parallel()
	assertDoctorFilesASTAuditorClean(t, "doctor.go", "doctor_extended.go", "doctor_extended_test.go")
}
