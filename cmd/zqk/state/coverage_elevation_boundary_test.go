package state

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingStateWriter struct {
	err error
}

func (w failingStateWriter) Write(p []byte) (int, error) {
	return 0, w.err
}

type stateStorageContext = storage.StorageContext

type boundaryMockStorage struct {
	storage.ObjectStorageProvider
	listFn func(filter storage.ListFilter) (*storage.QueryResult, error)
}

func (m *boundaryMockStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *stateStorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if m.listFn != nil {
		return m.listFn(filter)
	}
	return &storage.QueryResult{}, nil
}

func TestTUIPort_AllAdaptersAndEmptyBounds(t *testing.T) {
	port := NewTUIPort()
	require.NotNil(t, port)

	assert.Equal(t, FormatEventBadge("OBJECT_CREATION"), port.FormatEventBadge("OBJECT_CREATION"))
	assert.Nil(t, port.ReadRecentStreamMutations("", 10))

	root := t.TempDir()
	seedFullTelemetryProject(t, root)

	muts := port.ReadRecentStreamMutations(root, 10)
	require.NotEmpty(t, muts)
	assert.Equal(t, "MUT-TUI-1", muts[0].ID)

	telem := port.ReadTSDBTelemetry(root, 24*time.Hour, 5)
	require.NotNil(t, telem)
	assert.GreaterOrEqual(t, telem.TotalPoints, 2)
	assert.NotEmpty(t, telem.JobSummaries)
	assert.NotEmpty(t, telem.RecentPoints)
	assert.NotEmpty(t, telem.TopCommands)
	assert.NotEmpty(t, telem.KindVolumes)
	assert.NotEmpty(t, telem.StreamRates)
}

func seedFullTelemetryProject(t *testing.T, root string) {
	t.Helper()
	streamDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, "change_journal_entry")
	require.NoError(t, fileutil.MkdirAll(streamDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(streamDir, "s1.json"),
		[]byte(`{"id":"MUT-TUI-1","change_type":"create","object_ref":"BLI-1","diff_summary":"created","created_at":1700000100,"created_by":"ACC-1"}`+"\n"),
		paths.FilePerm644))

	streamDir2 := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, "audit_event")
	require.NoError(t, fileutil.MkdirAll(streamDir2, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(streamDir2, "a1.json"), []byte(`{"id":"AUD-1"}`+"\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(streamDir2, "a2.json"), []byte(`{"id":"AUD-2"}`+"\n"), paths.FilePerm644))

	for _, kind := range []string{"backlog_item", "priority_plan"} {
		dir := filepath.Join(root, paths.ProjectDataDir, paths.ProcessDir, kind)
		require.NoError(t, fileutil.MkdirAll(dir, paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "obj.json"), []byte(`{"id":"X-1"}`), paths.FilePerm644))
	}

	metricsDir := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir)
	require.NoError(t, fileutil.MkdirAll(metricsDir, paths.DirPerm755))
	cmdJSON := `{"metrics":{"a":{"normalized_cmd":"cmd-b","invocation_count":5,"success_count":5,"last_seen":"2026-10-14T20:00:00Z"},"b":{"normalized_cmd":"cmd-a","invocation_count":5,"success_count":4,"failure_count":1,"last_seen":"2026-10-14T20:01:00Z"},"c":{"normalized_cmd":"cmd-a","invocation_count":5,"success_count":5,"last_seen":"2026-10-14T20:02:00Z"}}}`
	require.NoError(t, fileutil.WriteFile(filepath.Join(metricsDir, paths.CommandMetricsFile), []byte(cmdJSON), paths.FilePerm644))

	tsdbDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "tsdb")
	require.NoError(t, fileutil.MkdirAll(tsdbDir, paths.DirPerm755))
	now := time.Now().UTC()
	l1 := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("scheduler_job_execution|%s|%d|%s",
		mustJSON(map[string]string{"job_id": "SCH-tui", "job_type": "cap"}), now.UnixNano(),
		mustJSON(map[string]any{"duration_seconds": 0.4, "success": true}))))
	l2 := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("scheduler_job_execution|%s|%d|%s",
		mustJSON(map[string]string{"job_id": "SCH-tui", "job_type": "cap"}), now.Add(-time.Second).UnixNano(),
		mustJSON(map[string]any{"duration_seconds": 0.6, "success": true}))))
	require.NoError(t, fileutil.WriteFile(filepath.Join(tsdbDir, "metrics-tui.tsdb"), []byte(l1+"\n"+l2+"\n"), paths.FilePerm644))
}

