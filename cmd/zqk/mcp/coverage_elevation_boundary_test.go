package mcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	pkgmcp "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type mcpBoundaryFailWriter struct {
	err error
}

func (w mcpBoundaryFailWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

type failingResetValue struct {
	val string
}

func (f *failingResetValue) String() string { return f.val }
func (f *failingResetValue) Type() string   { return "failing" }
func (f *failingResetValue) Set(v string) error {
	if v == "bad-default" {
		return errors.New("reset rejected")
	}
	f.val = v
	return nil
}

type stubSynthSubscriber struct {
	id       string
	received chan *pkgmcp.Event
}

func (s *stubSynthSubscriber) ID() string { return s.id }
func (s *stubSynthSubscriber) EventTypes() []pkgmcp.EventType {
	return []pkgmcp.EventType{pkgmcp.EventTypeActionRequired}
}
func (s *stubSynthSubscriber) IsActive() bool { return true }
func (s *stubSynthSubscriber) SendEvent(ev *pkgmcp.Event) bool {
	s.received <- ev
	return true
}

func TestMCPBoundary_GracefulExitAndSynthesisEvents(t *testing.T) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP))
	initCtx := pkgctx.NewCliInitializationContext(func(string) string { return t.TempDir() }, t.TempDir())

	for _, err := range []error{
		io.EOF,
		errors.New("unexpected EOF from client"),
		context.DeadlineExceeded,
		context.Canceled,
		errors.New("context canceled by host"),
		errors.New("context deadline exceeded"),
		errors.New("context cancelled"),
		errors.New("deadline exceeded"),
	} {
		assert.True(t, isGracefulServeExitError(err, initCtx, logger), "expected graceful for %v", err)
	}
	assert.False(t, isGracefulServeExitError(errors.New("bind address already in use"), initCtx, logger))

	root, provider, cleanup := setupMCPTestProjectWithStorage(t)
	defer cleanup()

	server := pkgmcp.NewServer()
	emitter := pkgmcp.NewEventEmitter(8)
	received := make(chan *pkgmcp.Event, 2)
	sub := &stubSynthSubscriber{id: "sub-277", received: received}
	subID := emitter.Subscribe(sub)
	require.NotEmpty(t, subID)
	defer emitter.Unsubscribe(subID)
	server.SetEventEmitter(emitter)

	subscribeSynthesisRequiredEvents(server, provider, root, logger)
	mp := metrics.MetricPipelineForProject(provider, root)

	_, sampleErr1 := mp.Sample(map[string]any{"event_kind": "other_event"})
	require.NoError(t, sampleErr1)
	_, sampleErr2 := mp.Sample(map[string]any{
		"event_kind":              "synthesis_required",
		objects.FieldKeySessionID: "SES-277-SYNTH",
		"rollup_status":           "stale",
	})
	require.NoError(t, sampleErr2)

	select {
	case ev := <-received:
		assert.Equal(t, pkgmcp.EventTypeActionRequired, ev.Type)
		assert.Contains(t, ev.Message, "SES-277-SYNTH")
	case <-time.After(2 * time.Second):
		t.Fatal("expected synthesis_required MCP notification event")
	}
}

