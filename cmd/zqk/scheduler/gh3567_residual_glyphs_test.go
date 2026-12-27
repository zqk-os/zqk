package scheduler

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// The expected strings spell every glyph as an escape so the pins hold the
// legacy output bytes independently of the strutil constants that render them.

func gh3567CaptureCmd(t *testing.T, projectRoot string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "gh3567"}
	addTestFailuresPackageAndSinceFlags(cmd)
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(t.Context(), &buf))
	if projectRoot != "" {
		cli.SetContext(cmd, cli.ContextForProjectRoot(projectRoot))
	}
	return cmd, &buf
}

func gh3567IsolatedProject(t *testing.T) string {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)
	return proj.Root
}

func TestWriteTestFailuresSummary_GH3567OutputIsByteIdentical(t *testing.T) {
	t.Parallel()
	byPkg := map[string][]string{
		"./pkg/b": {"./pkg/b.TestThree"},
		"./pkg/a": {"./pkg/a.TestOne", "./pkg/a.TestTwo"},
	}
	header := "Found 3 failing test(s) in 2 package(s):\n\n" +
		"\U0001f4e6 ./pkg/a (2 failure(s))\n" +
		"  \u274c ./pkg/a.TestOne\n"
	cases := []struct {
		name  string
		byPkg map[string][]string
		total int
		limit int
		want  string
	}{
		{"no failures", map[string][]string{}, 0, 50, "\u2705 No test failures found in recent runs.\n"},
		{"all listed", byPkg, 3, 50, header +
			"  \u274c ./pkg/a.TestTwo\n\n" +
			"\U0001f4e6 ./pkg/b (1 failure(s))\n" +
			"  \u274c ./pkg/b.TestThree\n\n"},
		{"limit truncates", byPkg, 3, 1, header + "\n... and 2 more (use --limit to see more)\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd, buf := gh3567CaptureCmd(t, "")
			require.NoError(t, writeTestFailuresSummary(cmd, tc.byPkg, tc.total, tc.limit))
			assert.Equal(t, tc.want, buf.String())
		})
	}
}

func TestWriteRerunSummary_GH3567OutputIsByteIdentical(t *testing.T) {
	t.Parallel()
	cmd, buf := gh3567CaptureCmd(t, "")
	byPkg := map[string][]string{
		"./pkg/b": {"TestThree"},
		"./pkg/a": {"TestOne", "TestTwo"},
	}
	require.NoError(t, writeRerunSummary(cmd, byPkg, []string{"SCH-GH3567-1", "SCH-GH3567-2"}))
	want := "\u2705 Scheduled re-run for 2 test(s) in ./pkg/a (job: SCH-GH3567-1)\n" +
		"\u2705 Scheduled re-run for 1 test(s) in ./pkg/b (job: SCH-GH3567-2)\n" +
		paths.RewriteCanonicalCLIInvocations("\n\U0001f4cb Scheduled 2 test job(s). Use 'zqk scheduler activity' to monitor progress.\n")
	assert.Equal(t, want, buf.String())
}

func TestRerunTestFailures_GH3567NoFailuresMessageIsByteIdentical(t *testing.T) {
	root := gh3567IsolatedProject(t)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir, "callbacks")))
	cmd, buf := gh3567CaptureCmd(t, root)
	require.NoError(t, rerunTestFailures(cli.ContextForProjectRoot(root), cmd))
	assert.Equal(t, "\u2705 No failing tests found to re-run.\n", buf.String())
}

func TestRerunTestFailures_GH3567CollectsAndSchedulesMultiTestPackage(t *testing.T) {
	root := gh3567IsolatedProject(t)
	callbacksDir := filepath.Join(root, paths.ProjectDataDir, "callbacks")
	require.NoError(t, fileutil.EnsureDir(callbacksDir))
	logLines := "{bad-json\n" +
		`{"event_type":"failed","test_failures":["github.com/zqk-os/zqk/pkg/alpha.TestA","github.com/zqk-os/zqk/pkg/alpha.TestB"]}` + "\n"
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(callbacksDir, "run.jsonl"), []byte(logLines)))

	byPkg, err := collectRerunFailuresByPackage(&testFailuresFilterConfig{ProjectRoot: root, CutoffTime: time.Now().Add(-time.Hour)})
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"./pkg/alpha": {"TestA", "TestB"}}, byPkg)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(ctx, root)
	require.NoError(t, err)
	jobIDs := scheduleRerunJobs(ctx, provider, secCtx, logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)), byPkg)
	require.Len(t, jobIDs, 1)

	job, err := provider.Read(ctx, secCtx, jobIDs[0])
	require.NoError(t, err)
	args := koi.GetStringSlice(job, objects.FieldKeyCommandArgs)
	require.Len(t, args, 8, "command_args: %#v", args)
	require.Equal(t, []string{"test", "./pkg/alpha", "-run"}, args[:3])
	pattern := args[3]
	inner, found := strings.CutPrefix(pattern, "^(")
	require.True(t, found, pattern)
	inner, found = strings.CutSuffix(inner, ")$")
	require.True(t, found, pattern)
	assert.ElementsMatch(t, []string{"TestA", "TestB"}, strings.Split(inner, "|"))
}

