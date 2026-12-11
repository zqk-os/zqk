package cli

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubTimeoutMetricsStore struct {
	metrics map[string]*CommandMetrics
}

func (s *stubTimeoutMetricsStore) RecordCommandExecution(*CommandMetric) error { return nil }
func (s *stubTimeoutMetricsStore) GetCommandMetrics(command string) (*CommandMetrics, error) {
	if s == nil {
		return nil, nil
	}
	return s.metrics[command], nil
}
func (s *stubTimeoutMetricsStore) GetAllMetrics() (map[string]*CommandMetrics, error) {
	return s.metrics, nil
}

func TestTimeoutHookCalculation_NilReceiverSafe(t *testing.T) {
	var h *TimeoutHook

	if got := h.getTimeoutForCommand("object list", nil); got != 0 {
		t.Fatalf("nil getTimeoutForCommand = %v, want 0", got)
	}
	if cfg := h.loadCommandTimeoutsConfig(); cfg != nil {
		t.Fatalf("nil loadCommandTimeoutsConfig = %v, want nil", cfg)
	}
	if got := h.getTimeoutFromCommandTimeoutsConfig("object list", time.Minute); got != 0 {
		t.Fatalf("nil getTimeoutFromCommandTimeoutsConfig = %v, want 0", got)
	}
	if h.isChildMaxTimeoutExempt("object list", true) {
		t.Fatal("nil isChildMaxTimeoutExempt(non-builtin) = true, want false")
	}
	if !h.isChildMaxTimeoutExempt("agent execute", false) {
		t.Fatal("nil isChildMaxTimeoutExempt(agent execute) = false, want true")
	}
	if got := h.getIdleShutdownDuration("object list", 10*time.Second); got != 10*time.Second {
		t.Fatalf("nil getIdleShutdownDuration = %v, want 10s", got)
	}
	if got := h.getIdleShutdownDuration("agent execute", 10*time.Second); got != agentExecuteDefaultIdleShutdown {
		t.Fatalf("nil getIdleShutdownDuration(agent execute) = %v, want %v", got, agentExecuteDefaultIdleShutdown)
	}
	if d, disabled := h.getMCPIdleTimeout(); d != 0 || disabled {
		t.Fatalf("nil getMCPIdleTimeout = (%v, %v), want (0, false)", d, disabled)
	}
	if got := h.getBaselineDuration("object list"); got != 0 {
		t.Fatalf("nil getBaselineDuration = %v, want 0", got)
	}
}

func TestTimeoutHookCalculation_ZeroWorkerCountNoDivByZero(t *testing.T) {
	cfg := DefaultCommandTimeoutConfig()
	cfg.SystemCheckTimeoutConfig.WorkerCount = 0

	// Without baseline
	hNoBase := &TimeoutHook{
		maxTimeout:    10 * time.Minute,
		timeoutConfig: cfg,
		metricsStore: &stubTimeoutMetricsStore{
			metrics: map[string]*CommandMetrics{
				"system check": {BaselineDuration: 0},
			},
		},
	}
	if got := hNoBase.getTimeoutForCommand("system check", []string{"BLI-001"}); got <= 0 {
		t.Fatalf("system check without baseline with WorkerCount=0 returned %v, want > 0", got)
	}

	// With baseline
	hWithBase := &TimeoutHook{
		maxTimeout:    10 * time.Minute,
		timeoutConfig: cfg,
		metricsStore: &stubTimeoutMetricsStore{
			metrics: map[string]*CommandMetrics{
				"system check": {BaselineDuration: 20 * time.Second},
			},
		},
	}
	if got := hWithBase.getTimeoutForCommand("system check", []string{"BLI-001"}); got <= 0 {
		t.Fatalf("system check with baseline with WorkerCount=0 returned %v, want > 0", got)
	}
}

