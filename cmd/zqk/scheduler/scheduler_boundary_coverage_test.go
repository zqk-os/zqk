package scheduler

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/convergerollup"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type boundaryNonFlusherWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *boundaryNonFlusherWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *boundaryNonFlusherWriter) Write(p []byte) (int, error) { return w.body.Write(p) }
func (w *boundaryNonFlusherWriter) WriteHeader(code int)        { w.status = code }

type boundaryCancelFlusherWriter struct {
	header http.Header
	body   bytes.Buffer
	cancel context.CancelFunc
}

func (w *boundaryCancelFlusherWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *boundaryCancelFlusherWriter) Write(p []byte) (int, error) { return w.body.Write(p) }
func (w *boundaryCancelFlusherWriter) WriteHeader(int)             {}
func (w *boundaryCancelFlusherWriter) Flush() {
	if w.cancel != nil {
		w.cancel()
	}
}

type boundaryBufConn struct {
	bytes.Buffer
}

func (c *boundaryBufConn) Read([]byte) (int, error)         { return 0, errors.New("eof") }
func (c *boundaryBufConn) Close() error                     { return nil }
func (c *boundaryBufConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *boundaryBufConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *boundaryBufConn) SetDeadline(time.Time) error      { return nil }
func (c *boundaryBufConn) SetReadDeadline(time.Time) error  { return nil }
func (c *boundaryBufConn) SetWriteDeadline(time.Time) error { return nil }

type boundaryErrCloser struct{ err error }

func (c boundaryErrCloser) Close() error { return c.err }

func newBoundarySchedProj(t *testing.T) testkit.IsolatedTempProject {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)
	return proj
}

func newBoundarySchedProjWithStore(t *testing.T) (testkit.IsolatedTempProject, storagepkg.ObjectStorageProvider, *pkgctx.SecurityContext) {
	t.Helper()
	proj := newBoundarySchedProj(t)
	sp, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), proj.Root)
	require.NoError(t, err)
	return proj, sp, pkgctx.NewSystemSecurityContext()
}

func newBoundaryCapturedCmd(root string) (*cobra.Command, *bytes.Buffer) {
	cmd := &cobra.Command{Use: "test"}
	cli.AddCommonFlags(cmd)
	var buf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	return cmd, &buf
}

func newBoundaryWebDir(t *testing.T) (testkit.IsolatedTempProject, string) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	webDir := filepath.Join(proj.Root, "web")
	require.NoError(t, fileutil.EnsureDir(webDir))
	return proj, webDir
}

func runBoundaryIssuesBundleHealth(t *testing.T, root string) string {
	t.Helper()
	ibhCmd := NewIssuesBundleHealthCmd()
	var ibhBuf bytes.Buffer
	ibhCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &ibhBuf))
	cli.SetContext(ibhCmd, cli.ContextForProjectRoot(root))
	require.NoError(t, runIssuesBundleHealth(cli.ContextForProjectRoot(root), ibhCmd))
	return ibhBuf.String()
}

func TestBoundary_AutonomyInboxMuxAndCORS(t *testing.T) {
	proj, webDir := newBoundaryWebDir(t)
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(webDir, "index.html"), []byte("<html>ok</html>")))

	mux := buildAutonomyInboxMux(webDir, proj.Root, string(pkgctx.ProfileSystem))
	handler := buildAutonomyCorsHandler(mux)

	// Allowed CORS OPTIONS preflight.
	reqOpt := httptest.NewRequest(http.MethodOptions, "/api/intent", nil)
	reqOpt.Header.Set("Origin", "http://127.0.0.1:5173")
	recOpt := httptest.NewRecorder()
	handler.ServeHTTP(recOpt, reqOpt)
	assert.Equal(t, http.StatusNoContent, recOpt.Code)
	assert.Equal(t, "http://127.0.0.1:5173", recOpt.Header().Get("Access-Control-Allow-Origin"))

	// Disallowed CORS origin omits header.
	reqBad := httptest.NewRequest(http.MethodGet, "/", nil)
	reqBad.Header.Set("Origin", "https://evil.example")
	recBad := httptest.NewRecorder()
	handler.ServeHTTP(recBad, reqBad)
	assert.Equal(t, http.StatusOK, recBad.Code)
	assert.Empty(t, recBad.Header().Get("Access-Control-Allow-Origin"))

	// /api/intent GET -> error status (500 from transport wrapper), POST -> 501.
	recGet := httptest.NewRecorder()
	handler.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/intent", nil))
	assert.Equal(t, http.StatusInternalServerError, recGet.Code)

	recPost := httptest.NewRecorder()
	handler.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/api/intent", strings.NewReader("{}")))
	assert.Equal(t, http.StatusNotImplemented, recPost.Code)
	assert.Contains(t, recPost.Body.String(), "not_implemented")

	// /api/stream non-flusher -> 500.
	nf := &boundaryNonFlusherWriter{}
	mux.ServeHTTP(nf, httptest.NewRequest(http.MethodGet, "/api/stream", nil))
	assert.Equal(t, http.StatusInternalServerError, nf.status)

	// /api/stream flusher receives an SSE frame then exits on context cancel.
	streamCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cf := &boundaryCancelFlusherWriter{cancel: cancel}
	mux.ServeHTTP(cf, httptest.NewRequest(http.MethodGet, "/api/stream", nil).WithContext(streamCtx))
	assert.Contains(t, cf.body.String(), "data: ")
}

func TestBoundary_AutonomyTelemetryWSAndFrames(t *testing.T) {
	proj, webDir := newBoundaryWebDir(t)

	// Cross-origin WebSocket upgrade rejected.
	reqBadOrigin := httptest.NewRequest(http.MethodGet, routeTelemetryWS, nil)
	reqBadOrigin.Host = "127.0.0.1:5173"
	reqBadOrigin.Header.Set("Origin", "https://attacker.example")
	recBad := httptest.NewRecorder()
	_, err := upgradeToWebSocket(recBad, reqBadOrigin)
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, recBad.Code)

	// Non-hijacker rejected.
	reqNoHj := httptest.NewRequest(http.MethodGet, routeTelemetryWS, nil)
	_, err = upgradeToWebSocket(httptest.NewRecorder(), reqNoHj)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hijacking")

	// Frame lengths: small (<=125), medium (126..65535), large (>65535).
	for _, size := range []int{12, 256, 70000} {
		bc := &boundaryBufConn{}
		require.NoError(t, writeWebSocketTextFrame(bc, bytes.Repeat([]byte("a"), size)))
		assert.Equal(t, byte(wsOpcodeText), bc.Bytes()[0])
	}

	// End-to-end WebSocket upgrade + telemetry frame over httptest.NewServer.
	mux := buildAutonomyInboxMux(webDir, proj.Root, string(pkgctx.ProfileSystem))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	conn, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 2*time.Second)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(3*time.Second)))

	rawReq := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nOrigin: http://localhost:5173\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", routeTelemetryWS, srv.Listener.Addr().String())
	_, err = conn.Write([]byte(rawReq))
	require.NoError(t, err)

	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, statusLine, "101 Switching Protocols")
	for {
		hdr, rerr := br.ReadString('\n')
		require.NoError(t, rerr)
		if hdr == "\r\n" {
			break
		}
	}
	firstByte, err := br.ReadByte()
	require.NoError(t, err)
	assert.Equal(t, byte(wsOpcodeText), firstByte)
}

