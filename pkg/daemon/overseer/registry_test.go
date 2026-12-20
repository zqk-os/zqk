package overseer_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

var provideProcessGroupManager = overseer.NewProcessGroupManager

func newLoadedRegistry(t *testing.T) (string, string, *overseer.Registry) {
	t.Helper()
	tempDir := t.TempDir()
	regPath := filepath.Join(tempDir, "registry.json")
	reg := overseer.NewRegistry(regPath)
	require.NoError(t, reg.Load())
	return tempDir, regPath, reg
}

func newTestSupervisor(t *testing.T, tempDir string, reg *overseer.Registry) *overseer.Supervisor {
	t.Helper()
	pgMgr, err := provideProcessGroupManager(false)
	require.NoError(t, err)
	return overseer.NewSupervisor(tempDir, reg, pgMgr)
}

func startTestSupervisor(t *testing.T, tempDir string, reg *overseer.Registry, interval time.Duration) (context.Context, *overseer.Supervisor) {
	t.Helper()
	sup := newTestSupervisor(t, tempDir, reg)
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, sup.Start(ctx, interval))
	t.Cleanup(func() {
		cancel()
		if stopErr := sup.Stop(context.Background()); stopErr != nil {
			t.Logf("supervisor stop returned: %v", stopErr)
		}
	})
	return ctx, sup
}

func assertPrivilegedBrokerDefaultSpec(t *testing.T, spec *overseer.DaemonSpec) {
	t.Helper()
	assert.Equal(t, "ZQK Privileged Capability Broker Unix-Socket Daemon", spec.Description)
	assert.Equal(t, []string{"broker", "serve", "--quiet"}, spec.Command)
	assert.Equal(t, overseer.DesiredStateDisabled, spec.DesiredState, "privileged-broker must default to disabled (fail-closed opt-in)")
	assert.Equal(t, overseer.RestartPolicyOnFailure, spec.RestartPolicy)
	assert.Equal(t, 10, spec.MaxRestarts)
	assert.Equal(t, 500*time.Millisecond, spec.BackoffMin)
	assert.Equal(t, 30*time.Second, spec.BackoffMax)
}

// CRIT-OVERSEER-REGISTRY-SPEC: Static Floor: Manifest schema validates desired state,
// restart policies, and health check thresholds.
func TestRegistrySpecPersistenceAndDefaults(t *testing.T) {
	_, regPath, reg := newLoadedRegistry(t)

	// Verify default daemons are present
	spec, ok := reg.Get("scheduler")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateEnabled, spec.DesiredState)
	assert.Equal(t, overseer.RestartPolicyAlways, spec.RestartPolicy)

	spec, ok = reg.Get("ambient")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateEnabled, spec.DesiredState)

	spec, ok = reg.Get("fswatcher")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateDisabled, spec.DesiredState)

	spec, ok = reg.Get("privileged-writer")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateEnabled, spec.DesiredState)
	assert.Equal(t, overseer.RestartPolicyAlways, spec.RestartPolicy)

	spec, ok = reg.Get("privileged-broker")
	require.True(t, ok)
	assertPrivilegedBrokerDefaultSpec(t, spec)

	spec, ok = reg.Get("steward")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateEnabled, spec.DesiredState)

	spec, ok = reg.Get("mcp")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateDisabled, spec.DesiredState)

	spec, ok = reg.Get("seat-worker")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateDisabled, spec.DesiredState)

	// Mutate desired state and verify reload
	require.NoError(t, reg.SetDesiredState("fswatcher", overseer.DesiredStateEnabled))

	reg2 := overseer.NewRegistry(regPath)
	require.NoError(t, reg2.Load())

	spec2, ok := reg2.Get("fswatcher")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateEnabled, spec2.DesiredState)
}