func TestStateResolveProjectRoot_EmptyFallback(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	assert.Empty(t, resolveStateProjectRoot(&cli.Processor{}))
}

func TestStateJournal_FilterFlagsAndVerifyErrorBoundaries(t *testing.T) {
	root := setupStateIsolatedProject(t)
	streamDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, objects.KindChangeJournalEntry)
	require.NoError(t, fileutil.MkdirAll(streamDir, paths.DirPerm755))
	now := time.Now().UTC()
	rec := map[string]any{
		"id": "CHA-FILT-1", "kind": objects.KindChangeJournalEntry, "change_type": "update",
		"object_ref": "BLI-9", "diff_summary": "updated", "created_at": now.Unix(),
		"account_id": "ACC-MATCH", "host_session_id": "HOST-A",
	}
	segPath, _, err := storage.AppendToStream(root, objects.KindChangeJournalEntry, "CHA-FILT-1", rec, now)
	require.NoError(t, err)

	// Bare command triggers FlagBag error on journal, stream, tsdb, and tree format lookup.
	mockSp := &boundaryMockStorage{}
	bareCmd := &cobra.Command{}
	bareCmd.SetContext(cli.WithStorageProvider(context.Background(), mockSp))
	cli.SetContext(bareCmd, cli.ContextForProjectRoot(root))
	require.Error(t, newJournalCmd().RunE(bareCmd, nil))
	require.Error(t, newStreamCmd().RunE(bareCmd, nil))
	require.Error(t, newTsdbCmd().RunE(bareCmd, nil))
	proc, err := cli.NewProcessor(bareCmd)
	require.NoError(t, err)
	require.Error(t, runStateTree(bareCmd, proc))

	// Filtered journal execution via CLI flags.
	out, err := executeStateCmd(t, newJournalCmd(), root, "--account", "ACC-MATCH", "--limit", "1")
	require.NoError(t, err)
	assert.Contains(t, out, "CHA-FILT-1")

	// filterJournalMutations hostSession mismatch & limit break.
	filtered := filterJournalMutations([]JournalMutation{
		{ID: "1", HostSessionID: "OTHER"},
		{ID: "2", HostSessionID: "HOST-A"},
		{ID: "3", HostSessionID: "HOST-A"},
	}, "", "", "", "HOST-A", 1)
	require.Len(t, filtered, 1)
	assert.Equal(t, "2", filtered[0].ID)

	// Text verify PASS path.
	vOut, err := executeStateCmd(t, newJournalCmd(), root, "--verify")
	require.NoError(t, err)
	assert.Contains(t, vOut, "PASSED")

	// Corrupt chain -> JSON verify failure, failing JSON writer, and failing text writer.
	require.NoError(t, fileutil.WriteFile(segPath, []byte(`{"id":"BAD","entry_hash":"wrong"}`+"\n"), paths.FilePerm600))
	_, err = executeStateCmd(t, newJournalCmd(), root, "--verify", "--format", "json")
	require.Error(t, err)

	errCmd := &cobra.Command{}
	errCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), failingStateWriter{err: errors.New("write boom")}))
	require.Error(t, runStateJournalVerify(errCmd, root, "json"))
	require.Error(t, runStateJournalVerify(errCmd, root, "text"))
	require.Error(t, runStateJournalVerify(errCmd, "", "text"))
}