func TestBoundary_MaxWallDurationAndSignalExitTracking(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	profile := string(pkgctx.ProfileSystem)

	// Empty, invalid, and non-positive max wall durations return immediately without canceling.
	for _, raw := range []string{"", "not-a-duration", "-5s"} {
		t.Setenv(zqkenv.SchedulerMaxWallDuration().Name(), raw)
		ctx, cancel := context.WithCancel(context.Background())
		startMaxWallDurationWatcher(ctx, cancel, profile, nil)
		assert.NoError(t, ctx.Err())
		cancel()
	}

	// Valid short max wall duration cancels and invokes recordExit.
	t.Setenv(zqkenv.SchedulerMaxWallDuration().Name(), "15ms")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var recordedReason string
	startMaxWallDurationWatcher(ctx, cancel, profile, func(reason, _ string) {
		mu.Lock()
		recordedReason = reason
		mu.Unlock()
	})
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("max wall duration watcher did not cancel context")
	}
	mu.Lock()
	assert.Equal(t, "max_wall_duration", recordedReason)
	mu.Unlock()

	// prepareSchedulerSignalExitTracking + startInterruptSignalWatcher.
	cmd, capBuf := newBoundaryCapturedCmd(proj.Root)
	require.NotNil(t, capBuf)
	cmdCtx, cmdCancel := context.WithCancel(context.Background())
	cmd.SetContext(cmdCtx)
	recordExit, getCaught, interruptCtx := prepareSchedulerSignalExitTracking(cmd, proj.Root)
	assert.Empty(t, getCaught())

	watchCtx, watchCancel := context.WithCancel(context.Background())
	startInterruptSignalWatcher(watchCancel, interruptCtx, proj.Root, nil, profile, recordExit, getCaught)
	cmdCancel()
	select {
	case <-watchCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("interrupt watcher did not cancel context")
	}
	diag, err := schedpkg.ReadLastExitDiagnostic(proj.Root)
	require.NoError(t, err)
	require.NotNil(t, diag)
	assert.Equal(t, "context_cancelled", diag.Reason)
}

func TestBoundary_QAAuditorStorageAndUIServerHelpers(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	profile := string(pkgctx.ProfileSystem)
	logger := logging.GetLoggerFromProfile(profile)

	// ensureSchedulerStorageAndRPCPool with nil provider resolves from cache.
	sp, err := ensureSchedulerStorageAndRPCPool(proj.Root, nil, logger)
	require.NoError(t, err)
	require.NotNil(t, sp)

	// startSchedulerQAAuditorService with valid root and immediate cancel.
	ctx, cancel := context.WithCancel(context.Background())
	startSchedulerQAAuditorService(ctx, proj.Root, profile, sp, logger)
	cancel()

	// startSchedulerQAAuditorService with invalid WAL path hits early error branch.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(blockedRoot, paths.ProjectDataDir)))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(blockedRoot, paths.ProjectDataDir, "wal"), []byte("not-a-dir")))
	startSchedulerQAAuditorService(context.Background(), blockedRoot, profile, sp, logger)

	// startAutonomyInboxUIServer with empty root and root without web/ dir returns cleanly.
	startAutonomyInboxUIServer("", profile)
	startAutonomyInboxUIServer(proj.Root, profile)
}

func TestBoundary_ReportBackgroundStartAndStopInProcess(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// Not running path.
	cmdNotRunning, bufNotRunning := newBoundaryCapturedCmd(proj.Root)
	reportBackgroundDaemonStartResult(cmdNotRunning, proj.Root, "/fake/zqk")
	assert.Contains(t, bufNotRunning.String(), "may have exited")

	// Running path (write current PID into PID file).
	require.NoError(t, schedpkg.WritePIDFile(proj.Root))
	t.Cleanup(func() {
		require.NoError(t, schedpkg.RemovePIDFile(proj.Root))
	})
	cmdRunning, bufRunning := newBoundaryCapturedCmd(proj.Root)
	reportBackgroundDaemonStartResult(cmdRunning, proj.Root, "/fake/zqk")
	assert.Contains(t, bufRunning.String(), fmt.Sprintf("PID: %d", os.Getpid()))
	assert.Contains(t, bufRunning.String(), "Daemon binary: /fake/zqk")

	// stopInProcessScheduler: nil global scheduler -> false.
	t.Cleanup(schedpkg.WithGlobalSchedulerRollback())
	schedpkg.RegisterGlobalScheduler(nil)
	assert.False(t, stopInProcessScheduler(proj.Root, string(pkgctx.ProfileSystem)))

	// Registered global scheduler -> true + writes no-auto-restart file.
	sp, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), proj.Root)
	require.NoError(t, err)
	sched := schedpkg.NewSchedulerWithProjectRoot(sp, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), proj.Root, nil)
	schedConcrete, ok := sched.(*schedpkg.Scheduler)
	require.True(t, ok)
	schedpkg.RegisterGlobalScheduler(schedConcrete)
	assert.True(t, stopInProcessScheduler(proj.Root, string(pkgctx.ProfileSystem)))
}

func TestBoundary_DispatchExternalStopAndDaemonStdio(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	cliCtx := cli.ContextForProjectRoot(proj.Root)
	cmd, capBuf := newBoundaryCapturedCmd(proj.Root)
	require.NotNil(t, capBuf)
	st := &SchedulerStatus{ProjectRoot: proj.Root, Running: true, ProcessID: 999999}

	// Missing PID file -> errors across all 3 dispatch branches.
	_, err := dispatchExternalDaemonStopSignal(cliCtx, cmd, proj.Root, st, true, false, time.Second)
	require.Error(t, err)
	_, err = dispatchExternalDaemonStopSignal(cliCtx, cmd, proj.Root, st, false, true, 10*time.Millisecond)
	require.Error(t, err)
	_, err = dispatchExternalDaemonStopSignal(cliCtx, cmd, proj.Root, st, false, false, time.Second)
	require.Error(t, err)

	// SetupDaemonStdioRedirect with legacy scheduler-events.json migration + cleanup.
	schedDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerDir)
	require.NoError(t, fileutil.EnsureDir(schedDir))
	legacyPath := filepath.Join(schedDir, "scheduler-events.json")
	require.NoError(t, fileutil.WriteSecureFile(legacyPath, []byte(`{"event":"legacy"}`+"\n")))

	res := SetupDaemonStdioRedirect(proj.Root)
	require.NotNil(t, res.Cleanup)
	require.NotNil(t, res.CoordinatorWriter)
	res.Cleanup()
	assert.True(t, fileutil.Exists(filepath.Join(schedDir, "diagnostics.jsonl")))

	// Blocked daemon log dir returns empty result.
	blocked := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(blocked, paths.ProjectDataDir), []byte("file")))
	emptyRes := SetupDaemonStdioRedirect(blocked)
	assert.Nil(t, emptyRes.Cleanup)

	// closeStdioBestEffort handles nil and error closer.
	closeStdioBestEffort(nil, boundaryErrCloser{err: errors.New("close boom")})
}

func TestBoundary_HealthCheckStaleKeepAliveAndErrors(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	now := time.Now().UTC()

	// Direct stale keep-alive handler (table format).
	cmdTable, bufTable := newBoundaryCapturedCmd(proj.Root)
	err := handleHealthCheckStaleKeepAlive(cmdTable, logger, proj.Root, sp, sec, now, 2, now.Add(-10*time.Minute).Format(time.RFC3339), "10m0s")
	require.Error(t, err)
	var exitErr *healthCheckExitError
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 1, exitErr.ExitCode())
	assert.Contains(t, bufTable.String(), "keep_alive_stale")

	// Direct failHealthCheckError (JSON format).
	cmdJSON, bufJSON := newBoundaryCapturedCmd(proj.Root)
	require.NoError(t, cmdJSON.Flags().Set("format", "json"))
	err = failHealthCheckError(cmdJSON, 2, false, "unit_probe", "probe failure")
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 2, exitErr.ExitCode())
	assert.Contains(t, bufJSON.String(), `"unit_probe"`)

	// End-to-end runHealthCheck with alive PID + stale keep-alive timestamp (0 enabled timer jobs -> healthy).
	require.NoError(t, schedpkg.WritePIDFile(proj.Root))
	t.Cleanup(func() { require.NoError(t, schedpkg.RemovePIDFile(proj.Root)) })
	keepAlivePath := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerDir, "keep-alive")
	staleTS := now.Add(-10 * time.Minute).Format(time.RFC3339)
	require.NoError(t, fileutil.WriteSecureFile(keepAlivePath, []byte(staleTS)))

	hcCmd := NewHealthCheckCmd()
	var hcBuf bytes.Buffer
	hcCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &hcBuf))
	cli.SetContext(hcCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, runHealthCheck(hcCmd, nil))
	assert.Contains(t, hcBuf.String(), "no enabled timer jobs")
}