func TestRerunTestFailures_GH3567EmptyJobsAndBadSinceWriteNothing(t *testing.T) {
	root := gh3567IsolatedProject(t)
	cmd, buf := gh3567CaptureCmd(t, root)
	require.NoError(t, writeRerunSummary(cmd, map[string][]string{"./pkg/a": {"TestOne"}}, nil))
	assert.Empty(t, buf.String())

	require.NoError(t, cmd.Flags().Set("since", "not-a-duration"))
	err := rerunTestFailures(cli.ContextForProjectRoot(root), cmd)
	require.ErrorContains(t, err, `invalid duration "not-a-duration"`)
	assert.Empty(t, buf.String())
}

func gh3567AnalysisPayload(root string, stats ...*TestFailureStats) *testFailureAnalysisPayload {
	return &testFailureAnalysisPayload{
		projectRoot:          root,
		minFailures:          2,
		failureRateThreshold: 0.5,
		createItems:          true,
		persistentFailures:   stats,
	}
}

func gh3567RunCreateStage(t *testing.T, payload *testFailureAnalysisPayload) string {
	t.Helper()
	_, err := stageCreateBacklogItems(&pipeline.Context{}, payload)
	require.NoError(t, err)
	return payload.outputBuf.String()
}

const gh3567AnalysisHeader = "\U0001f4ca Found 1 persistent test failure(s) meeting criteria:\n\n" +
	"   Criteria: \u22652 failures, \u226550% failure rate\n\n"

func TestStageCreateBacklogItems_GH3567OutputIsByteIdentical(t *testing.T) {
	root := gh3567IsolatedProject(t)

	assert.Equal(t,
		"\u2705 No persistent test failures found that meet criteria.\n"+
			"   Criteria: \u22652 failures, \u226550% failure rate\n",
		gh3567RunCreateStage(t, gh3567AnalysisPayload(root)))

	created := gh3567RunCreateStage(t, gh3567AnalysisPayload(root, &TestFailureStats{
		PackagePath: "./pkg/alpha", TestName: "TestGH3567Persist", FailureCount: 3, TotalRuns: 3, FailureRate: 1.0,
	}))
	const createdPrefix = gh3567AnalysisHeader + "\u2705 Created backlog item "
	require.True(t, strings.HasPrefix(created, createdPrefix), created)
	backlogID, _, found := strings.Cut(strings.TrimPrefix(created, createdPrefix), " ")
	require.True(t, found, created)
	assert.Equal(t, createdPrefix+backlogID+" for ./pkg/alpha.TestGH3567Persist (3 failures, 100.0% rate)\n"+
		"\n\u2705 Created 1 backlog item(s) for persistent test failures.\n", created)
}

// An oversized test name makes storage reject the backlog item, which is the
// only deterministic way to reach the create-failure line.
func TestStageCreateBacklogItems_GH3567CreateFailureLineIsByteIdentical(t *testing.T) {
	root := gh3567IsolatedProject(t)
	testName := "TestGH3567" + strings.Repeat("X", 2<<20)

	failed := gh3567RunCreateStage(t, gh3567AnalysisPayload(root, &TestFailureStats{
		PackagePath: "./pkg/alpha", TestName: testName, FailureCount: 3, TotalRuns: 3, FailureRate: 1.0,
	}))
	failurePrefix := gh3567AnalysisHeader + "\u274c Failed to create backlog item for ./pkg/alpha." + testName + ": "
	require.True(t, strings.HasPrefix(failed, failurePrefix), "output head: %.300q", failed)
	assert.True(t, strings.HasSuffix(failed, "\n\n\u2705 Created 0 backlog item(s) for persistent test failures.\n"),
		"output tail: %q", failed[max(0, len(failed)-300):])
}

func TestFormatOutcomeWithEmoji_GH3567LabelsAreByteIdentical(t *testing.T) {
	t.Parallel()
	cases := []struct{ eventType, want string }{
		{"scheduler_job_completed", "\u2705 Success"},
		{"scheduler_job_failed", "\u274c Failed"},
		{"scheduler_job_started", "\u25b6\ufe0f  Started"},
		{"scheduler_job_other", "custom"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, formatOutcomeWithEmoji(tc.eventType, "custom"), tc.eventType)
	}
}