func TestTimeoutHookCalculation_NilLoggerMCPConfigNoPanic(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	tmpDir := t.TempDir()
	mcpDir := filepath.Join(tmpDir, paths.ProjectDataDir, "mcp")
	if err := fileutil.MkdirAll(mcpDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	// Case 1: idle_timeout: "0" (disabled) with nil logger
	if err := fileutil.WriteFile(filepath.Join(mcpDir, "config.yaml"), []byte("mcp_server:\n  idle_timeout: \"0\"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	h := &TimeoutHook{
		maxTimeout:    2 * time.Minute,
		timeoutConfig: DefaultCommandTimeoutConfig(),
		logger:        nil,
	}
	if got := h.getTimeoutForCommand("mcp serve", nil); got != h.timeoutConfig.InfiniteTimeout {
		t.Fatalf("mcp serve disabled timeout = %v, want %v", got, h.timeoutConfig.InfiniteTimeout)
	}

	// Case 2: positive idle_timeout with nil logger (new temp dir so stampmemo key is fresh)
	tmpDir2 := t.TempDir()
	mcpDir2 := filepath.Join(tmpDir2, paths.ProjectDataDir, "mcp")
	if err := fileutil.MkdirAll(mcpDir2, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	t.Setenv("ZQK_TEST_ROOT", tmpDir2)
	if err := fileutil.WriteFile(filepath.Join(mcpDir2, "config.yaml"), []byte("mcp_server:\n  idle_timeout: \"15m\"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := h.getTimeoutForCommand("mcp serve", nil); got != 15*time.Minute {
		t.Fatalf("mcp serve configured timeout = %v, want 15m", got)
	}

	// Case 3: negative idle_timeout ignored
	tmpDir3 := t.TempDir()
	mcpDir3 := filepath.Join(tmpDir3, paths.ProjectDataDir, "mcp")
	if err := fileutil.MkdirAll(mcpDir3, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	t.Setenv("ZQK_TEST_ROOT", tmpDir3)
	if err := fileutil.WriteFile(filepath.Join(mcpDir3, "config.yaml"), []byte("mcp_server:\n  idle_timeout: \"-5m\"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if d, disabled := h.getMCPIdleTimeout(); d != 0 || disabled {
		t.Fatalf("negative mcp idle_timeout = (%v, %v), want (0, false)", d, disabled)
	}
}

func TestTimeoutHookCalculation_RejectsNonPositiveConfigDurations(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	tmpDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll .zqk: %v", err)
	}
	cfgDir := filepath.Join(tmpDir, paths.ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll config: %v", err)
	}
	yamlCfg := "rules:\n  - pattern: \"bad cmd\"\n    timeout: \"-5s\"\n    idle_shutdown_duration: \"-2s\"\n  - pattern: \"good cmd\"\n    timeout: \"45s\"\n"
	if err := fileutil.WriteFile(filepath.Join(cfgDir, paths.CommandTimeoutsConfigFile), []byte(yamlCfg), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	h := &TimeoutHook{maxTimeout: 5 * time.Minute}
	if got := h.getTimeoutFromCommandTimeoutsConfig("bad cmd", 5*time.Minute); got != 0 {
		t.Fatalf("negative rule timeout = %v, want 0", got)
	}
	if got := h.getIdleShutdownDuration("bad cmd", 10*time.Second); got != 10*time.Second {
		t.Fatalf("negative idle_shutdown_duration = %v, want default 10s", got)
	}
	if got := h.getTimeoutFromCommandTimeoutsConfig("good cmd", 0); got != 45*time.Second {
		t.Fatalf("good cmd with maxTimeout=0 returned %v, want 45s", got)
	}
}

func TestTimeoutHookCalculation_ConcurrentMaxTimeoutRaceFree(t *testing.T) {
	h := &TimeoutHook{
		maxTimeout:    2 * time.Minute,
		timeoutConfig: DefaultCommandTimeoutConfig(),
		metricsStore: &stubTimeoutMetricsStore{
			metrics: map[string]*CommandMetrics{
				"object list": {BaselineDuration: 10 * time.Second},
			},
		},
	}

	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("test", "timeout-writer").StartSimple(func() {
		defer wg.Done()
		for i := range 50 {
			h.SetMaxTimeout(time.Duration(i+1) * time.Second)
		}
	})
	goroutinelabels.NewGoroutine("test", "timeout-reader").StartSimple(func() {
		defer wg.Done()
		for range 50 {
			_ = h.getTimeoutForCommand("object list", nil)
			_ = h.getTimeoutForCommand("unknown cmd", nil)
		}
	})
	wg.Wait()
}

func TestTimeoutHookCalculation_SchedulerWaitBuiltinExemptions(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	tmpDir := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	h := &TimeoutHook{maxTimeout: 30 * time.Minute}
	gotTimeout := h.getTimeoutForCommand("scheduler wait SCH-123", nil)
	if gotTimeout < 5*time.Minute {
		t.Fatalf("scheduler wait builtin timeout = %v, want >= 5m", gotTimeout)
	}
	gotIdle := h.getIdleShutdownDuration("scheduler wait SCH-123", 10*time.Second)
	if gotIdle < 5*time.Minute {
		t.Fatalf("scheduler wait builtin idle shutdown = %v, want >= 5m", gotIdle)
	}
	if !h.isChildMaxTimeoutExempt("scheduler wait SCH-123", false) {
		t.Fatalf("scheduler wait should be childMaxTimeoutExempt")
	}
}