func TestBoundary_TestFailureAnalyzePipelineStages(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// buildPersistentTestFailureBacklogItem: long message truncation, dedup, cap at 3.
	now := time.Now().UTC()
	longErr := strings.Repeat("x", 240)
	stats := &TestFailureStats{
		TestName:      "TestFlakyAlpha",
		PackagePath:   "./pkg/sample",
		FailureCount:  4,
		FailureRate:   0.8,
		FirstSeen:     now.Add(-time.Hour),
		LastSeen:      now,
		ErrorMessages: []string{longErr, longErr, "err-two", "err-three", "err-four-dropped"},
	}
	item := buildPersistentTestFailureBacklogItem("ITEM-TEST-001", stats)
	desc := objects.GetString(item, objects.FieldKeyDescription)
	assert.Contains(t, desc, "...")
	assert.Contains(t, desc, "err-three")
	assert.NotContains(t, desc, "err-four-dropped")

	// stageIngestTestFailures: wrong payload, days suffix, standard duration, invalid durations.
	pctx := &pipeline.Context{Ctx: context.Background(), Outcome: map[string]any{}}
	_, err := stageIngestTestFailures(pctx, "wrong-type")
	require.Error(t, err)

	for _, tc := range []struct {
		since   string
		wantErr bool
	}{
		{since: "3d", wantErr: false},
		{since: "12h", wantErr: false},
		{since: "bad-d", wantErr: true},
		{since: "not-a-dur", wantErr: true},
	} {
		cmd := NewTestFailuresAnalyzeCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, cmd.Flags().Set("since", tc.since))
		_, serr := stageIngestTestFailures(pctx, &testFailureAnalysisPayload{cmd: cmd, cliCtx: cli.ContextForProjectRoot(proj.Root)})
		if tc.wantErr {
			require.Error(t, serr)
		} else {
			require.NoError(t, serr)
		}
	}

	// stageCreateBacklogItems: zero items, then createItems=true, then duplicate skip.
	emptyPayload := &testFailureAnalysisPayload{projectRoot: proj.Root, minFailures: 3, failureRateThreshold: 0.5}
	_, err = stageCreateBacklogItems(pctx, emptyPayload)
	require.NoError(t, err)
	assert.Contains(t, emptyPayload.outputBuf.String(), "No persistent test failures")

	createPayload := &testFailureAnalysisPayload{
		projectRoot:          proj.Root,
		minFailures:          3,
		failureRateThreshold: 0.5,
		createItems:          true,
		persistentFailures:   []*TestFailureStats{stats},
	}
	_, err = stageCreateBacklogItems(pctx, createPayload)
	require.NoError(t, err)
	assert.Contains(t, createPayload.outputBuf.String(), "Created")

	dupPayload := &testFailureAnalysisPayload{
		projectRoot:          proj.Root,
		minFailures:          3,
		failureRateThreshold: 0.5,
		createItems:          true,
		persistentFailures:   []*TestFailureStats{stats},
	}
	_, err = stageCreateBacklogItems(pctx, dupPayload)
	require.NoError(t, err)
	assert.Contains(t, dupPayload.outputBuf.String(), "Skipping")
}

func TestBoundary_ConvergenceFlagsTableAndFocusLines(t *testing.T) {
	// parseConvergenceMeasureFlags error & positional/env branches.
	makeMeasureCmd := func(use string) *cobra.Command {
		c := &cobra.Command{Use: use}
		cli.AddCommonFlags(c)
		c.Flags().Int("limit", 0, "")
		c.Flags().String("session-id", "", "")
		c.Flags().String("current-phase", "", "")
		c.Flags().String("flow-variant", "", "")
		c.Flags().Bool("persist-session", false, "")
		c.Flags().Bool("skip-session-context", false, "")
		c.Flags().Bool("stamp-tombstone", false, "")
		c.Flags().Bool("finalize-debrief", false, "")
		c.Flags().String("debrief-notes", "", "")
		c.Flags().String("debrief-notes-file", "", "")
		c.Flags().Bool("skip-rollup-gates", false, "")
		c.Flags().Bool("paste-ide", false, "")
		c.Flags().Bool("copy", false, "")
		c.Flags().String("attention-mode", "", "")
		return c
	}

	c1 := makeMeasureCmd("measure")
	opts, err := parseConvergenceMeasureFlags(c1, []string{"CVS-POS-01"})
	require.NoError(t, err)
	assert.Equal(t, "CVS-POS-01", opts.sessionID)
	assert.Equal(t, 500, opts.limit)

	t.Setenv("CONVERGENCE_SESSION_ID", "CVS-ENV-02")
	c2 := makeMeasureCmd("promotion-readiness")
	opts2, err := parseConvergenceMeasureFlags(c2, nil)
	require.NoError(t, err)
	assert.Equal(t, "CVS-ENV-02", opts2.sessionID)

	c3 := makeMeasureCmd("measure")
	require.NoError(t, c3.Flags().Set("persist-session", "true"))
	require.NoError(t, c3.Flags().Set("skip-session-context", "true"))
	_, err = parseConvergenceMeasureFlags(c3, nil)
	require.Error(t, err)

	c4 := makeMeasureCmd("measure")
	require.NoError(t, c4.Flags().Set("persist-session", "true"))
	_, err = parseConvergenceMeasureFlags(c4, nil)
	require.Error(t, err)

	c5 := makeMeasureCmd("measure")
	require.NoError(t, c5.Flags().Set("debrief-notes", "note text"))
	_, err = parseConvergenceMeasureFlags(c5, nil)
	require.Error(t, err)
}

func TestBoundary_RenderConvergenceTablePersistBranches(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	// renderTestFailuresConvergenceTable across persist outcomes & rollup fields.
	snap := &schedpkg.TestBundleConvergenceSnapshot{
		LinesInWindow:                   5,
		HealthWatermarkRFC3339:          "2026-12-20T00:00:00Z",
		DeltaAssessment:                 "trending_away",
		PrimaryMeasurementOutcome:       "measurement_yields_divergence",
		PrimaryMeasurementOutcomeDetail: "failing bundle",
		MeasurementOutcomeSchemaVersion: "v1",
		HadFailureInWindow:              true,
		FailingFingerprintsNow:          []string{"fp-pkg-a"},
		Heartbeat:                       &schedpkg.ConvergenceHeartbeat{MeasurementAgeSeconds: 30, Stale: false, StaleAfterSeconds: 300},
		SessionCompletionBlockedReasons: []string{"failing_bundles"},
		SessionCompletionNote:           "bundle red",
		NextActionHint:                  "fix test",
	}
	rollup := map[string]any{
		"rollup_status":               "blocked",
		"ready_for_parent_completion": false,
		"field_key_literals_gate":     map[string]any{"exit_code": 0, "script": "fk.sh"},
		"zqk_env_literals_gate":       map[string]any{"exit_code": 0, "script": "ze.sh"},
		"rollup_gates_skipped":        true,
		"evaluation_note":             "gates skipped in test",
	}
	for _, persist := range []*persistSessionOutcome{
		{Requested: true, Applied: true},
		{Requested: true, AuditAppended: true},
		{Requested: true, SkippedNoNewWatermark: true},
	} {
		cmd, buf := newBoundaryCapturedCmd(proj.Root)
		require.NoError(t, renderTestFailuresConvergenceTable(cmd, snap, rollup, persist, &convergenceMeasureFlags{sessionID: "CVS-TBL-01"}, "c2_measure", "default", nil, nil, nil, nil))
		assert.Contains(t, buf.String(), "fp-pkg-a")
		assert.Contains(t, buf.String(), "--persist-session:")
	}
}

