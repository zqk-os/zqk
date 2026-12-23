package mcp

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	pkgmcp "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubShortBaselineMetricsStore struct {
	metrics map[string]*clipkg.CommandMetrics
}

func (s *stubShortBaselineMetricsStore) RecordCommandExecution(*clipkg.CommandMetric) error {
	return nil
}

func (s *stubShortBaselineMetricsStore) GetCommandMetrics(command string) (*clipkg.CommandMetrics, error) {
	if s == nil {
		return nil, nil
	}
	return s.metrics[command], nil
}

func (s *stubShortBaselineMetricsStore) GetAllMetrics() (map[string]*clipkg.CommandMetrics, error) {
	if s == nil {
		return nil, nil
	}
	return s.metrics, nil
}

type syncedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (sb *syncedBuffer) Write(p []byte) (int, error) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.buf.Write(p)
}

func (sb *syncedBuffer) String() string {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.buf.String()
}

type fixedTimeoutManager struct {
	ctx context.Context
}

func (m *fixedTimeoutManager) GetServerContext() context.Context {
	return m.ctx
}

func (m *fixedTimeoutManager) ResetTimeout() {}

func newServeTimeoutHookWithShortBaseline() *clipkg.TimeoutHook {
	hook := clipkg.NewTimeoutHook()
	hook.SetEnabled(true)
	hook.SetMetricsStore(&stubShortBaselineMetricsStore{
		metrics: map[string]*clipkg.CommandMetrics{
			"zqk mcp serve": {BaselineDuration: 3 * time.Second},
			"mcp serve":     {BaselineDuration: 3 * time.Second},
		},
	})
	return hook
}

func writeTestMCPConfig(t *testing.T, root, body string) {
	t.Helper()
	cfgPath := paths.MCPConfigPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatalf("EnsureDir(%s): %v", filepath.Dir(cfgPath), err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte(body), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile(%s): %v", cfgPath, err)
	}
}

func assertStaticFloorIdleTimeoutDefaults(t *testing.T) {
	t.Helper()
	initSrcPath := filepath.Join("..", "system", "init.go")
	initSrcBytes, err := fileutil.ReadFile(initSrcPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", initSrcPath, err)
	}
	initSrc := string(initSrcBytes)
	if !strings.Contains(initSrc, `idle_timeout: "0"`) {
		t.Fatalf("expected cmd/zqk/system/init.go writeMCPConfigFile to emit idle_timeout: \"0\"")
	}
	if !strings.Contains(initSrc, "disables idle eviction") {
		t.Fatalf("expected cmd/zqk/system/init.go writeMCPConfigFile to document how \"0\" disables idle eviction")
	}

	root := t.TempDir()
	writeTestMCPConfig(t, root, pkgmcp.DefaultMCPConfigYAML())
	loaded, loadErr := pkgmcp.LoadMCPConfig(root)
	if loadErr != nil {
		t.Fatalf("LoadMCPConfig(default YAML): %v", loadErr)
	}
	if loaded.MCPServer.IdleTimeout != pkgmcp.DefaultIdleTimeout {
		t.Fatalf("loaded IdleTimeout = %q, want %q", loaded.MCPServer.IdleTimeout, pkgmcp.DefaultIdleTimeout)
	}
	if valErr := pkgmcp.ValidateIdleTimeout(loaded); valErr != nil {
		t.Fatalf("ValidateIdleTimeout(default YAML): %v", valErr)
	}

	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", root)

	// Missing config.yaml must still never fall back to short 10s-11s metrics baseline.
	missingRoot := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", missingRoot)
	hook := newServeTimeoutHookWithShortBaseline()
	infinite := clipkg.DefaultCommandTimeoutConfig().InfiniteTimeout

	gotMissing, srcMissing := hook.EffectiveTimeoutForCommand("zqk", []string{"mcp", "serve"})
	if gotMissing != infinite {
		t.Fatalf("missing config mcp serve timeout = %v (source=%s), want %v", gotMissing, srcMissing, infinite)
	}

	// Config present but omitting idle_timeout must also resolve to safe InfiniteTimeout.
	omittedRoot := t.TempDir()
	writeTestMCPConfig(t, omittedRoot, "mcp_server:\n  register_cli_tools: false\n  tools:\n    alias_mode: true\n")
	t.Setenv("ZQK_TEST_ROOT", omittedRoot)

	gotOmitted, srcOmitted := hook.EffectiveTimeoutForCommand("zqk", []string{"mcp", "serve"})
	if gotOmitted != infinite {
		t.Fatalf("omitted idle_timeout mcp serve timeout = %v (source=%s), want %v", gotOmitted, srcOmitted, infinite)
	}
	if !strings.Contains(srcOmitted, "default: disabled") {
		t.Fatalf("omitted idle_timeout source = %q, want default disabled attribution", srcOmitted)
	}
}