func TestStateStream_WatcherDebounceAndHeartbeatBoundaries(t *testing.T) {
	// writeStreamOutput swallows writer errors without panicking.
	errCmd := &cobra.Command{}
	errCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), failingStateWriter{err: errors.New("broken pipe")}))
	assert.NotPanics(t, func() { writeStreamOutput(errCmd, "hello") })

	// setupStreamWatcher handles non-directory .zqk/streams path cross-OS.
	badRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(badRoot, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir, paths.StreamsDir), []byte("file"), paths.FilePerm644))
	watcher := setupStreamWatcher(badRoot)
	if watcher != nil {
		require.NoError(t, watcher.Close())
	}

	// resetStreamDebounce exercises active reset and already-fired reset without time.Sleep.
	tm, ch := resetStreamDebounce(nil)
	require.NotNil(t, tm)
	require.NotNil(t, ch)
	tm, ch = resetStreamDebounce(tm)
	<-ch
	tm, ch = resetStreamDebounce(tm)
	assert.NotNil(t, ch)
	tm.Stop()

	// Follow dashboard mode long enough for 1s heartbeat to invoke renderLatest(isDashboard=true).
	liveRoot := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 1150*time.Millisecond)
	defer cancel()
	var buf bytes.Buffer
	followCmd := &cobra.Command{}
	followCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &buf))
	require.NoError(t, StreamJournalMutations(followCmd, liveRoot, true, 5, "", true))
	assert.Contains(t, buf.String(), "\033[H\033[2J")
}

func TestStateTree_FallbackSlicesSortingAndErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	baseReqs := map[string]RequirementNode{
		"REQ-1": {ID: "REQ-1", Title: "Req 1", Status: "active"},
	}

	// loadActivePriorityPlans error path.
	errSp := &boundaryMockStorage{listFn: func(storage.ListFilter) (*storage.QueryResult, error) {
		return nil, errors.New("storage down")
	}}
	assert.Nil(t, loadActivePriorityPlans(ctx, secCtx, errSp, baseReqs))

	// Fallback BLI merge: empty ID skipped, priority_plan_refs plural match, singular requirement_ref,
	// multiple BLIs sorted, and multiple plans sorted.
	bliCall := 0
	sp := &boundaryMockStorage{listFn: func(f storage.ListFilter) (*storage.QueryResult, error) {
		if f.Kind == objects.KindPriorityPlan {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "PRI-B", objects.FieldKeyTitle: "Plan B", objects.FieldKeyStatus: "active"},
				{objects.FieldKeyID: "PRI-A", objects.FieldKeyTitle: "Plan A", objects.FieldKeyStatus: "active"},
			}}, nil
		}
		if f.Kind == objects.KindBacklogItem {
			bliCall++
			if bliCall%2 == 1 {
				return &storage.QueryResult{}, nil // Force fallback scan
			}
		}
		return &storage.QueryResult{Objects: []map[string]any{
			{objects.FieldKeyID: ""},
			{objects.FieldKeyID: "BLI-2", objects.FieldKeyTitle: "Two", objects.FieldKeyPriorityPlanRefs: []any{"PRI-A"}, "requirement_ref": "REQ-1"},
			{objects.FieldKeyID: "BLI-1", objects.FieldKeyTitle: "One", objects.FieldKeyPriorityPlanRefs: []string{"PRI-A"}, "requirement_ref": "REQ-1"},
		}}, nil
	}}
	plans := loadActivePriorityPlans(ctx, secCtx, sp, baseReqs)
	require.Len(t, plans, 2)
	assert.Equal(t, "PRI-A", plans[0].ID)
	require.Len(t, plans[0].Requirements, 1)
	require.Len(t, plans[0].Requirements[0].BacklogItems, 2)
	assert.Equal(t, "BLI-1", plans[0].Requirements[0].BacklogItems[0].ID)

	// Helpers: metadataRolesFallback non-slice, readStreamFileMutations missing file, extractStringSlice edges.
	assert.Nil(t, metadataRolesFallback(nil, map[string]any{"roles": "not-a-slice"}))
	assert.Nil(t, readStreamFileMutations(streamFileRef{path: filepath.Join(t.TempDir(), "missing.json"), modTime: 1}))
	assert.Nil(t, extractStringSlice(nil, "k"))
	assert.Nil(t, extractStringSlice(map[string]any{"k": nil}, "k"))
	assert.Nil(t, extractStringSlice(map[string]any{"k": 42}, "k"))
}