func TestBoundary_BuildConvergenceFocusLinesMatrix(t *testing.T) {
	emptyCVS := map[string]any{}
	fullCVS := map[string]any{objects.FieldKeyDesiredEndState: "all green"}
	redSnap := &schedpkg.TestBundleConvergenceSnapshot{
		FailingFingerprintsNow:    []string{"fp-1"},
		ReadyForSessionCompletion: false,
	}
	notReadySnap := &schedpkg.TestBundleConvergenceSnapshot{ReadyForSessionCompletion: false}
	greenSnap := &schedpkg.TestBundleConvergenceSnapshot{ReadyForSessionCompletion: true}

	// Empty DES + blocked rollup + failing tests + session_behind.
	lines1 := buildConvergenceFocusLines(emptyCVS, redSnap, map[string]any{"rollup_status": "blocked", "blockers": []string{"b1"}}, true, "c2_measure", "session_behind")
	assert.GreaterOrEqual(t, len(lines1), 4)

	// Partial rollup (no blockers) + not ready (rfsRequired=false) + session_ahead (rfsRequired=false).
	lines2 := buildConvergenceFocusLines(fullCVS, notReadySnap, map[string]any{"rollup_status": "partial"}, false, "c5_exit", "session_ahead")
	assert.Contains(t, strings.Join(lines2, "\n"), "informative")

	// ready_for_review + not ready (rfsRequired=true) + session_ahead (rfsRequired=true).
	lines3 := buildConvergenceFocusLines(fullCVS, notReadySnap, map[string]any{"rollup_status": "ready_for_review"}, true, "c5_exit", "session_ahead")
	assert.Contains(t, strings.Join(lines3, "\n"), "ready_for_review")

	// unknown phase alignment with non-empty curPhase.
	lines4 := buildConvergenceFocusLines(fullCVS, greenSnap, map[string]any{"rollup_status": "satisfied"}, true, "c3_bad", "unknown")
	assert.Contains(t, strings.Join(lines4, "\n"), "alignment is **unknown**")

	// nil snap with satisfied rollup (rfsRequired=true and false).
	lines5 := buildConvergenceFocusLines(fullCVS, nil, map[string]any{"rollup_status": "satisfied"}, true, "c2", "aligned")
	assert.Contains(t, strings.Join(lines5, "\n"), "No health snapshot")
	lines6 := buildConvergenceFocusLines(fullCVS, nil, map[string]any{"rollup_status": "satisfied"}, false, "c2", "aligned")
	assert.Contains(t, strings.Join(lines6, "\n"), "optional targeted bundles")

	// All clear (rollupOK && bundlesOK) + fallback (no rollup).
	lines7 := buildConvergenceFocusLines(fullCVS, greenSnap, map[string]any{"rollup_status": "satisfied"}, true, "c5", "aligned")
	assert.Contains(t, strings.Join(lines7, "\n"), "Rollup and bundle-health gates look clear")
	lines8 := buildConvergenceFocusLines(fullCVS, greenSnap, nil, true, "c5", "aligned")
	assert.Contains(t, strings.Join(lines8, "\n"), "Desired end state")
}

func TestBoundary_LoadRollupChildSessionsBranches(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())

	createObj := func(obj map[string]any) {
		t.Helper()
		require.NoError(t, sp.Create(ctx, sec, obj))
	}

	// Cycle case: CVS-CYC-1 <-> CVS-CYC-2.
	createObj(map[string]any{
		objects.FieldKeyID: "CVS-CYC-1", objects.FieldKeyKind: objects.KindConvergenceSession,
		objects.FieldKeyTitle: "Cyc 1", objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyRelatedObjectRefs: []any{"CVS-CYC-2"},
	})
	createObj(map[string]any{
		objects.FieldKeyID: "CVS-CYC-2", objects.FieldKeyKind: objects.KindConvergenceSession,
		objects.FieldKeyTitle: "Cyc 2", objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyRelatedObjectRefs: []any{"CVS-CYC-1"},
	})

	cmd, capBuf := newBoundaryCapturedCmd(proj.Root)
	require.NotNil(t, capBuf)
	cycOut, err := loadRollupChildSessions(cmd, "CVS-CYC-1", 5)
	require.NoError(t, err)
	require.Len(t, cycOut, 1)
	assert.Equal(t, objects.ObjectStatusError, cycOut[0].Status)

	// Mixed children: active CVS, missing CVS, non-CVS ref ignored, maxChildren cap.
	createObj(map[string]any{
		objects.FieldKeyID: "CVS-CH-ACT", objects.FieldKeyKind: objects.KindConvergenceSession,
		objects.FieldKeyTitle: "Active Child", objects.FieldKeyStatus: objects.ObjectStatusActive,
	})
	createObj(map[string]any{
		objects.FieldKeyID: "CVS-PARENT-1", objects.FieldKeyKind: objects.KindConvergenceSession,
		objects.FieldKeyTitle: "Parent", objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyRelatedObjectRefs: []any{"NON-CVS-1", "CVS-CH-ACT", "CVS-MISSING-99", "CVS-EXTRA-CAP"},
	})

	out, err := loadRollupChildSessions(cmd, "CVS-PARENT-1", 2)
	require.NoError(t, err)
	require.Len(t, out, 3)
	assert.Equal(t, []string{"child_status_active"}, out[0].Blockers)
	assert.Equal(t, objects.ObjectStatusError, out[1].Status)
	assert.Equal(t, []string{"max_child_sessions_reached"}, out[2].Blockers)
	assert.Equal(t, convergerollup.ChildSessionInput{ID: "CVS-EXTRA-CAP", Status: objects.ObjectStatusCancelled, Blockers: []string{"max_child_sessions_reached"}}, out[2])
}

