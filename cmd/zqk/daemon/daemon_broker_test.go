package daemon

import (
	"context"
	"encoding/json"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"gopkg.in/yaml.v3"
)

type daemonStatusPayload struct {
	OverseerRunning bool                    `json:"overseer_running"`
	OverseerStatus  string                  `json:"overseer_status"`
	Daemons         []overseer.DaemonStatus `json:"daemons"`
}

func parseStatusJSON(t *testing.T, raw string) daemonStatusPayload {
	t.Helper()
	var payload daemonStatusPayload
	require.NoError(t, json.Unmarshal([]byte(raw), &payload))
	return payload
}

func assertBrokerStatusState(t *testing.T, projectRoot string, wantDesired overseer.DesiredState, wantActual overseer.ActualState) overseer.DaemonStatus {
	t.Helper()
	raw, err := executeDaemonCmd(t, projectRoot, "status", "privileged-broker", "--format", "json")
	require.NoError(t, err)
	payload := parseStatusJSON(t, raw)
	require.Len(t, payload.Daemons, 1)
	st := payload.Daemons[0]
	assert.Equal(t, "privileged-broker", st.Name)
	assert.Equal(t, wantDesired, st.DesiredState)
	assert.Equal(t, wantActual, st.ActualState)
	return st
}

func TestDaemonBroker_DefaultDisabledAndStatusFormats(t *testing.T) {
	projectRoot := setupTestProject(t)

	// 1. JSON format: privileged-broker exists and defaults to disabled/stopped.
	st := assertBrokerStatusState(t, projectRoot, overseer.DesiredStateDisabled, overseer.ActualStateStopped)
	assert.Equal(t, 0, st.PID)
	assert.False(t, st.Supervised)

	// 2. YAML format parity.
	yamlOut, err := executeDaemonCmd(t, projectRoot, "status", "privileged-broker", "--format", "yaml")
	require.NoError(t, err)
	var yamlPayload map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlPayload))
	assert.Contains(t, yamlOut, "privileged-broker")
	assert.Contains(t, yamlOut, "disabled")

	// 3. Table format parity.
	tableOut, err := executeDaemonCmd(t, projectRoot, "status", "privileged-broker", "--format", "table")
	require.NoError(t, err)
	assert.Contains(t, tableOut, "privileged-broker")
	assert.Contains(t, tableOut, "disabled")

	// 4. Default disabled daemon is excluded from --enabled-only.
	enabledOut, err := executeDaemonCmd(t, projectRoot, "status", "--enabled-only", "--format", "json")
	require.NoError(t, err)
	assert.NotContains(t, daemonNames(parseStatusJSON(t, enabledOut).Daemons), "privileged-broker")
}

func TestDaemonBroker_OfflineEnableDisableStatusRoundTrip(t *testing.T) {
	projectRoot := setupTestProject(t)

	// Enable offline.
	enableOut, err := executeDaemonCmd(t, projectRoot, "enable", "privileged-broker", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, enableOut, `"daemon": "privileged-broker"`)
	assert.Contains(t, enableOut, `"desired": "enabled"`)

	assertBrokerStatusState(t, projectRoot, overseer.DesiredStateEnabled, overseer.ActualStateStopped)

	enabledOnlyOut, err := executeDaemonCmd(t, projectRoot, "status", "--enabled-only", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, daemonNames(parseStatusJSON(t, enabledOnlyOut).Daemons), "privileged-broker")

	// Disable offline.
	disableOut, err := executeDaemonCmd(t, projectRoot, "disable", "privileged-broker", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, disableOut, `"daemon": "privileged-broker"`)
	assert.Contains(t, disableOut, `"desired": "disabled"`)

	assertBrokerStatusState(t, projectRoot, overseer.DesiredStateDisabled, overseer.ActualStateStopped)

	enabledAfterOut, err := executeDaemonCmd(t, projectRoot, "status", "--enabled-only", "--format", "json")
	require.NoError(t, err)
	assert.NotContains(t, daemonNames(parseStatusJSON(t, enabledAfterOut).Daemons), "privileged-broker")
}