// CRIT-OVERSEER-CRASH-RESTART-SUPERVISION: Operational Proof: Crashing enabled daemons
// are detected and restarted; disabled daemons remain stopped.
func TestCrashRestartSupervision(t *testing.T) {
	tempDir, _, reg := newLoadedRegistry(t)

	// Set up custom test daemon spec
	testSpec := &overseer.DaemonSpec{
		Name:          "test-worker",
		Description:   "Test worker daemon",
		Command:       []string{os.Args[0]},
		DesiredState:  overseer.DesiredStateEnabled,
		RestartPolicy: overseer.RestartPolicyAlways,
		MaxRestarts:   5,
		BackoffMin:    50 * time.Millisecond,
		BackoffMax:    500 * time.Millisecond,
		Env:           map[string]string{"TEST_OVERSEER_HELPER": "1", "TEST_OVERSEER_HELPER_MODE": "worker"},
	}
	require.NoError(t, reg.Set(testSpec))

	// Disabled daemon spec
	disabledSpec := &overseer.DaemonSpec{
		Name:          "test-disabled",
		Description:   "Test disabled daemon",
		Command:       []string{os.Args[0]},
		DesiredState:  overseer.DesiredStateDisabled,
		RestartPolicy: overseer.RestartPolicyNever,
	}
	require.NoError(t, reg.Set(disabledSpec))

	ctx, sup := startTestSupervisor(t, tempDir, reg, 50*time.Millisecond)

	// Wait for worker to start
	require.Eventually(t, func() bool {
		st, err := sup.GetStatus("test-worker")
		return err == nil && st.ActualState == overseer.ActualStateRunning && st.PID > 0
	}, 2*time.Second, 50*time.Millisecond)

	// Verify disabled daemon is stopped
	disSt, err := sup.GetStatus("test-disabled")
	require.NoError(t, err)
	assert.Equal(t, overseer.ActualStateStopped, disSt.ActualState)
	assert.Equal(t, 0, disSt.PID)

	// Now disable the worker
	err = sup.Disable(ctx, "test-worker")
	require.NoError(t, err)

	// Verify it transitions to stopped
	require.Eventually(t, func() bool {
		st, err := sup.GetStatus("test-worker")
		return err == nil && st.ActualState == overseer.ActualStateStopped && st.PID == 0
	}, 2*time.Second, 50*time.Millisecond)
}

// CRIT-OVERSEER-RAPID-CRASH-BACKOFF-BOUND: Negative Invariant: Rapid daemon crashes
// trigger exponential backoff ceiling to prevent CPU thrashing.
func TestRapidCrashExponentialBackoffBound(t *testing.T) {
	tempDir, _, reg := newLoadedRegistry(t)

	crashSpec := &overseer.DaemonSpec{
		Name:          "test-crasher",
		Description:   "Fast crashing daemon",
		Command:       []string{os.Args[0]},
		DesiredState:  overseer.DesiredStateEnabled,
		RestartPolicy: overseer.RestartPolicyAlways,
		MaxRestarts:   10,
		BackoffMin:    20 * time.Millisecond,
		BackoffMax:    150 * time.Millisecond,
		Env:           map[string]string{"TEST_OVERSEER_HELPER": "1", "TEST_OVERSEER_HELPER_MODE": "fast_exit"},
	}
	require.NoError(t, reg.Set(crashSpec))

	_, sup := startTestSupervisor(t, tempDir, reg, 20*time.Millisecond)

	// Wait until at least 3 restarts have occurred
	require.Eventually(t, func() bool {
		st, err := sup.GetStatus("test-crasher")
		return err == nil && st.RestartCount >= 3
	}, 10*time.Second, 20*time.Millisecond)

	st, err := sup.GetStatus("test-crasher")
	require.NoError(t, err)

	// State should be backoff
	assert.True(t, st.ActualState == overseer.ActualStateBackoff || st.ActualState == overseer.ActualStateRunning)
	assert.GreaterOrEqual(t, st.RestartCount, 3)

	// Verify backoff delay did not exceed BackoffMax
	if !st.BackoffUntil.IsZero() {
		delay := time.Until(st.BackoffUntil)
		assert.LessOrEqual(t, delay, crashSpec.BackoffMax+50*time.Millisecond)
	}
}