func TestBoundary_CriteriaEvidenceAndIssuesBundleHealth(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// gatherLatestCriteriaEvidence with []string refs, ignored rows, and out-of-order timestamps.
	rows := []map[string]any{
		{schedpkg.KeyEventType: "other_event"},
		{schedpkg.KeyEventType: schedpkg.KeyEventTypeCriteriaVerificationEvidence},
		{schedpkg.KeyEventType: schedpkg.KeyEventTypeCriteriaVerificationEvidence, objects.FieldKeyCriteriaRefs: []string{"NOT-CRIT"}},
		{schedpkg.KeyEventType: schedpkg.KeyEventTypeCriteriaVerificationEvidence, objects.FieldKeyCriteriaRefs: []string{"CRIT-BND-1"}, schedpkg.KeyTimestamp: "2026-12-20T10:00:00Z", schedpkg.KeyCriteriaVerificationSatisfied: true},
		{schedpkg.KeyEventType: schedpkg.KeyEventTypeCriteriaVerificationEvidence, objects.FieldKeyCriteriaRefs: []string{"CRIT-BND-1"}, schedpkg.KeyTimestamp: "2026-12-20T09:00:00Z", schedpkg.KeyCriteriaVerificationSatisfied: false},
	}
	got := gatherLatestCriteriaEvidence(rows)
	require.Contains(t, got, "CRIT-BND-1")
	assert.Equal(t, true, got["CRIT-BND-1"][schedpkg.KeyCriteriaVerificationSatisfied])

	// runCriteriaEvidence: missing file -> empty window -> dry-run -> apply with missing criteria.
	evCmd := NewTestFailuresCriteriaEvidenceCmd()
	var evBuf bytes.Buffer
	evCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &evBuf))
	cli.SetContext(evCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, runCriteriaEvidence(cli.ContextForProjectRoot(proj.Root), evCmd))
	assert.Contains(t, evBuf.String(), "No test-bundle events file yet")

	evPath := schedpkg.TestBundlesEventsFilePath(proj.Root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(evPath)))
	require.NoError(t, fileutil.WriteSecureFile(evPath, []byte(`{"event_type":"unrelated"}`+"\n")))
	evBuf.Reset()
	require.NoError(t, runCriteriaEvidence(cli.ContextForProjectRoot(proj.Root), evCmd))
	assert.Contains(t, evBuf.String(), "no criteria_verification_evidence lines")

	evLine, err := json.Marshal(map[string]any{
		schedpkg.KeyEventType:                     schedpkg.KeyEventTypeCriteriaVerificationEvidence,
		objects.FieldKeyCriteriaRefs:              []string{"CRIT-MISSING-1"},
		schedpkg.KeyCriteriaVerificationSatisfied: true,
		schedpkg.KeyJobID:                         "SCH-BND-1",
		schedpkg.KeyBundleCommandFingerprint:      "fp-bnd",
		schedpkg.KeyTimestamp:                     "2026-12-20T10:00:00Z",
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(evPath, append(evLine, '\n')))
	require.NoError(t, evCmd.Flags().Set("apply", "true"))
	require.NoError(t, evCmd.Flags().Set("dry-run", "true"))
	evBuf.Reset()
	require.NoError(t, runCriteriaEvidence(cli.ContextForProjectRoot(proj.Root), evCmd))
	assert.Contains(t, evBuf.String(), "Dry-run")

	require.NoError(t, evCmd.Flags().Set("dry-run", "false"))
	evBuf.Reset()
	require.NoError(t, runCriteriaEvidence(cli.ContextForProjectRoot(proj.Root), evCmd))
	assert.Contains(t, evBuf.String(), "Failures:")

	// runIssuesBundleHealth: missing health file + populated issues with health.jsonl.
	assert.Contains(t, runBoundaryIssuesBundleHealth(t, proj.Root), "health.jsonl not found")
}

func TestBoundary_WaitVerifyJobAndAgentPromptLogWriters(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// runWait: empty job ID and pre-canceled context.
	waitCmd := NewWaitCmd()
	cli.SetContext(waitCmd, cli.ContextForProjectRoot(proj.Root))
	require.ErrorIs(t, runWait(waitCmd, []string{"  "}), ErrJobNotFound)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	waitCmd.SetContext(canceledCtx)
	err := runWait(waitCmd, []string{"SCH-BND-WAIT-1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "canceled")

	// verifySchedulerJobExists fallback provider error branch + missing job error.
	origProvider := waitFileObjectStorageProvider
	t.Cleanup(func() { waitFileObjectStorageProvider = origProvider })
	waitFileObjectStorageProvider = func(string, ...*storagepkg.FileObjectStorageOptions) (*storagepkg.FileObjectStorage, error) {
		return nil, errors.New("storage init unavailable")
	}
	brokenRoot := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(brokenRoot, paths.ProjectDataDir), []byte("not-a-dir")))
	t.Setenv(zqkenv.ProjectRoot().Name(), brokenRoot)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	bareCmd := &cobra.Command{Use: "wait"}
	require.NoError(t, verifySchedulerJobExists(context.Background(), bareCmd, proj.Root, "SCH-BND-ANY"))

	waitFileObjectStorageProvider = origProvider
	err = verifySchedulerJobExists(context.Background(), bareCmd, proj.Root, "SCH-NONEXISTENT-999")
	require.ErrorIs(t, err, storagepkg.ErrObjectNotFound)

	// appendAgentPromptRunJSONL & appendAgentPromptIDEKeystrokeLog (valid + nil/blocked error branches).
	appendAgentPromptRunJSONL(proj.Root, nil)
	appendAgentPromptRunJSONL(proj.Root, map[string]any{
		outcomeAgentPromptSessionID:     "CVS-BND-LOG",
		outcomeAgentPromptMarkdownBytes: 42,
		outcomeAgentPromptDeliverMode:   agentPromptDeliverNone,
		outcomeAgentPromptComplete:      true,
	})
	assert.True(t, fileutil.Exists(agentPromptRunsJSONLPath(proj.Root)))

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	appendAgentPromptIDEKeystrokeLog(logger, proj.Root, "clipboard_ready", "ok")
	assert.True(t, fileutil.Exists(agentPromptIDEKeystrokeLogPath(proj.Root)))

	// Blocked logs directory exercises mkdir-failed warning branch.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("blocked")))
	appendAgentPromptRunJSONL(blockedRoot, map[string]any{outcomeAgentPromptSessionID: "CVS-BLOCKED"})
	appendAgentPromptIDEKeystrokeLog(logger, blockedRoot, "clipboard_ready", "blocked")
}

func TestBoundary_HistoryActivitySubmitAndIssuesHelpers(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	// fetchAuditEventResult: useCache=true path and deadline-exceeded error path.
	jhc := &JobHistoryContext{
		ProjectRoot:     proj.Root,
		StorageProvider: sp,
		SecCtx:          sec,
		Limit:           10,
	}
	resCache, err := fetchAuditEventResult(context.Background(), jhc, true, []string{"AUD-MISSING-1"}, nil)
	require.NoError(t, err)
	assert.Empty(t, resCache.Objects)

	expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err = fetchAuditEventResult(expiredCtx, jhc, false, nil, map[string]any{})
	if err != nil {
		assert.Contains(t, err.Error(), "query")
	}

	// loadActivityFromAuditEvents with JobIDFilter and large limit clamp.
	actCtx := &ActivityContext{
		ProjectRoot:     proj.Root,
		StorageProvider: sp,
		SecCtx:          sec,
		JobIDFilter:     "SCH-FILTER-1",
		Limit:           2000,
	}
	actRes, err := loadActivityFromAuditEvents(actCtx, 5*time.Second)
	require.NoError(t, err)
	assert.NotNil(t, actRes)
}

func TestBoundary_SubmitCollisionAndIssuesCommands(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	// createAndTriggerNewSubmitJob with workdir + retryCount + collision retry.
	cmd, buf := newBoundaryCapturedCmd(proj.Root)
	opts := &submitJobOptions{
		command:       "echo",
		commandArgs:   []string{"hello"},
		timeout:       60,
		workdir:       proj.Root,
		retryCount:    2,
		retryDelay:    5,
		jobID:         "SCH-BND-SUB-1",
		executionMode: submitExecutionModeOneTime,
	}
	jobData := map[string]any{
		objects.FieldKeyID:                 opts.jobID,
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeyTitle:              "Boundary submit job",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyEnabled:            true,
		objects.FieldKeyJobType:            "run_wrapper",
		objects.FieldKeyTriggerType:        "immediate",
		objects.FieldKeyScheduleExpression: "",
		objects.FieldKeyOriginProject:      submitOriginProject,
		objects.FieldKeyOriginSystem:       submitOriginSystem,
	}
	require.NoError(t, createAndTriggerNewSubmitJob(pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext()), sec, sp, cmd, proj.Root, opts, jobData))
	assert.Contains(t, buf.String(), "Retries: 2")
	// Second submit with same ID triggers collision retry branch.
	buf.Reset()
	require.NoError(t, createAndTriggerNewSubmitJob(pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext()), sec, sp, cmd, proj.Root, opts, jobData))
	assert.Contains(t, buf.String(), "Job submitted:")

	// runIssues and runClearIssues with empty and populated issues.
	issCmd := NewIssuesCmd()
	var issBuf bytes.Buffer
	issCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &issBuf))
	cli.SetContext(issCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, runIssues(issCmd, nil))
	assert.Contains(t, issBuf.String(), "Issues: none")

	clrCmd := NewClearIssuesCmd()
	var clrBuf bytes.Buffer
	clrCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &clrBuf))
	cli.SetContext(clrCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, runClearIssues(clrCmd, nil))
	assert.Contains(t, clrBuf.String(), "cleared successfully")
}