func TestDaemonBroker_LiveSupervisionEnableRestartDisable(t *testing.T) {
	projectRoot := setupTestProject(t)

	// Disable all other default daemons before starting the live overseer so only privileged-broker is exercised.
	reg, err := loadDaemonRegistry(projectRoot)
	require.NoError(t, err)
	for _, spec := range reg.List() {
		if spec.Name != "privileged-broker" {
			require.NoError(t, reg.SetDesiredState(spec.Name, overseer.DesiredStateDisabled))
		}
	}

	_, sup := setupRunningOverseer(t, projectRoot)

	var launchMu sync.Mutex
	var launchedArgs [][]string
	sup.SetCommandExecutor(func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		launchMu.Lock()
		launchedArgs = append(launchedArgs, append([]string(nil), args...))
		launchMu.Unlock()
		return testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", "sleep 30")
	})

	supCtx, supCancel := context.WithCancel(context.Background())
	require.NoError(t, sup.Start(supCtx, 50*time.Millisecond))
	t.Cleanup(func() {
		supCancel()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		if stopErr := sup.Stop(stopCtx); stopErr != nil {
			t.Logf("supervisor stop returned: %v", stopErr)
		}
	})

	// 1. Initial live status shows privileged-broker disabled & stopped.
	initOut, err := executeDaemonCmd(t, projectRoot, "status", "privileged-broker", "--format", "json")
	require.NoError(t, err)
	initPayload := parseStatusJSON(t, initOut)
	assert.True(t, initPayload.OverseerRunning)
	require.Len(t, initPayload.Daemons, 1)
	assert.Equal(t, overseer.DesiredStateDisabled, initPayload.Daemons[0].DesiredState)
	assert.Equal(t, overseer.ActualStateStopped, initPayload.Daemons[0].ActualState)

	// 2. Enable via CLI launches `broker serve --quiet` under supervision.
	_, err = executeDaemonCmd(t, projectRoot, "enable", "privileged-broker", "--format", "json")
	require.NoError(t, err)

	launchMu.Lock()
	require.Len(t, launchedArgs, 1)
	assert.Equal(t, []string{"broker", "serve", "--quiet"}, launchedArgs[0])
	launchMu.Unlock()

	runningSt := assertBrokerStatusState(t, projectRoot, overseer.DesiredStateEnabled, overseer.ActualStateRunning)
	assert.True(t, runningSt.Supervised)
	firstPID := runningSt.PID
	assert.Greater(t, firstPID, 0)

	// 3. Restart via CLI spawns a fresh supervised process with a new PID.
	_, err = executeDaemonCmd(t, projectRoot, "restart", "privileged-broker", "--format", "json")
	require.NoError(t, err)

	waitForBrokerStatus(t, projectRoot, 3*time.Second, func(st overseer.DaemonStatus) bool {
		return st.ActualState == overseer.ActualStateRunning &&
			st.Supervised &&
			st.PID > 0 &&
			st.PID != firstPID
	})

	// 4. Disable via CLI cleanly stops the broker daemon.
	_, err = executeDaemonCmd(t, projectRoot, "disable", "privileged-broker", "--format", "json")
	require.NoError(t, err)

	waitForBrokerStatus(t, projectRoot, 2*time.Second, func(st overseer.DaemonStatus) bool {
		return st.DesiredState == overseer.DesiredStateDisabled &&
			st.ActualState == overseer.ActualStateStopped &&
			st.PID == 0 &&
			!st.Supervised
	})
}

func waitForBrokerStatus(t *testing.T, projectRoot string, timeout time.Duration, pred func(overseer.DaemonStatus) bool) {
	t.Helper()
	require.Eventually(t, func() bool {
		out, cmdErr := executeDaemonCmd(t, projectRoot, "status", "privileged-broker", "--format", "json")
		if cmdErr != nil {
			return false
		}
		p := parseStatusJSON(t, out)
		return len(p.Daemons) == 1 && pred(p.Daemons[0])
	}, timeout, 25*time.Millisecond)
}

func TestDaemonBroker_InvalidDaemonFailClosed(t *testing.T) {
	// 1. Offline fail-closed rejection.
	offlineRoot := setupTestProject(t)
	for _, verb := range []string{"enable", "disable", "status", "restart"} {
		_, err := executeDaemonCmd(t, offlineRoot, verb, "privileged-broker-nonexistent")
		require.Error(t, err, "offline %s must fail closed for unknown daemon", verb)
	}

	// 2. Online fail-closed rejection via running overseer IPC.
	onlineRoot := setupTestProject(t)
	srv, sup := setupRunningOverseer(t, onlineRoot)
	require.NotNil(t, srv)
	require.NotNil(t, sup)
	for _, verb := range []string{"enable", "disable", "status", "restart"} {
		_, err := executeDaemonCmd(t, onlineRoot, verb, "privileged-broker-nonexistent")
		require.Error(t, err, "online %s must fail closed for unknown daemon", verb)
	}
}

func TestDaemonBroker_ASTAudit(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	violations, err := auditor.AuditFile("daemon_broker_test.go")
	require.NoError(t, err)
	for _, v := range violations {
		if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
			t.Errorf("Prohibited AST violation in daemon_broker_test.go [%s] %s at line %d: %s", v.Severity, v.Type, v.Pos.Line, v.Message)
		}
	}
}