func TestRegistryAddDelete(t *testing.T) {
	_, _, reg := newLoadedRegistry(t)

	// Add custom daemon spec
	spec := &overseer.DaemonSpec{
		Name:          "seat-worker-3",
		Description:   "Third autonomous seat worker",
		Command:       []string{"agent", "seat-worker", "--agent-id", "peer-agent-3"},
		DesiredState:  overseer.DesiredStateDisabled,
		RestartPolicy: overseer.RestartPolicyOnFailure,
		MaxRestarts:   5,
	}
	require.NoError(t, reg.Set(spec))

	retrieved, ok := reg.Get("seat-worker-3")
	require.True(t, ok)
	assert.Equal(t, "Third autonomous seat worker", retrieved.Description)
	assert.Equal(t, []string{"agent", "seat-worker", "--agent-id", "peer-agent-3"}, retrieved.Command)

	// Delete custom daemon spec
	require.NoError(t, reg.Delete("seat-worker-3"))
	_, ok = reg.Get("seat-worker-3")
	assert.False(t, ok)

	// Deleting non-existent returns error
	assert.Error(t, reg.Delete("non-existent"))
}

func TestRegistryPeerSeatsAutoSeeding(t *testing.T) {
	rootDir := t.TempDir()
	meshDir := filepath.Join(rootDir, ".zqk", "state", "mesh")
	require.NoError(t, fileutil.MkdirAll(meshDir, paths.DirPerm755))

	peerSeatsContent := []byte(`{
  "schema_version": "1",
  "seats": {
    "peer-agent-1": {
      "note": "lead peer"
    },
    "peer-agent-2": {
      "note": "worker peer 2"
    }
  }
}`)
	require.NoError(t, fileutil.WriteFile(filepath.Join(meshDir, "peer_seats.json"), peerSeatsContent, paths.FilePerm644))

	regPath := overseer.DefaultRegistryPath(rootDir)
	reg := overseer.NewRegistry(regPath)
	require.NoError(t, reg.Load())

	// Verify both seat workers were automatically seeded
	spec1, ok := reg.Get("seat-worker-peer-agent-1")
	require.True(t, ok, "seat-worker-peer-agent-1 should be auto-seeded")
	assert.Equal(t, []string{"agent", "seat-worker", "--agent-id", "peer-agent-1"}, spec1.Command)

	spec2, ok := reg.Get("seat-worker-peer-agent-2")
	require.True(t, ok, "seat-worker-peer-agent-2 should be auto-seeded")
	assert.Equal(t, []string{"agent", "seat-worker", "--agent-id", "peer-agent-2"}, spec2.Command)
}

func TestSupervisorAddRemoveDaemonViaIPC(t *testing.T) {
	tempDir, _, reg := newLoadedRegistry(t)
	sockPath := shortTempSocket(t)

	_, sup := startTestSupervisor(t, tempDir, reg, 20*time.Millisecond)

	ipcServer := overseer.NewIPCServer(sockPath, sup)
	require.NoError(t, ipcServer.Start())
	t.Cleanup(func() {
		if stopErr := ipcServer.Stop(); stopErr != nil {
			t.Logf("ipc server stop returned: %v", stopErr)
		}
	})

	client := overseer.NewIPCClient(sockPath)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Add dynamic seat worker
	addResp, err := client.Send(ctx, overseer.IPCRequest{
		Action: "add",
		Spec: &overseer.DaemonSpec{
			Name:          "seat-worker-dynamic",
			Description:   "Dynamic seat worker",
			Command:       []string{"agent", "seat-worker", "--agent-id", "peer-agent-dyn"},
			DesiredState:  overseer.DesiredStateDisabled,
			RestartPolicy: overseer.RestartPolicyNever,
		},
	})
	require.NoError(t, err)
	assert.True(t, addResp.Success)

	st, err := sup.GetStatus("seat-worker-dynamic")
	require.NoError(t, err)
	assert.Equal(t, "seat-worker-dynamic", st.Name)

	// Remove dynamic seat worker
	remResp, err := client.Send(ctx, overseer.IPCRequest{
		Action: "remove",
		Target: "seat-worker-dynamic",
	})
	require.NoError(t, err)
	assert.True(t, remResp.Success)

	_, err = sup.GetStatus("seat-worker-dynamic")
	assert.Error(t, err)
}