func TestBoundary_SkipWindowStateAndDaemonHelpers(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// Skip-window validation errors and full set -> status -> clear cycle.
	runSW := func(args ...string) (string, error) {
		t.Helper()
		cmd := NewSkipWindowCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		cmd.SetArgs(args)
		err := cmd.Execute()
		return buf.String(), err
	}
	_, err := runSW("set", "--for", "1h", "--until", time.Now().UTC().Add(time.Hour).Format(time.RFC3339), "--match-all")
	require.Error(t, err)
	_, err = runSW("set", "--for", "not-a-dur", "--match-all")
	require.Error(t, err)
	_, err = runSW("set", "--until", "bad-ts", "--match-all")
	require.Error(t, err)
	_, err = runSW("set", "--match-all")
	require.Error(t, err)
	_, err = runSW("set", "--until", time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), "--match-all")
	require.Error(t, err)
	_, err = runSW("set", "--for", "1h")
	require.Error(t, err)

	outSet, err := runSW("set", "--for", "1h", "--match-all")
	require.NoError(t, err)
	assert.Contains(t, outSet, "skip_window active")
	outStatus, err := runSW("status")
	require.NoError(t, err)
	assert.Contains(t, outStatus, "match_all: true")
	outClear, err := runSW("clear")
	require.NoError(t, err)
	assert.Contains(t, outClear, "cleared")
	outEmpty, err := runSW("status")
	require.NoError(t, err)
	assert.Contains(t, outEmpty, "no active skip_window")

	// runState with --migrate and JSON output.
	for _, args := range [][]string{{"--migrate"}, {"--format", "json"}, {}} {
		stCmd := NewStateCmd()
		cli.AddCommonFlags(stCmd)
		var stBuf bytes.Buffer
		stCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &stBuf))
		cli.SetContext(stCmd, cli.ContextForProjectRoot(proj.Root))
		stCmd.SetArgs(args)
		require.NoError(t, stCmd.Execute())
		assert.NotEmpty(t, stBuf.String())
	}
}

func TestBoundary_RecordCVSRunAndDaemonStartGuards(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// StartSchedulerDaemonForRoot returns nil immediately when already running (current PID).
	require.NoError(t, schedpkg.WritePIDFile(proj.Root))
	t.Cleanup(func() { require.NoError(t, schedpkg.RemovePIDFile(proj.Root)) })
	require.NoError(t, StartSchedulerDaemonForRoot(proj.Root))

	// startSchedulerInBackground rejects root without brand settings.
	cmd, capBuf := newBoundaryCapturedCmd("")
	require.NotNil(t, capBuf)
	require.Error(t, startSchedulerInBackground(cli.ContextForProjectRoot(t.TempDir()), cmd))

	// runRecordCvsOrchestrateRun across empty stdin, invalid JSON, bad schema dry-run, valid dry-run, and real write.
	feedStdin := func(input string, args ...string) error {
		t.Helper()
		r, w, pipeErr := os.Pipe()
		require.NoError(t, pipeErr)
		origStdin := os.Stdin
		os.Stdin = r
		t.Cleanup(func() { os.Stdin = origStdin })
		_, wErr := w.WriteString(input)
		require.NoError(t, wErr)
		require.NoError(t, w.Close())
		recCmd := NewRecordCvsOrchestrateRunCmd()
		cli.SetContext(recCmd, cli.ContextForProjectRoot(proj.Root))
		recCmd.SetArgs(args)
		err := recCmd.Execute()
		require.NoError(t, r.Close())
		os.Stdin = origStdin
		return err
	}
	require.Error(t, feedStdin("   "))
	require.Error(t, feedStdin("{not-json"))
	require.Error(t, feedStdin(`{"schema_version":"wrong"}`, "--dry-run"))
	validJSON := fmt.Sprintf(`{"schema_version":%q,"session_id":"CVS-BND-1","ts":"2026-12-20T00:00:00Z"}`, schedpkg.CVSOrchestrateRunSchemaVersion)
	require.NoError(t, feedStdin(validJSON, "--dry-run"))
	jsonlOut := filepath.Join(proj.Root, paths.ProjectDataDir, paths.LogsDir, "cvs_orch_boundary.jsonl")
	require.NoError(t, feedStdin(validJSON, "--jsonl-path", jsonlOut))
	assert.True(t, fileutil.Exists(jsonlOut))
}

func TestBoundary_ChildIdleWatchdogAndServiceUnauthorized(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)
	require.NotNil(t, sec)

	// startChildIdleWatchdog: start and cancel immediately (zero sleep).
	t.Cleanup(schedpkg.WithGlobalSchedulerRollback())
	sched := schedpkg.NewSchedulerWithProjectRoot(sp, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), proj.Root, nil)
	ctx, cancel := context.WithCancel(context.Background())
	startChildIdleWatchdog(ctx, cancel, string(pkgctx.ProfileSystem), sched, nil)
	cancel()

	// captureDiagnostics direct call into temp dir.
	diagDir := filepath.Join(t.TempDir(), "diag")
	require.NoError(t, captureDiagnostics(diagDir, "boundary_probe"))

	// Service subcommands reject unauthorized caller cleanly without touching host OS services.
	t.Setenv(zqkenv.TestBypassAuth().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.APIKey().Name(), "")
	for _, sub := range []string{"install", "start", "stop", "restart", "uninstall", "gc", "rebind"} {
		svcCmd := NewServiceCmd()
		var buf bytes.Buffer
		svcCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		svcCmd.SetArgs([]string{sub, "--root", proj.Root})
		require.Error(t, svcCmd.Execute(), "expected unauthorized error for service %s", sub)
	}
}