func TestStateTSDBReader_MalformedLinesLimitsHygieneAndCorruptMetrics(t *testing.T) {
	root := t.TempDir()
	tsdbDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "tsdb")
	require.NoError(t, fileutil.MkdirAll(tsdbDir, paths.DirPerm755))

	// Non-matching file and unreadable metrics-*.tsdb (dangling symlink) are skipped cleanly.
	require.NoError(t, fileutil.WriteFile(filepath.Join(tsdbDir, "README.txt"), []byte("ignore"), paths.FilePerm644))
	require.NoError(t, fileutil.Symlink(filepath.Join(tsdbDir, "nonexistent.target"), filepath.Join(tsdbDir, "metrics-broken.tsdb")))

	// Malformed timestamp, tags, fields + 3 valid points to trigger recentLimit=2 truncation.
	now := time.Now().UTC()
	badLine := base64.StdEncoding.EncodeToString([]byte("custom_m|bad-json-tags|not-int|bad-json-fields"))
	var lines string
	lines += badLine + "\n"
	for i := 0; i < 3; i++ {
		pt := fmt.Sprintf("scheduler_job_execution|%s|%d|%s",
			mustJSON(map[string]string{"job_id": "SCH-lim"}),
			now.Add(-time.Duration(i)*time.Second).UnixNano(),
			mustJSON(map[string]any{"duration_seconds": 0.1, "success": true}))
		lines += base64.StdEncoding.EncodeToString([]byte(pt)) + "\n"
	}
	require.NoError(t, fileutil.WriteFile(filepath.Join(tsdbDir, "metrics-valid.tsdb"), []byte(lines), paths.FilePerm644))

	// Stale orphaned temp file triggers hygiene status "ATTENTION".
	tmpFile := filepath.Join(root, paths.ProjectDataDir, "orphan.tmp")
	require.NoError(t, fileutil.WriteFile(tmpFile, []byte("old"), paths.FilePerm644))
	oldTime := time.Now().Add(-2 * time.Hour)
	require.NoError(t, fileutil.Chtimes(tmpFile, oldTime, oldTime))

	// Corrupt command_metrics.json triggers NewFileMetricsStore error branch.
	metricsDir := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir)
	require.NoError(t, fileutil.MkdirAll(metricsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(metricsDir, paths.CommandMetricsFile), []byte("{corrupt"), paths.FilePerm644))

	telem := ReadTSDBTelemetry(root, 24*time.Hour, 2)
	require.NotNil(t, telem)
	assert.Len(t, telem.RecentPoints, 2)
	assert.Equal(t, "ATTENTION", telem.HygieneStats.Status)

	// buildTSDBJobSummaries: empty durations (minD reset) + >8 durations (sparkSlice trim).
	summaries := buildTSDBJobSummaries(map[string]*tsdbJobAgg{
		"empty": {jobID: "empty", executions: 1},
		"many":  {jobID: "many", executions: 10, durations: []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}},
	})
	require.Len(t, summaries, 2)
	assert.Equal(t, 0.0, summaries[0].MinDurationMs)

	// generateDurationSparkline with zero baseline average.
	assert.Equal(t, "• BASE", generateDurationSparkline([]float64{0, 0, 5}))
}