func TestMCPBoundary_ServePrepareAndResetFlags(t *testing.T) {
	resetFlagSet(nil)
	resetCobraCommandFlags(nil)

	cmdFlags := &cobra.Command{Use: "reset-test"}
	cmdFlags.Flags().StringSlice("tags", []string{"alpha", "beta"}, "tags")
	cmdFlags.Flags().StringSlice("empty-tags", nil, "empty tags")
	fv := &failingResetValue{val: "bad-default"}
	cmdFlags.Flags().Var(fv, "fail-reset", "fail reset")
	cmdFlags.Flags().Lookup("fail-reset").DefValue = "bad-default"

	require.NoError(t, cmdFlags.Flags().Set("tags", "gamma"))
	require.NoError(t, cmdFlags.Flags().Set("empty-tags", "one"))
	require.NoError(t, cmdFlags.Flags().Set("fail-reset", "ok-val"))
	resetCobraCommandFlags(cmdFlags)
	assert.False(t, cmdFlags.Flags().Lookup("tags").Changed)
	assert.False(t, cmdFlags.Flags().Lookup("empty-tags").Changed)
	assert.False(t, cmdFlags.Flags().Lookup("fail-reset").Changed)

	prevProfile := serveProfile
	prevTCP, prevCA, prevCert, prevKey := tcpAddr, tlsCA, tlsCert, tlsKey
	defer func() {
		serveProfile = prevProfile
		tcpAddr, tlsCA, tlsCert, tlsKey = prevTCP, prevCA, prevCert, prevKey
	}()

	// PreRunE errors: bare command missing flags & invalid profile
	serveCmd := NewServeCmd()
	require.Error(t, serveCmd.PreRunE(&cobra.Command{Use: "bare"}, nil))
	require.NoError(t, serveCmd.Flags().Set("profile", "invalid-profile-277"))
	require.Error(t, serveCmd.PreRunE(serveCmd, nil))

	// prepareMCPServeServer with invalid config.yaml triggers runServe error return (no os.Exit)
	badRoot := t.TempDir()
	cfgPath := filepath.Join(badRoot, paths.ProjectDataDir, "mcp", "config.yaml")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
	require.NoError(t, fileutil.WriteStandardFile(cfgPath, []byte(":::bad-yaml:::\n\t[")))
	t.Setenv(zqkenv.ProjectRoot().Name(), badRoot)
	t.Setenv(zqkenv.TestRoot().Name(), badRoot)

	serveProfile = ""
	cmdBadCfg := NewServeCmd()
	cmdBadCfg.SetContext(context.Background())
	require.Error(t, runServe(cmdBadCfg, nil))

	// Valid root + invalid serveProfile -> ResolveToolProfile error
	goodRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(goodRoot, paths.ProjectDataDir)))
	initGood := pkgctx.NewCliInitializationContext(func(string) string { return goodRoot }, goodRoot)
	serveProfile = "unknown-profile"
	_, _, err := prepareMCPServeServer(cmdBadCfg, initGood)
	require.Error(t, err)

	// Valid serveProfile -> SetToolProfile branch
	serveProfile = pkgmcp.ToolProfileKernel
	srv, logger, err := prepareMCPServeServer(cmdBadCfg, initGood)
	require.NoError(t, err)
	require.NotNil(t, srv)

	// executeMCPServeLifecycle non-graceful error return path (invalid TLS flag combo)
	tcpAddr = "127.0.0.1:8443"
	tlsCA = "ca.pem"
	tlsCert = ""
	tlsKey = ""
	err = executeMCPServeLifecycle(srv, initGood, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tls-ca requires both")
}