func writeStubDaemonBinary(t *testing.T, root string) string {
	t.Helper()
	binDir := filepath.Join(root, "bin")
	require.NoError(t, fileutil.EnsureDir(binDir))
	binPath := filepath.Join(binDir, "zqk")
	require.NoError(t, fileutil.WriteFile(binPath, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	return binPath
}

func TestBoundary_Wave2_DaemonBackgroundAndRootStart(t *testing.T) {
	proj := newBoundarySchedProj(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(zqkenv.SessionID().Name(), "sess-boundary-wave2")
	writeStubDaemonBinary(t, proj.Root)

	// StartSchedulerDaemonForRoot spawns stub binary and returns immediately.
	require.NoError(t, StartSchedulerDaemonForRoot(proj.Root))

	// startSchedulerInBackground spawns stub binary and cancels cleanly on short context.
	cmd := NewStartCmd()
	var out bytes.Buffer
	shortCtx, cancel := context.WithTimeout(pkgctx.WithCommandOutputWriter(context.Background(), &out), 25*time.Millisecond)
	defer cancel()
	cmd.SetContext(shortCtx)
	cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, cmd.Flags().Set("minimal", "true"))
	cmd.Flags().String("test-id", "bnd-bg-1", "")
	err := startSchedulerInBackground(cli.ContextForProjectRoot(proj.Root), cmd)
	assert.True(t, err == nil || errors.Is(err, context.DeadlineExceeded))

	// Non-existent daemon binary exercises spawn error cleanup path directly.
	badCmd := execwrap.Command(filepath.Join(t.TempDir(), "missing-daemon-bin"))
	_, spawnErr := spawnConfiguredSchedulerDaemon(badCmd, proj.Root, "boundary", "spawn failed")
	require.Error(t, spawnErr)

	// Missing brand settings fails cleanly.
	bareDir := t.TempDir()
	require.Error(t, startSchedulerInBackground(cli.ContextForProjectRoot(bareDir), NewStartCmd()))
}

func TestBoundary_Wave2_RestartForeignLockAndServiceList(t *testing.T) {
	proj := newBoundarySchedProj(t)
	t.Setenv("HOME", t.TempDir())

	// Foreign lock file cleanup in handleAlreadyStoppedScheduler.
	lockPath := singleton.LockFilePath(proj.Root, "scheduler")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(lockPath)))
	foreignLock := fmt.Sprintf(`{"pid":999999,"project_root":%q}`, filepath.Join(t.TempDir(), "other-proj"))
	require.NoError(t, fileutil.WriteSecureFile(lockPath, []byte(foreignLock)))
	var out bytes.Buffer
	stopCmd := NewStopCmd()
	stopCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	require.NoError(t, handleAlreadyStoppedScheduler(cli.ContextForProjectRoot(proj.Root), stopCmd, proj.Root))
	assert.Contains(t, out.String(), "already stopped")

	// stopHostServiceIfRegistered on empty and unregistered root.
	stopHostServiceIfRegistered("")
	stopHostServiceIfRegistered(proj.Root)

	// runRestart: nil ctx error, then valid root with stub binary + short ctx.
	require.Error(t, runRestart(&cobra.Command{}, nil))
	writeStubDaemonBinary(t, proj.Root)
	restartCmd := NewRestartCmd()
	shortCtx, cancel := context.WithTimeout(pkgctx.WithCommandOutputWriter(context.Background(), &out), 25*time.Millisecond)
	defer cancel()
	restartCmd.SetContext(shortCtx)
	cli.SetContext(restartCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, restartCmd.Flags().Set("force", "true"))
	rErr := runRestart(restartCmd, nil)
	assert.True(t, rErr == nil || errors.Is(rErr, context.DeadlineExceeded))

	// runSchedulerServiceList default and --orphans.
	for _, extra := range [][]string{{"list"}, {"list", "--orphans"}} {
		svcCmd := NewServiceCmd()
		var buf bytes.Buffer
		svcCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		svcCmd.SetArgs(extra)
		require.NoError(t, svcCmd.Execute())
		assert.Contains(t, buf.String(), "[")
	}
}

func TestBoundary_Wave2_ConvergenceMeasurePersistAndFormats(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	cvsID := "CVS-BND-W2-1"
	require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
		objects.FieldKeyID:              cvsID,
		objects.FieldKeyKind:            objects.KindConvergenceSession,
		objects.FieldKeyTitle:           "Boundary convergence session",
		objects.FieldKeyStatus:          "active",
		objects.FieldKeyCurrentPhase:    "c2_triage",
		objects.FieldKeyHypothesis:      "Fix boundary coverage",
		objects.FieldKeyDesiredEndState: "All targets green",
		"outcome_character":             "expected",
	}))
	healthPath := schedpkg.TestBundlesHealthFilePath(proj.Root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	nowTS := time.Now().UTC().Format(time.RFC3339)
	hLine := fmt.Sprintf(`{"timestamp":%q,"job_id":"SCH-run-w2","test_outcome":"pass","bundle_command_fingerprint":"fp-w2"}`+"\n", nowTS)
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(hLine)))

	runMeasure := func(args ...string) (string, error) {
		t.Helper()
		rootCmd := NewSchedulerConvergenceCmd()
		sub, _, findErr := rootCmd.Find([]string{"measure"})
		require.NoError(t, findErr)
		if sub.Flags().Lookup("format") == nil {
			sub.Flags().String("format", "table", "")
		}
		var buf bytes.Buffer
		sub.SetOut(&buf)
		sub.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		cli.SetContext(sub, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, sub.Flags().Parse(args))
		err := runTestFailuresConvergenceWithArgs(cli.ContextForProjectRoot(proj.Root), sub, nil)
		return buf.String(), err
	}
	for _, fm := range []string{"json", "yaml", "table"} {
		got, mErr := runMeasure("--format", fm, "--session-id", cvsID)
		require.NoError(t, mErr)
		assert.NotEmpty(t, got)
	}
	// First persist applies object_update_body; second hits duplicate-watermark audit append.
	_, err := runMeasure("--format", "json", "--session-id", cvsID, "--persist-session")
	require.NoError(t, err)
	_, err = runMeasure("--format", "json", "--session-id", cvsID, "--persist-session")
	require.NoError(t, err)
	_, err = runMeasure("--format", "json", "--session-id", "CVS-DOES-NOT-EXIST")
	require.Error(t, err)
}

func TestBoundary_Wave2_TestFailuresListMergeAndConfigCmd(t *testing.T) {
	proj := newBoundarySchedProj(t)
	nowTS := time.Now().UTC().Format(time.RFC3339)

	// Empty logs prints friendly message.
	listCmdEmpty := NewTestFailuresCmd()
	var emptyBuf bytes.Buffer
	listCmdEmpty.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &emptyBuf))
	cli.SetContext(listCmdEmpty, cli.ContextForProjectRoot(proj.Root))
	listCmdEmpty.SetArgs([]string{"list"})
	require.NoError(t, listCmdEmpty.Execute())
	assert.Contains(t, emptyBuf.String(), "No test logs found")

	// Populate callback log, scheduler exec log, and health.jsonl.
	cbDir := filepath.Join(proj.Root, paths.ProjectDataDir, "callbacks")
	require.NoError(t, fileutil.EnsureDir(cbDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(cbDir, "cb.jsonl"), []byte(
		fmt.Sprintf(`{"timestamp":%q,"test_failures":["github.com/zqk-os/zqk/pkg/foo.TestCB"]}`+"\n", nowTS),
	)))
	schedLogDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.LogsDir, paths.SchedulerJobLogsSubdir)
	require.NoError(t, fileutil.EnsureDir(schedLogDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(schedLogDir, "j1.log"), []byte(
		fmt.Sprintf(`{"timestamp":%q,"event_type":"failed","output":"--- FAIL: TestExecFail (0.00s)\nFAIL\tgithub.com/zqk-os/zqk/pkg/bar\t0.1s\n"}`+"\n", nowTS),
	)))
	healthPath := schedpkg.TestBundlesHealthFilePath(proj.Root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(
		fmt.Sprintf(`{"timestamp":%q,"event_type":"failed","job_id":"SCH-1","test_failures":["github.com/zqk-os/zqk/pkg/baz.TestOne","TestTwo"],"command":"go test ./pkg/baz"}`+"\n", nowTS),
	)))
	listCmd := NewTestFailuresCmd()
	var listBuf bytes.Buffer
	listCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &listBuf))
	cli.SetContext(listCmd, cli.ContextForProjectRoot(proj.Root))
	listCmd.SetArgs([]string{"list", "--limit", "5"})
	require.NoError(t, listCmd.Execute())
	assert.NotEmpty(t, listBuf.String())

	// runConfig: read, --jobs-paused, --no-jobs-paused, and conflicting flags error.
	for _, args := range [][]string{{"--format", "json"}, {"--jobs-paused", "--format", "json"}, {"--no-jobs-paused", "--format", "json"}} {
		cfgCmd := NewConfigCmd()
		cli.AddCommonFlags(cfgCmd)
		var buf bytes.Buffer
		cfgCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		cli.SetContext(cfgCmd, cli.ContextForProjectRoot(proj.Root))
		cfgCmd.SetArgs(args)
		require.NoError(t, cfgCmd.Execute())
		assert.Contains(t, buf.String(), "jobs_paused")
	}
	badCfg := NewConfigCmd()
	cli.SetContext(badCfg, cli.ContextForProjectRoot(proj.Root))
	badCfg.SetArgs([]string{"--jobs-paused", "--no-jobs-paused"})
	require.Error(t, badCfg.Execute())
}