func assertOperationalDefaultStaysAliveAndExplicitLogs(t *testing.T) {
	t.Helper()
	t.Setenv("ZQK_PROJECT_ROOT", "")

	// 1. Default (omitted idle_timeout) keeps server context deadline-free despite short metrics baseline.
	omittedRoot := t.TempDir()
	writeTestMCPConfig(t, omittedRoot, "mcp_server:\n  register_cli_tools: false\n")
	t.Setenv("ZQK_TEST_ROOT", omittedRoot)

	hook := newServeTimeoutHookWithShortBaseline()
	entered := make(chan struct{})
	release := make(chan struct{})
	errCh := make(chan error, 1)
	var sawDeadline atomic.Bool

	goroutinelabels.StartNamedGoroutine("mcp_test_idle_default", "verify default mcp serve has no short deadline", func() {
		errCh <- hook.WrapCommandWithContext(context.Background(), "zqk", []string{"mcp", "serve"}, nil, func(context.Context) error {
			srvCtx := clipkg.GetServerContext()
			if srvCtx != nil {
				if _, ok := srvCtx.Deadline(); ok {
					sawDeadline.Store(true)
				}
			}
			close(entered)
			<-release
			return nil
		})
	})

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("default mcp serve callback did not start")
	}
	close(release)
	select {
	case runErr := <-errCh:
		if runErr != nil {
			t.Fatalf("default mcp serve WrapCommandWithContext: %v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("default mcp serve WrapCommandWithContext did not exit after release")
	}
	if sawDeadline.Load() {
		t.Fatal("default stdio mcp serve must not install a short deadline when idle_timeout is unset")
	}

	// 2. Explicit short idle_timeout triggers graceful shutdown AND emits explicit diagnostic log line.
	shortRoot := t.TempDir()
	writeTestMCPConfig(t, shortRoot, "mcp_server:\n  idle_timeout: \"60ms\"\n")
	t.Setenv("ZQK_TEST_ROOT", shortRoot)

	var hookDiag syncedBuffer
	hook.SetIdleShutdownWriter(&hookDiag)

	shortErr := hook.WrapCommandWithContext(context.Background(), "zqk", []string{"mcp", "serve"}, nil, func(context.Context) error {
		srvCtx := clipkg.GetServerContext()
		if srvCtx == nil {
			t.Error("expected non-nil server context for explicit idle_timeout")
			return nil
		}
		select {
		case <-srvCtx.Done():
			return nil
		case <-time.After(2 * time.Second):
			t.Error("server context did not cancel after 60ms idle_timeout")
			return nil
		}
	})
	if shortErr != nil {
		t.Fatalf("explicit idle_timeout WrapCommandWithContext: %v", shortErr)
	}
	hookLog := hookDiag.String()
	if !strings.Contains(hookLog, "[MCP_WARN]") || !strings.Contains(hookLog, "idle_timeout=60ms") {
		t.Fatalf("timeout hook idle shutdown must emit explicit diagnostic line, got: %q", hookLog)
	}

	// 3. ServeCoordinator.ServeLoop emits explicit [MCP_WARN] idle_timeout log line on shutdown.
	assertCoordinatorLogsExplicitIdleShutdown(t)
}

func assertCoordinatorLogsExplicitIdleShutdown(t *testing.T) {
	t.Helper()
	server := pkgmcp.NewServer()
	cfg := &pkgmcp.ServerConfig{}
	cfg.MCPServer.IdleTimeout = "60ms"
	server.SetConfig(cfg)

	pr, pw := io.Pipe()
	t.Cleanup(func() {
		if err := pw.Close(); err != nil {
			t.Errorf("close pipe writer: %v", err)
		}
		if err := pr.Close(); err != nil {
			t.Errorf("close pipe reader: %v", err)
		}
	})

	var outBuf syncedBuffer
	lifecycle := pkgmcp.NewServerLifecycleBuilder(server).
		WithReaderAndWriter(pr, &outBuf).
		SetupTransport().
		SetupHandlers().
		Build()

	processor := pkgmcp.NewMessageProcessor(server, lifecycle.GetHandler(), lifecycle.GetTransport())
	sc := pkgmcp.NewServeCoordinator(server, processor, lifecycle)

	var coordDiag syncedBuffer
	sc.SetIdleDiagnosticWriter(&coordDiag)

	idleCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	t.Cleanup(cancel)
	sc.SetTimeoutManager(&fixedTimeoutManager{ctx: idleCtx})

	loopErrCh := make(chan error, 1)
	goroutinelabels.StartNamedGoroutine("mcp_test_serve_loop_idle", "verify serve loop logs idle shutdown", func() {
		loopErrCh <- sc.ServeLoop()
	})

	select {
	case loopErr := <-loopErrCh:
		if loopErr != nil {
			t.Fatalf("ServeLoop idle shutdown returned error: %v", loopErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeLoop did not exit after 60ms idle timeout")
	}

	_, timeouts := sc.GetServeCoordinatorStats()
	if timeouts < 1 {
		t.Fatalf("expected ServeCoordinator timeoutShutdownsTotal >= 1, got %d", timeouts)
	}
	diag := coordDiag.String()
	if !strings.Contains(diag, "[MCP_WARN]") || !strings.Contains(diag, "idle_timeout=60ms") {
		t.Fatalf("ServeCoordinator idle shutdown must emit explicit [MCP_WARN] diagnostic, got: %q", diag)
	}
}

func assertNegativeBoundaryInvalidAndZeroIdleTimeout(t *testing.T) {
	t.Helper()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	infinite := clipkg.DefaultCommandTimeoutConfig().InfiniteTimeout

	// Explicit "0" and "0s" cleanly disable idle eviction.
	for _, disableVal := range []string{"0", "0s"} {
		d, disabled, err := pkgmcp.ParseIdleTimeout(disableVal)
		if err != nil || !disabled || d != 0 {
			t.Fatalf("ParseIdleTimeout(%q) = (%v, %v, %v), want (0, true, nil)", disableVal, d, disabled, err)
		}
		zeroRoot := t.TempDir()
		writeTestMCPConfig(t, zeroRoot, "mcp_server:\n  idle_timeout: \""+disableVal+"\"\n")
		t.Setenv("ZQK_TEST_ROOT", zeroRoot)

		hook := newServeTimeoutHookWithShortBaseline()
		if valErr := hook.ValidateMCPCommandConfig("zqk mcp serve"); valErr != nil {
			t.Fatalf("ValidateMCPCommandConfig(%q): %v", disableVal, valErr)
		}
		got, _ := hook.EffectiveTimeoutForCommand("zqk", []string{"mcp", "serve"})
		if got != infinite {
			t.Fatalf("idle_timeout=%q resolved to %v, want %v", disableVal, got, infinite)
		}
	}

	// Malformed or negative idle_timeout values fail closed and never fall back to ~11s kill.
	for _, badVal := range []string{"not-a-duration", "-5m", "10days", "-1s"} {
		if _, _, err := pkgmcp.ParseIdleTimeout(badVal); err == nil {
			t.Fatalf("ParseIdleTimeout(%q) succeeded, want fail-closed error", badVal)
		}

		badRoot := t.TempDir()
		writeTestMCPConfig(t, badRoot, "mcp_server:\n  idle_timeout: \""+badVal+"\"\n")
		t.Setenv("ZQK_TEST_ROOT", badRoot)

		if _, loadErr := pkgmcp.LoadMCPConfig(badRoot); loadErr == nil {
			t.Fatalf("LoadMCPConfig(idle_timeout=%q) succeeded, want fail-closed error", badVal)
		}

		hook := newServeTimeoutHookWithShortBaseline()
		if valErr := hook.ValidateMCPCommandConfig("zqk mcp serve"); valErr == nil {
			t.Fatalf("ValidateMCPCommandConfig(idle_timeout=%q) succeeded, want fail-closed error", badVal)
		}

		var invoked atomic.Bool
		wrapErr := hook.WrapCommandWithContext(context.Background(), "zqk", []string{"mcp", "serve"}, nil, func(context.Context) error {
			invoked.Store(true)
			return nil
		})
		if wrapErr == nil {
			t.Fatalf("WrapCommandWithContext(idle_timeout=%q) succeeded, want fail-closed error", badVal)
		}
		if invoked.Load() {
			t.Fatalf("WrapCommandWithContext(idle_timeout=%q) invoked server callback despite invalid config", badVal)
		}

		got, _ := hook.EffectiveTimeoutForCommand("zqk", []string{"mcp", "serve"})
		if got <= 15*time.Second {
			t.Fatalf("invalid idle_timeout=%q fell back to premature timeout %v", badVal, got)
		}
	}
}

// TestMCPServe_StdioIdleTimeoutDefaultsAndLogging verifies the Three-Fold Proof for GH #3161:
// safe non-premature stdio idle_timeout defaults, explicit idle-shutdown diagnostics,
// documented generated .zqk/mcp/config.yaml, and fail-closed invalid idle_timeout handling.
func TestMCPServe_StdioIdleTimeoutDefaultsAndLogging(t *testing.T) {
	t.Run("static_floor_generated_config_and_safe_default", func(t *testing.T) {
		assertStaticFloorIdleTimeoutDefaults(t)
	})
	t.Run("operational_dynamic_default_stays_alive_and_explicit_idle_logs", func(t *testing.T) {
		assertOperationalDefaultStaysAliveAndExplicitLogs(t)
	})
	t.Run("negative_adversarial_boundary_invalid_fails_closed_and_zero_disables", func(t *testing.T) {
		assertNegativeBoundaryInvalidAndZeroIdleTimeout(t)
	})
}
