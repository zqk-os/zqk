package scheduler

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	decomHealthLine   = `{"timestamp":"2026-12-27T10:00:00Z","job_id":"SCH-run-decom-1","test_outcome":"pass","bundle_command_fingerprint":"fp-decom"}` + "\n"
	decomProgressLine = `{"event_type":"passed","bundle_command_fingerprint":"fp-decom"}` + "\n"
)

func writeDecomIssues(t *testing.T, root string, issues []Issue) {
	t.Helper()
	path := issuesFilePath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(path)))
	b, err := json.Marshal(IssuesPayload{Status: issuesStatusIssues, UpdatedAt: zqktime.NowRFC3339UTC(), Issues: issues})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(path, b))
}

func writeDecomEvidence(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(path)))
	require.NoError(t, fileutil.WriteSecureFile(path, []byte(body)))
}

func TestClearIssues_KeepsTestHealthEvidence(t *testing.T) {
	root := t.TempDir()
	writeDecomIssues(t, root, []Issue{{JobID: "SCH-run-decom-1", JobType: JobTypeRunWrapper, Error: "test_fail", At: zqktime.NowRFC3339UTC()}})
	healthPath := TestBundlesHealthFilePath(root)
	progressPath := TestBundlesProgressFilePath(root)
	writeDecomEvidence(t, healthPath, decomHealthLine)
	writeDecomEvidence(t, progressPath, decomProgressLine)

	written, err := ClearIssues(root)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, issuesFileName), written)

	payload, err := ReadIssues(root)
	require.NoError(t, err)
	assert.Equal(t, issuesStatusOK, payload.Status)
	assert.Empty(t, payload.Issues)

	health, err := fileutil.ReadFile(healthPath)
	require.NoError(t, err)
	assert.Equal(t, decomHealthLine, string(health))
	progress, err := fileutil.ReadFile(progressPath)
	require.NoError(t, err)
	assert.Equal(t, decomProgressLine, string(progress))

	rows, err := ReadTestBundleHealthTailLines(context.Background(), root, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "SCH-run-decom-1", rows[0][KeyJobID])
}

func TestClearIssuesIfOk_RecentIssueSurvivesGreenHealth(t *testing.T) {
	root := t.TempDir()
	recent := Issue{JobID: "SCH-run-decom-1", JobType: JobTypeRunWrapper, Error: "test_fail", At: zqktime.NowRFC3339UTC()}
	unparsed := Issue{JobID: "SCH-run-decom-2", JobType: JobTypeRunWrapper, Error: "timeout", At: "not-a-timestamp"}
	writeDecomIssues(t, root, []Issue{recent, unparsed})
	healthPath := TestBundlesHealthFilePath(root)
	writeDecomEvidence(t, healthPath, decomHealthLine)

	ClearIssuesIfOk(root)

	payload, err := ReadIssues(root)
	require.NoError(t, err)
	assert.Equal(t, issuesStatusIssues, payload.Status)
	assert.Equal(t, []Issue{recent, unparsed}, payload.Issues)
	health, err := fileutil.ReadFile(healthPath)
	require.NoError(t, err)
	assert.Equal(t, decomHealthLine, string(health))
}

func TestClearIssuesIfOk_AgesOutOnlyOldIssues(t *testing.T) {
	root := t.TempDir()
	old := Issue{JobID: "SCH-old", JobType: JobTypeRunWrapper, Error: "old", At: time.Now().UTC().Add(-2 * issuesClearAfter).Format(time.RFC3339)}
	fresh := Issue{JobID: "SCH-fresh", JobType: JobTypeRunWrapper, Error: "fresh", At: zqktime.NowRFC3339UTC()}
	writeDecomIssues(t, root, []Issue{old, fresh})

	ClearIssuesIfOk(root)
	payload, err := ReadIssues(root)
	require.NoError(t, err)
	assert.Equal(t, issuesStatusIssues, payload.Status)
	assert.Equal(t, []Issue{fresh}, payload.Issues)

	writeDecomIssues(t, root, []Issue{old})
	ClearIssuesIfOk(root)
	payload, err = ReadIssues(root)
	require.NoError(t, err)
	assert.Equal(t, issuesStatusOK, payload.Status)
	assert.Empty(t, payload.Issues)
}