func TestBoundary_Wave2_StatusTriggerActivityAndNestCommands(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	// showSchedulerStatus across not-running with exit diagnostic, JSON, YAML, and table.
	require.NoError(t, schedpkg.AppendExitDiagnostic(proj.Root, schedpkg.NewExitDiagnosticRecord("shutdown", "SIGTERM", time.Now().Add(-time.Minute))))
	for _, fm := range []string{"table", "json", "yaml"} {
		stCmd := NewStatusCmd()
		cli.AddCommonFlags(stCmd)
		var buf bytes.Buffer
		stCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		cli.SetContext(stCmd, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, stCmd.Flags().Set("format", fm))
		require.NoError(t, showSchedulerStatus(stCmd))
		assert.NotEmpty(t, buf.String())
	}

	// triggerJob when scheduler is not running fails cleanly.
	trCmd := NewTriggerCmd()
	var trBuf bytes.Buffer
	trCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &trBuf))
	cli.SetContext(trCmd, cli.ContextForProjectRoot(proj.Root))
	require.Error(t, triggerJob(cli.ContextForProjectRoot(proj.Root), trCmd, "SCH-MISSING-1"))

	// runActivity: table run + JSON run.
	actCmd := NewActivityCmd()
	cli.AddCommonFlags(actCmd)
	var actBuf bytes.Buffer
	actCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &actBuf))
	cli.SetContext(actCmd, cli.ContextForProjectRoot(proj.Root))
	actCmd.SetArgs([]string{"--format", "json"})
	require.NoError(t, actCmd.Execute())

	// RunConvergenceNestSpawn (missing flags error, then spawn + status).
	parentID := "CVS-NEST-PARENT-1"
	require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
		objects.FieldKeyID:              parentID,
		objects.FieldKeyKind:            objects.KindConvergenceSession,
		objects.FieldKeyTitle:           "Parent nest session",
		objects.FieldKeyStatus:          "active",
		objects.FieldKeyCurrentPhase:    "c1_scope",
		objects.FieldKeyHypothesis:      "Parent hyp",
		objects.FieldKeyDesiredEndState: "Parent done",
		"outcome_character":             "expected",
	}))
	spawnErrCmd := NewSchedulerConvergenceCmd()
	cli.SetContext(spawnErrCmd, cli.ContextForProjectRoot(proj.Root))
	spawnErrCmd.SetArgs([]string{"nest-spawn", "--parent-session-id", parentID})
	require.Error(t, spawnErrCmd.Execute())

	spawnCmd := NewSchedulerConvergenceCmd()
	if spawnCmd.PersistentFlags().Lookup("format") == nil {
		spawnCmd.PersistentFlags().String("format", "table", "")
	}
	var spBuf bytes.Buffer
	spawnCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &spBuf))
	cli.SetContext(spawnCmd, cli.ContextForProjectRoot(proj.Root))
	spawnCmd.SetArgs([]string{"nest-spawn", "--parent-session-id", parentID, "--title", "Child", "--hypothesis", "H", "--desired-end-state", "D", "--format", "json"})
	require.NoError(t, spawnCmd.Execute())
	assert.Contains(t, spBuf.String(), `"spawned": true`)

	nestStCmd := NewSchedulerConvergenceCmd()
	if nestStCmd.PersistentFlags().Lookup("format") == nil {
		nestStCmd.PersistentFlags().String("format", "table", "")
	}
	var nsBuf bytes.Buffer
	nestStCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &nsBuf))
	cli.SetContext(nestStCmd, cli.ContextForProjectRoot(proj.Root))
	nestStCmd.SetArgs([]string{"nest-status", "--parent-session-id", parentID, "--format", "json"})
	require.NoError(t, nestStCmd.Execute())
	assert.Contains(t, nsBuf.String(), parentID)
}

func TestBoundary_Wave2_SubmitAndUSR1DumpWatcher(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// runSubmit validation error and real job submission.
	require.Error(t, runSubmit(&cobra.Command{}, nil))

	subCmd := NewSubmitCmd()
	cli.AddCommonFlags(subCmd)
	var subBuf bytes.Buffer
	subCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &subBuf))
	cli.SetContext(subCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, subCmd.Flags().Set("id", "SCH-BND-SUB-1"))
	require.NoError(t, subCmd.Flags().Set("execution-mode", "reusable"))
	require.NoError(t, subCmd.Flags().Set("max-runtime", "30"))
	require.NoError(t, subCmd.Flags().Set("format", "json"))
	// Submit creates the job in storage (trigger queue may note daemon not running or enqueue cleanly).
	subErr := runSubmit(subCmd, []string{"echo", "boundary"})
	if subErr != nil {
		assert.NotContains(t, subErr.Error(), "timed out")
	}

	// startUSR1DumpWatcher captures diagnostics on SIGUSR1 deterministically without fixed sleeps.
	sp, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), proj.Root)
	require.NoError(t, err)
	watcherCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startUSR1DumpWatcher(watcherCtx, proj.Root, sp, string(pkgctx.ProfileSystem))
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGUSR1))
	diagDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerDir, schedulerDiagnosticsDirName)
	require.Eventually(t, func() bool {
		entries, rErr := fileutil.ReadDir(diagDir)
		return rErr == nil && len(entries) > 0
	}, 45*time.Second, 50*time.Millisecond)
	cancel()
}

func TestBoundary_Wave2_IssuesBundleHealthRowsAndStateMigrate(t *testing.T) {
	proj := newBoundarySchedProj(t)
	nowTS := time.Now().UTC().Format(time.RFC3339)

	// Write open issue + matching health.jsonl row to cover full row rendering.
	issuesPath := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerDir, "issues.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(issuesPath)))
	issuesJSON := fmt.Sprintf(`{"status":"issues","issues":[{"job_id":"SCH-run-iss-1","job_type":"run_wrapper","recorded_at":%q,"summary":"failed test"}]}`, nowTS)
	require.NoError(t, fileutil.WriteSecureFile(issuesPath, []byte(issuesJSON)))
	healthPath := schedpkg.TestBundlesHealthFilePath(proj.Root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	healthLine := fmt.Sprintf(`{"timestamp":%q,"job_id":"SCH-run-iss-1","test_outcome":"fail","bundle_command_fingerprint":"fp-iss-1"}`+"\n", nowTS)
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(healthLine)))

	ibhOut := runBoundaryIssuesBundleHealth(t, proj.Root)
	assert.Contains(t, ibhOut, "SCH-run-iss-1")
	assert.Contains(t, ibhOut, "fp-iss-1")

	// runState --migrate + table summary.
	for _, args := range [][]string{{"--migrate"}, {"--stale-after", "5m"}} {
		stCmd := NewStateCmd()
		cli.AddCommonFlags(stCmd)
		var stBuf bytes.Buffer
		stCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &stBuf))
		cli.SetContext(stCmd, cli.ContextForProjectRoot(proj.Root))
		stCmd.SetArgs(args)
		require.NoError(t, stCmd.Execute())
		assert.NotEmpty(t, stBuf.String())
	}

	// setupCombinedDaemonStdio renames legacy scheduler-events.json -> diagnostics.jsonl.
	logDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerDir)
	require.NoError(t, fileutil.EnsureDir(logDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(logDir, "scheduler-events.json"), []byte("{}\n")))
	res := setupCombinedDaemonStdio(logDir, logging.NewRollingWriterFactory(), logging.DefaultRollingPolicy())
	require.NotNil(t, res.Cleanup)
	res.Cleanup()
	assert.True(t, fileutil.Exists(filepath.Join(logDir, "diagnostics.jsonl")))
}