// CRIT-1797378277879681000-fc29cbcf: Static Floor Invariant: privileged-broker is registered
// opt-in (disabled by default) in overseer registry and persists enable/disable transitions.
func TestPrivilegedBrokerDefaultOptInAndPersistence(t *testing.T) {
	tempDir := t.TempDir()
	regPath := filepath.Join(tempDir, "registry.json")

	// Seed a legacy registry without privileged-broker to verify upgrade-safe opt-in seeding.
	legacyJSON := []byte(`{"daemons":{"scheduler":{"name":"scheduler","command":["scheduler","start","--foreground"],"desired_state":"enabled","restart_policy":"always","max_restarts":10}}}`)
	require.NoError(t, fileutil.WriteFile(regPath, legacyJSON, paths.FilePerm644))

	reg := overseer.NewRegistry(regPath)
	require.NoError(t, reg.Load())

	spec, ok := reg.Get("privileged-broker")
	require.True(t, ok, "privileged-broker must be auto-seeded into existing registries")
	assertPrivilegedBrokerDefaultSpec(t, spec)

	// Enable -> persist -> reload -> disable -> persist -> reload.
	require.NoError(t, reg.SetDesiredState("privileged-broker", overseer.DesiredStateEnabled))
	reloaded := overseer.NewRegistry(regPath)
	require.NoError(t, reloaded.Load())
	enabledSpec, ok := reloaded.Get("privileged-broker")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateEnabled, enabledSpec.DesiredState)

	require.NoError(t, reloaded.SetDesiredState("privileged-broker", overseer.DesiredStateDisabled))
	reloaded2 := overseer.NewRegistry(regPath)
	require.NoError(t, reloaded2.Load())
	disabledSpec, ok := reloaded2.Get("privileged-broker")
	require.True(t, ok)
	assert.Equal(t, overseer.DesiredStateDisabled, disabledSpec.DesiredState)
}

// CRIT-1797378286591035000-0549ca0a: Negative Adversarial Boundary: disabled privileged-broker
// never spawns or creates a socket; enabling launches `broker serve --quiet` and disabling stops cleanly.
func TestPrivilegedBrokerSupervisorLaunchAndDisabledBoundary(t *testing.T) {
	tempDir, _, reg := newLoadedRegistry(t)

	// Disable all other default daemons so only privileged-broker is exercised.
	for _, spec := range reg.List() {
		if spec.Name != "privileged-broker" {
			require.NoError(t, reg.SetDesiredState(spec.Name, overseer.DesiredStateDisabled))
		}
	}

	sup := newTestSupervisor(t, tempDir, reg)

	var launchMu sync.Mutex
	var launched []struct {
		exe  string
		args []string
	}
	sup.SetCommandExecutor(func(ctx context.Context, name string, args ...string) *exec.Cmd {
		launchMu.Lock()
		launched = append(launched, struct {
			exe  string
			args []string
		}{exe: name, args: append([]string(nil), args...)})
		launchMu.Unlock()

		// Spawn the test helper worker so the supervisor tracks a real supervised process.
		cmd := testkit.ManagedCommand(t, ctx, os.Args[0])
		cmd.Env = append(os.Environ(), "TEST_OVERSEER_HELPER=1", "TEST_OVERSEER_HELPER_MODE=worker")
		return cmd
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Reconcile while disabled: must NEVER spawn privileged-broker or create a socket.
	require.NoError(t, sup.Reconcile(ctx))
	launchMu.Lock()
	assert.Empty(t, launched, "disabled privileged-broker must never be spawned")
	launchMu.Unlock()

	st, err := sup.GetStatus("privileged-broker")
	require.NoError(t, err)
	assert.Equal(t, overseer.DesiredStateDisabled, st.DesiredState)
	assert.Equal(t, overseer.ActualStateStopped, st.ActualState)
	assert.Equal(t, 0, st.PID)

	brokerSock := filepath.Join(tempDir, ".zqk", "run", "zqk-privileged-broker.sock")
	assert.False(t, fileutil.Exists(brokerSock), "disabled privileged-broker must never create socket file")

	// 2. Enable privileged-broker: supervisor launches with ["broker", "serve", "--quiet"].
	require.NoError(t, sup.Enable(ctx, "privileged-broker"))

	launchMu.Lock()
	require.Len(t, launched, 1, "enabling privileged-broker must spawn exactly one process")
	assert.Equal(t, []string{"broker", "serve", "--quiet"}, launched[0].args)
	launchMu.Unlock()

	st, err = sup.GetStatus("privileged-broker")
	require.NoError(t, err)
	assert.Equal(t, overseer.DesiredStateEnabled, st.DesiredState)
	assert.Equal(t, overseer.ActualStateRunning, st.ActualState)
	assert.True(t, st.Supervised)
	assert.Greater(t, st.PID, 0)

	// 3. Disable privileged-broker: graceful stop transitions to stopped with PID 0.
	require.NoError(t, sup.Disable(ctx, "privileged-broker"))

	require.Eventually(t, func() bool {
		cur, getErr := sup.GetStatus("privileged-broker")
		return getErr == nil && cur.ActualState == overseer.ActualStateStopped && cur.PID == 0 && !cur.Supervised
	}, 2*time.Second, 25*time.Millisecond)
}

func TestPrivilegedBrokerOverseer_ASTAudit(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"registry.go", "supervisor.go", "registry_test.go"} {
		violations, err := auditor.AuditFile(file)
		require.NoError(t, err, "AST audit failed for %s", file)
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
				t.Errorf("Prohibited AST violation in %s [%s] %s at line %d: %s", file, v.Severity, v.Type, v.Pos.Line, v.Message)
			}
		}
	}
}