func TestMCPBoundary_DoctorWriterBudgetContextAndErrors(t *testing.T) {
	failW := mcpBoundaryFailWriter{err: errors.New("broken pipe")}
	w := &mcpOutputWriter{out: failW}
	w.printf("first %d", 1)
	w.printf("second %d", 2)
	w.println("third")
	require.Error(t, w.err)

	var emptyBags clipkg.FlagBag
	_, err := parseMCPReportFormat(&cobra.Command{Use: "no-format"}, &emptyBags)
	require.Error(t, err)

	handled, err := writeStructuredMCPReport(failW, "json", map[string]any{"ok": true}, "doc")
	assert.True(t, handled)
	require.Error(t, err)

	handled, err = writeStructuredMCPReport(&bytes.Buffer{}, "json", map[string]any{"bad": make(chan int)}, "doc")
	assert.True(t, handled)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal doc")

	handled, err = writeStructuredMCPReport(failW, "yaml", map[string]any{"ok": true}, "doc")
	assert.True(t, handled)
	require.Error(t, err)

	handled, err = writeStructuredMCPReport(&bytes.Buffer{}, "table", map[string]any{"ok": true}, "doc")
	assert.False(t, handled)
	require.NoError(t, err)

	assert.Equal(t, pkgmcp.DefaultDoctorSideEffectTimeout+doctorBudgetBuffer,
		doctorOverallBudget(pkgmcp.DoctorOptions{SideEffects: true}))
	assert.Equal(t, 5*time.Second+doctorBudgetBuffer,
		doctorOverallBudget(pkgmcp.DoctorOptions{SideEffects: true, SideEffectTimeout: 5 * time.Second}))
	assert.Equal(t, doctorBudgetBuffer,
		doctorOverallBudget(pkgmcp.DoctorOptions{Probes: 0, ProbesSet: true}))
	assert.Greater(t, doctorOverallBudget(pkgmcp.DoctorOptions{}), doctorBudgetBuffer)

	docCmd := NewDoctorCmd()
	ctxNil, cancelNil := resolveDoctorContext(docCmd, pkgmcp.DoctorOptions{Probes: 0, ProbesSet: true})
	defer cancelNil()
	_, hasDL := ctxNil.Deadline()
	assert.True(t, hasDL)

	longParent, longCancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer longCancel()
	docCmd.SetContext(longParent)
	ctxLong, cancelLong := resolveDoctorContext(docCmd, pkgmcp.DoctorOptions{Probes: 0, ProbesSet: true})
	defer cancelLong()
	assert.Equal(t, longParent, ctxLong)
}

func initMCPBoundaryProjectDir(t *testing.T) string {
	t.Helper()
	projRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(projRoot, paths.ProjectDataDir)))
	t.Setenv(zqkenv.ProjectRoot().Name(), projRoot)
	return projRoot
}

func TestMCPBoundary_DoctorAndPruneCLIErrorPaths(t *testing.T) {
	testutil.IsolateHome(t)

	t.Run("doctor_negative_probes", func(t *testing.T) {
		cmd := NewDoctorCmd()
		cmd.SetArgs([]string{"--probes", "-1"})
		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--probes must be >= 0")
	})

	t.Run("doctor_outside_project", func(t *testing.T) {
		emptyDir := t.TempDir()
		origWd, err := fileutil.Getwd()
		require.NoError(t, err)
		defer func() { assert.NoError(t, fileutil.Chdir(origWd)) }()
		require.NoError(t, fileutil.Chdir(emptyDir))
		t.Setenv(zqkenv.ProjectRoot().Name(), "")
		t.Setenv(zqkenv.TestRoot().Name(), "")

		cmd := NewDoctorCmd()
		err = cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be run inside a project")
	})

	t.Run("doctor_side_effects_missing_and_positional_and_table", func(t *testing.T) {
		projRoot := initMCPBoundaryProjectDir(t)
		t.Setenv(zqkenv.TestRoot().Name(), projRoot)

		cmdNoArgs := NewDoctorCmd()
		cmdNoArgs.SetArgs([]string{"--side-effects"})
		err := cmdNoArgs.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--side-effects requires a command")

		cmdPos := NewDoctorCmd()
		var out bytes.Buffer
		cmdPos.SetOut(&out)
		cmdPos.SetErr(&out)
		cmdPos.SetArgs([]string{"--side-effects", "-f", "table", "true"})
		require.NoError(t, cmdPos.Execute())
		assert.Contains(t, out.String(), "MCP Doctor [PASS]")

		cmdFailOut := NewDoctorCmd()
		cmdFailOut.SetOut(mcpBoundaryFailWriter{err: errors.New("stdout fail")})
		cmdFailOut.SetArgs([]string{"--side-effects", "-f", "json", "--", "sh", "-c", "true"})
		require.Error(t, cmdFailOut.Execute())

		cmdFailReport := NewDoctorCmd()
		var failBuf bytes.Buffer
		cmdFailReport.SetOut(&failBuf)
		cmdFailReport.SetErr(&failBuf)
		cmdFailReport.SetArgs([]string{"--side-effects", "-f", "table", "--", "sh", "-c", "exit 1"})
		err = cmdFailReport.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "mcp doctor detected issues")
	})

	t.Run("prune_workspace_table_invalid_format_and_write_error", func(t *testing.T) {
		initMCPBoundaryProjectDir(t)

		cmdBad := NewPruneCmd()
		cmdBad.SetArgs([]string{"-f", "xml"})
		require.Error(t, cmdBad.Execute())

		cmdTable := NewPruneCmd()
		var buf bytes.Buffer
		cmdTable.SetOut(&buf)
		cmdTable.SetArgs([]string{"--global=false", "-f", "table"})
		require.NoError(t, cmdTable.Execute())
		assert.Contains(t, buf.String(), "MCP Prune [APPLY] scope=workspace")

		cmdFail := NewPruneCmd()
		cmdFail.SetOut(mcpBoundaryFailWriter{err: errors.New("prune write fail")})
		cmdFail.SetArgs([]string{"-f", "yaml"})
		require.Error(t, cmdFail.Execute())
	})
}