func TestRegistry_ConcurrentSave_UniqueTempFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")

	// Seed initial file on disk.
	seed := overseer.NewRegistry(regPath)
	require.NoError(t, seed.Load())

	const writers = 8
	const iters = 10
	var wg sync.WaitGroup
	errCh := make(chan error, writers*iters)
	start := make(chan struct{})

	for range writers {
		wg.Add(1)
		goroutinelabels.NewGoroutine("overseer_registry_test", "concurrent registry Save").StartSimple(func() {
			defer wg.Done()
			reg := overseer.NewRegistry(regPath)
			if err := reg.Load(); err != nil {
				errCh <- err
				return
			}
			<-start
			for range iters {
				if err := reg.Save(); err != nil {
					errCh <- err
					return
				}
			}
		})
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		require.NoError(t, err, "concurrent Registry.Save must not fail on shared .tmp path")
	}

	// Verify registry reloads cleanly and no stray .tmp files remain.
	reloaded := overseer.NewRegistry(regPath)
	require.NoError(t, reloaded.Load())
	entries, err := fileutil.ReadDir(dir)
	require.NoError(t, err)
	for _, entry := range entries {
		assert.Equal(t, "registry.json", entry.Name(), "unexpected leftover temp file %s", entry.Name())
	}
}

func TestRegistryLoad_DropsBareAccountAPIKeyFromStoredDaemonEnv(t *testing.T) {
	tempDir := t.TempDir()
	regPath := filepath.Join(tempDir, "registry.json")
	stored := `{
  "daemons": {
    "privileged-writer": {
      "name": "privileged-writer",
      "description": "writer",
      "command": ["object", "daemon"],
      "desired_state": "enabled",
      "restart_policy": "always",
      "max_restarts": 10,
      "env": {
        "ZQK_IS_DAEMON": "1",
        "ZQK_API_KEY": "ACC-SYSTEM"
      }
    }
  }
}`
	require.NoError(t, fileutil.WriteFile(regPath, []byte(stored), 0o600))
	reg := overseer.NewRegistry(regPath)
	require.NoError(t, reg.Load())
	spec, ok := reg.Get("privileged-writer")
	require.True(t, ok)
	_, hasKey := spec.Env["ZQK_API_KEY"]
	assert.False(t, hasKey, "stored bare ACC-* API keys must be dropped so daemon auth can use signed credentials")
}