func TestMCPBoundary_EnsureIDESyncAndGitignore(t *testing.T) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP))

	addr, err := validateMCPTCPAddr("", false)
	require.NoError(t, err)
	assert.Equal(t, DefaultMCPDaemonTCP, addr)

	require.Error(t, ensureProjectIDEConfigsWithTCP(t.TempDir(), "not-valid", logger))
	require.Error(t, ensureProjectIDEConfigsWithTCP("  ", DefaultMCPDaemonTCP, logger))

	tmpDir := t.TempDir()
	_, err = rewriteIDEConfigTCPAddr(filepath.Join(tmpDir, "missing.json"), DefaultMCPDaemonTCP)
	require.Error(t, err)

	badJSON := filepath.Join(tmpDir, "bad.json")
	require.NoError(t, fileutil.WriteStandardFile(badJSON, []byte("{bad")))
	_, err = rewriteIDEConfigTCPAddr(badJSON, DefaultMCPDaemonTCP)
	require.Error(t, err)

	noServers := filepath.Join(tmpDir, "noservers.json")
	require.NoError(t, fileutil.WriteStandardFile(noServers, []byte(`{"other":1}`)))
	changed, err := rewriteIDEConfigTCPAddr(noServers, DefaultMCPDaemonTCP)
	require.NoError(t, err)
	assert.False(t, changed)

	exe := brand.ExecutableName()
	malformedEntries := filepath.Join(tmpDir, "entries.json")
	doc := `{"mcpServers":{"` + exe + `":"not-map","` + exe + `-x":{"args":"not-slice"}}}`
	require.NoError(t, fileutil.WriteStandardFile(malformedEntries, []byte(doc)))
	changed, err = rewriteIDEConfigTCPAddr(malformedEntries, DefaultMCPDaemonTCP)
	require.NoError(t, err)
	assert.False(t, changed)

	// rewriteTCPArgs edge cases: non-string, trailing --tcp, non-string after --tcp, ide-adapter without --tcp
	out, ch := rewriteTCPArgs([]any{123, "ide-adapter"}, "127.0.0.1:9443")
	assert.True(t, ch)
	assert.Equal(t, []any{123, "ide-adapter", "--tcp", "127.0.0.1:9443"}, out)

	out2, ch2 := rewriteTCPArgs([]any{"mcp", "proxy", "--tcp"}, "127.0.0.1:9443")
	assert.True(t, ch2)
	assert.Equal(t, []any{"mcp", "proxy", "--tcp", "127.0.0.1:9443"}, out2)

	out3, ch3 := rewriteTCPArgs([]any{"mcp", "proxy", "--tcp", 999}, "127.0.0.1:9443")
	assert.True(t, ch3)
	assert.Equal(t, []any{"mcp", "proxy", "--tcp", "127.0.0.1:9443"}, out3)

	// syncProjectIDEConfigsTCPAddr error propagation on corrupt .cursor/mcp.json
	corruptRoot := t.TempDir()
	cursorCfg := filepath.Join(corruptRoot, ".cursor", "mcp.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cursorCfg)))
	require.NoError(t, fileutil.WriteStandardFile(cursorCfg, []byte("{corrupt")))
	require.Error(t, syncProjectIDEConfigsTCPAddr(corruptRoot, "127.0.0.1:9443", logger))

	// ensureMCPGitignoreHygiene: empty root, no trailing newline, and directory-as-gitignore error
	require.NoError(t, ensureMCPGitignoreHygiene("  "))

	noNewlineRoot := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(noNewlineRoot, ".gitignore"), []byte("dist/")))
	require.NoError(t, ensureMCPGitignoreHygiene(noNewlineRoot))

	dirGitignoreRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(dirGitignoreRoot, ".gitignore")))
	require.Error(t, ensureMCPGitignoreHygiene(dirGitignoreRoot))
}

func TestMCPBoundary_DaemonControlEnsureInstallListToolsAndSupervise(t *testing.T) {
	testutil.IsolateHome(t)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP))

	// mcpSpawnTimeoutArg returns finite test safety timeout inside go test
	t.Setenv(zqkenv.InTest().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	assert.Equal(t, testMCPDaemonSafetyTimeout, mcpSpawnTimeoutArg())

	// resolveMCPDaemonBinPath tip bin/zqk and executable fallback
	t.Setenv(zqkenv.Bin().Name(), "")
	tipRoot := t.TempDir()
	repoBin := paths.RepoBinPath(tipRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(repoBin)))
	require.NoError(t, fileutil.WriteExecutableFile(repoBin, []byte("#!/bin/sh\nexit 0\n")))
	assert.Equal(t, repoBin, resolveMCPDaemonBinPath(tipRoot))

	fallbackRoot := t.TempDir()
	assert.NotEmpty(t, resolveMCPDaemonBinPath(fallbackRoot))

	// probeExistingMCPDaemon: active listener with stale/unwritable PID file, and closed port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	badPIDParent := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteStandardFile(badPIDParent, []byte("x")))
	assert.True(t, probeExistingMCPDaemon(mcpDaemonTarget{
		addr:    addr,
		port:    port,
		pidFile: filepath.Join(badPIDParent, "daemon.pid"),
		logger:  logger,
	}))
	require.NoError(t, ln.Close())
	assert.False(t, probeExistingMCPDaemon(mcpDaemonTarget{addr: addr, port: port, logger: logger}))

	// startMCPDaemonProcess with unwritable log path (dir) and nonexistent binary
	badLogRoot := t.TempDir()
	logDirCollision := mcpDaemonLogPath(badLogRoot, "59991")
	require.NoError(t, fileutil.EnsureDir(logDirCollision))
	err = startMCPDaemonProcess(mcpDaemonTarget{
		addr:        "127.0.0.1:59991",
		port:        "59991",
		projectRoot: badLogRoot,
		pidFile:     mcpDaemonPIDPath(badLogRoot, "59991"),
		logger:      logger,
	}, filepath.Join(badLogRoot, "no-such-bin"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to start daemon")
}

func TestMCPBoundary_DaemonTimeoutInstallListToolsAndSuperviseLoop(t *testing.T) {
	testutil.IsolateHome(t)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP))

	// runDaemon with explicit --timeout flag branch and graceful SIGTERM shutdown
	daemonRoot, cleanup := setupMCPTestProject(t)
	defer cleanup()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	freeAddr := ln.Addr().String()
	require.NoError(t, ln.Close())

	dCmd := NewDaemonCmd()
	dCmd.SetArgs([]string{"--tcp", freeAddr, "--timeout", "10s"})
	setMCPCLIContext(t, dCmd, daemonRoot, nil)
	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("mcp_boundary_daemon_timeout", "run mcp daemon with --timeout flag").StartSimple(func() {
		errCh <- dCmd.Execute()
	})
	waitForListener(t, freeAddr)
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGTERM))
	select {
	case runErr := <-errCh:
		require.NoError(t, runErr)
	case <-time.After(5 * time.Second):
		t.Fatal("daemon with --timeout did not exit after SIGTERM")
	}

	// install: --all --dry-run, displayInstallPath outside root, bare flag err, and failed write target
	assert.Equal(t, "/outside/path.json", displayInstallPath("", "/outside/path.json"))
	assert.Equal(t, "/elsewhere/mcp.json", displayInstallPath(daemonRoot, "/elsewhere/mcp.json"))

	allDryCmd := NewInstallCmd()
	var allBuf bytes.Buffer
	allDryCmd.SetOut(&allBuf)
	allDryCmd.SetErr(&allBuf)
	allDryCmd.SetArgs([]string{"--all", "--dry-run"})
	t.Setenv(zqkenv.ProjectRoot().Name(), daemonRoot)
	require.NoError(t, allDryCmd.Execute())

	failInstallRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(failInstallRoot, paths.ProjectDataDir)))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(failInstallRoot, ".cursor", "mcp.json")))
	t.Setenv(zqkenv.ProjectRoot().Name(), failInstallRoot)
	failInstallCmd := NewInstallCmd()
	failInstallCmd.SetOut(&bytes.Buffer{})
	failInstallCmd.SetArgs([]string{"--host", "cursor"})
	require.Error(t, failInstallCmd.Execute())

	// list-tools: Equivalent description match, write errors, invalid profile
	assert.Equal(t, "reports pcs", commandPathFromTool(&pkgmcp.Tool{
		Name:        "custom_pcs",
		Description: "Equivalent to 'zqk reports pcs'",
	}))
	failW := mcpBoundaryFailWriter{err: errors.New("write fail")}
	require.Error(t, writeStructuredListTools(failW, listToolsFormatJSON, pkgmcp.ToolProfileKernel, nil, false))
	require.Error(t, writeStructuredListTools(failW, listToolsFormatYAML, pkgmcp.ToolProfileKernel, nil, false))

	ltCmd := NewListToolsCmd()
	t.Setenv(zqkenv.MCPProfile().Name(), "invalid-profile-xyz")
	require.Error(t, runListTools(ltCmd, &bytes.Buffer{}, false))
	t.Setenv(zqkenv.MCPProfile().Name(), pkgmcp.ToolProfileKernel)
	require.Error(t, runListTools(ltCmd, failW, true))

	// supervise: closeSuperviseLogFile nil & already-closed, runEnsureOnce error, runSuperviseLoop canceled, spawnSuperviseDaemon errors
	closeSuperviseLogFile(nil, logger)
	closedFile := filepath.Join(t.TempDir(), "closed.log")
	f, err := fileutil.OpenAppend(closedFile)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	closeSuperviseLogFile(f, logger)

	failScript := filepath.Join(t.TempDir(), "fail-ensure.sh")
	require.NoError(t, fileutil.WriteExecutableFile(failScript, []byte("#!/bin/sh\nexit 1\n")))
	t.Setenv(zqkenv.Bin().Name(), failScript)
	runEnsureOnce(daemonRoot, "127.0.0.1:59992")

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	supTarget := mcpDaemonTarget{
		addr:        "127.0.0.1:59993",
		port:        "59993",
		projectRoot: daemonRoot,
		pidFile:     mcpDaemonPIDPath(daemonRoot, "59993"),
		supPidFile:  mcpSupervisePIDPath(daemonRoot, "59993"),
		logger:      logger,
	}
	require.NoError(t, runSuperviseLoop(canceledCtx, supTarget, failScript, mcpSuperviseLogPath(daemonRoot)))
	require.Error(t, spawnSuperviseDaemon(canceledCtx, supTarget, filepath.Join(daemonRoot, "no-such-exe"), mcpSuperviseLogPath(daemonRoot)))
	require.ErrorIs(t, spawnSuperviseDaemon(canceledCtx, supTarget, failScript, mcpSuperviseLogPath(daemonRoot)), context.Canceled)
}
