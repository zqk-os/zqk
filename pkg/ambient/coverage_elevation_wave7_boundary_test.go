// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package ambient

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/liveness"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAmbientWave7_EventHubAsyncAuditPaths(t *testing.T) {
	metricsrecording.EnterAllowAsyncAuditMetricsEvents()
	defer metricsrecording.LeaveAllowAsyncAuditMetricsEvents()

	root := t.TempDir()
	secCtx := pkgctx.NewSystemSecurityContext()
	hub := NewEventHub().(*eventHubImpl)
	hub.handlers[EventTypeFilesystem] = append(hub.handlers[EventTypeFilesystem], nil)
	hub.EnableEventSourcing(root, secCtx)

	now := time.Now().UTC()
	for _, payload := range []any{
		map[string]any{"file": "docs/guide.md"},
		map[string]any{"file": "specs/schema.yaml"},
		map[string]any{"file": "specs/config.json"},
		map[string]any{"note": "plain audit"},
	} {
		require.NoError(t, hub.Publish(context.Background(), Event{
			Type:      EventTypeFilesystem,
			Payload:   payload,
			Timestamp: now,
		}))
	}
	hub.WaitForAudits()

	// File-as-directory project root exercises CreateAuditEventWithBuilder error swallowing.
	blocker := filepath.Join(root, "root-is-file")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("x")))
	hub.EnableEventSourcing(blocker, secCtx)
	require.NoError(t, hub.Publish(context.Background(), Event{
		Type:      EventTypeSession,
		Payload:   map[string]any{"file": "a.md"},
		Timestamp: now,
	}))
	hub.WaitForAudits()
}

func TestAmbientWave7_TelemetryJSONSyncFormatAndIOBoundaries(t *testing.T) {
	t.Parallel()

	// Top-level zero, mesh_metrics non-zero populates top-level fields.
	fromMesh, err := FromJSON([]byte(`{"status":"running","mesh_metrics":{"consensus_leases_active":2,"consensus_committed":3,"consensus_revoked":1,"reflex_actions_total":4,"reflex_realign_count":5}}`))
	require.NoError(t, err)
	assert.Equal(t, 2, fromMesh.ConsensusLeasesActive)
	assert.Equal(t, uint64(3), fromMesh.ConsensusCommitted)
	assert.Equal(t, uint64(1), fromMesh.ConsensusRevoked)
	assert.Equal(t, uint64(4), fromMesh.ReflexActionsTotal)
	assert.Equal(t, uint64(5), fromMesh.ReflexRealignCount)

	// Top-level non-zero, mesh_metrics zero populates mesh_metrics and FormatReport fallbacks.
	fromTop, err := FromJSON([]byte(`{"status":"running","consensus_leases_active":7,"consensus_committed":8,"consensus_revoked":9,"reflex_actions_total":10,"reflex_realign_count":11}`))
	require.NoError(t, err)
	assert.Equal(t, 7, fromTop.MeshMetrics.ConsensusLeasesActive)
	assert.Equal(t, uint64(8), fromTop.MeshMetrics.ConsensusCommitted)
	assert.Equal(t, uint64(9), fromTop.MeshMetrics.ConsensusRevoked)
	assert.Equal(t, uint64(10), fromTop.MeshMetrics.ReflexActionsTotal)
	assert.Equal(t, uint64(11), fromTop.MeshMetrics.ReflexRealignCount)

	// Zero MeshMetrics with non-zero top-level hits FormatReport fallback branches.
	rep := &AmbientTelemetryReport{
		Status:                TelemetryStatusRunning,
		ConsensusLeasesActive: 1,
		ConsensusCommitted:    2,
		ConsensusRevoked:      3,
		ReflexActionsTotal:    4,
		ReflexRealignCount:    5,
	}
	assert.Contains(t, rep.SummaryTable(), "Consensus Leases:     1 active")

	// Nil Components map accessors.
	_, ok := rep.GetComponent("missing")
	assert.False(t, ok)
	assert.Nil(t, rep.GetComponents())
	rep.SetComponent(ComponentHealth{Name: "engine", Status: TelemetryStatusHealthy})
	gotComp, ok := rep.GetComponent("engine")
	assert.True(t, ok)
	assert.Equal(t, TelemetryStatusHealthy, gotComp.Status)

	// Invalid JSON and degraded empty-status defaults.
	_, err = FromJSON([]byte("{invalid"))
	require.Error(t, err)
	deg := DegradedTelemetryReport("", "reason")
	assert.Equal(t, TelemetryStatusDegraded, deg.Status)
}

func TestAmbientWave7_TelemetryLoadAndEmitNegativeBoundaries(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Reading a directory triggers non-ENOENT error path in SafeLoadTelemetryReport.
	_, err := SafeLoadTelemetryReport(dir)
	require.ErrorIs(t, err, ErrCorruptAmbientState)

	// Empty JSON object exercises default Status/Components/CircuitBreakerStatus initialization.
	emptyObjPath := filepath.Join(dir, "empty-obj.json")
	require.NoError(t, fileutil.WriteStandardFile(emptyObjPath, []byte(`{}`)))
	loaded, err := SafeLoadTelemetryReport(emptyObjPath)
	require.NoError(t, err)
	assert.Equal(t, TelemetryStatusUnknown, loaded.Status)
	assert.Equal(t, CircuitBreakerStatusClosed, loaded.CircuitBreakerStatus)
	assert.NotNil(t, loaded.Components)

	// Canceled context and zero-timeout emit paths.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan *AmbientTelemetryReport, 1)
	rep := NewAmbientTelemetryReport()
	require.ErrorIs(t, EmitTelemetryReport(canceledCtx, ch, rep), context.Canceled)
	require.NoError(t, EmitTelemetryReportWithTimeout(context.Background(), ch, rep, 0))
}

func TestAmbientWave7_HolonTelemetryStateAndEmitBoundaries(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	agg := NewHolonTelemetryAggregatorWithLimit(nil, nil, nil, 1)

	// Missing path fails RestoreState.
	_, err := agg.RestoreState(filepath.Join(dir, "nope.json"))
	require.Error(t, err)

	// Directory path hits generic read error branch in LoadTelemetryStateFile.
	_, err = LoadTelemetryStateFile(dir)
	require.ErrorIs(t, err, ErrCorruptAmbientState)

	// Valid empty JSON defaults HealthStatus to quiescent and exercises history ring eviction.
	snapPath := filepath.Join(dir, "snap.json")
	require.NoError(t, fileutil.WriteStandardFile(snapPath, []byte(`{}`)))
	snap, err := agg.RestoreState(snapPath)
	require.NoError(t, err)
	assert.Equal(t, TelemetryHealthQuiescent, snap.HealthStatus)
	_, err = agg.RestoreState(snapPath)
	require.NoError(t, err)

	// EmitTelemetryToChannel & EmitTelemetryWithTimeout boundary paths.
	ch := make(chan *MiddleBrainTelemetrySnapshot, 1)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, EmitTelemetryToChannel(canceledCtx, ch, snap), context.Canceled)
	require.ErrorIs(t, EmitTelemetryWithTimeout(context.Background(), nil, snap, time.Millisecond), ErrNilTelemetryChannel)
	require.NoError(t, EmitTelemetryWithTimeout(context.Background(), ch, snap, 0))
	require.ErrorIs(t, EmitTelemetryWithTimeout(canceledCtx, ch, snap, time.Second), context.Canceled)
}

func newSingleTaskArbiter(t *testing.T) *ConsensusArbiter {
	t.Helper()
	arbCfg := DefaultConsensusArbiterConfig()
	arbCfg.MaxTasks = 1
	arb, err := NewConsensusArbiterWithConfig(arbCfg)
	require.NoError(t, err)
	return arb
}

func newSingleLeaseObserver(t *testing.T, cfg SwarmDispatcherConfig) (*BacklogObserver, *ConsensusArbiter) {
	t.Helper()
	arb := newSingleTaskArbiter(t)
	cfg.MaxConcurrentLeases = 1
	obs, err := NewBacklogObserver(cfg, arb)
	require.NoError(t, err)
	return obs, arb
}

func TestAmbientWave7_SwarmDispatchValidationAndCapacityErrors(t *testing.T) {
	t.Parallel()

	arb := newSingleTaskArbiter(t)

	// NewBacklogObserver error and default buffer branches.
	badCfg := DefaultSwarmDispatchConfig()
	badCfg.MaxConcurrentLeases = 0
	_, err := NewBacklogObserver(badCfg, arb)
	require.Error(t, err)
	_, err = NewBacklogObserver(DefaultSwarmDispatchConfig(), nil)
	require.ErrorIs(t, err, ErrNilConsensusBinding)

	cfg := DefaultSwarmDispatchConfig()
	cfg.ChannelBufferSize = 0
	obs, obsArb := newSingleLeaseObserver(t, cfg)
	assert.NotNil(t, obsArb)
	obs.config.CheckInterval = 0
	obs.config.HeartbeatTimeout = 0

	// Nil receiver lock helper & Stop when not running.
	require.ErrorIs(t, (*BacklogObserver)(nil).RecordHeartbeat("seat-1"), ErrNilBacklogObserver)
	require.NoError(t, obs.Stop())

	// Start/already-running/Stop lifecycle with default CheckInterval.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, obs.Start(ctx))
	require.ErrorIs(t, obs.Start(ctx), ErrObserverAlreadyRunning)
	require.NoError(t, obs.Stop())

	// Seat validation, default HeartbeatTimeout, and stale seat detection.
	require.ErrorIs(t, obs.RegisterPeerSeat(" ", "worker"), ErrInvalidWorkerID)
	require.NoError(t, obs.RegisterPeerSeat("seat-1", "worker"))
	assert.Contains(t, obs.HealthySeats(), "seat-1")
	assert.True(t, obs.IsSeatHealthy("seat-1"))
	obs.mu.Lock()
	obs.seats["seat-1"].LastSeen = time.Now().Add(-2 * DefaultSwarmHeartbeatTimeout)
	obs.mu.Unlock()
	assert.False(t, obs.IsSeatHealthy("seat-1"))
}

func TestAmbientWave7_SwarmDispatchLeaseAndRevokeErrors(t *testing.T) {
	t.Parallel()

	cfg := DefaultSwarmDispatchConfig()
	obs, arb := newSingleLeaseObserver(t, cfg)

	// DispatchLease argument and capacity/arbiter error paths.
	_, err := obs.DispatchLease("", "seat-1", 0)
	require.ErrorIs(t, err, ErrInvalidTaskID)
	_, err = obs.DispatchLease("task-1", "", 0)
	require.ErrorIs(t, err, ErrInvalidWorkerID)

	// Pre-lease task-1 directly in arbiter so DispatchLease hits arbiter.LeaseTask error.
	_, err = arb.ProposeTask("task-1", nil)
	require.NoError(t, err)
	_, err = arb.LeaseTask("task-1", "other-seat", time.Minute)
	require.NoError(t, err)
	_, err = obs.DispatchLease("task-1", "seat-1", 0)
	require.Error(t, err)

	// Closing arbiter exercises ProposeTask error paths in DispatchLease, EnqueuePlannedBLI, and DetectAndLeaseTasks.
	require.NoError(t, arb.Close())
	_, err = obs.DispatchLease("task-2", "seat-1", time.Second)
	require.Error(t, err)
	require.Error(t, obs.EnqueuePlannedBLI("task-2"))

	// DetectAndLeaseTasks returns error when DispatchLease fails.
	require.NoError(t, obs.RegisterPeerSeat("seat-1", "worker"))
	_, err = obs.DetectAndLeaseTasks([]string{"task-2"})
	require.Error(t, err)

	// Nil leaseCh and nil arbiter branches.
	rawObs := &BacklogObserver{
		config: cfg,
		leases: make(map[string]*SwarmTaskLease),
	}
	assert.False(t, rawObs.PublishLease(SwarmTaskLease{TaskID: "t"}))
	_, err = rawObs.DispatchLease("t", "seat-1", time.Second)
	require.ErrorIs(t, err, ErrNilConsensusBinding)
	require.NoError(t, rawObs.RevokeLease("t"))
}

func TestAmbientWave7_SwarmLoopStateAndObserverBoundaries(t *testing.T) {
	t.Parallel()

	// NewSwarmLoopState default buffer, PublishEvent zero timestamp, nil channel, full channel.
	ls := NewSwarmLoopState(0)
	assert.NotNil(t, ls.EventStream())
	assert.True(t, ls.PublishEvent(SwarmTaskEvent{ID: "e1", EventType: TaskEventClaimed}))

	small := NewSwarmLoopState(1)
	assert.True(t, small.PublishEvent(SwarmTaskEvent{ID: "e1", EventType: TaskEventClaimed}))
	assert.False(t, small.PublishEvent(SwarmTaskEvent{ID: "e2", EventType: TaskEventClaimed}))
	nilChState := &SwarmLoopState{}
	assert.False(t, nilChState.PublishEvent(SwarmTaskEvent{ID: "e3", EventType: TaskEventClaimed}))

	// Duplicate and quarantined enqueue rejection, nil IsQuarantined.
	assert.True(t, ls.Enqueue("t-dup"))
	assert.False(t, ls.Enqueue("t-dup"))
	_, quarantined := ls.RecordRetry("t-q", "failed", 0)
	assert.True(t, quarantined)
	assert.False(t, ls.Enqueue("t-q"))
	q, qReason := (*SwarmLoopState)(nil).IsQuarantined("t-q")
	assert.False(t, q)
	assert.Empty(t, qReason)

	// Observer LoopState, EnqueueTask, CompleteTask/YieldTask/AutoClaimTick error branches.
	arb := newSingleTaskArbiter(t)
	cfg := DefaultSwarmDispatchConfig()
	cfg.MaxRetries = 0
	cfg.MaxClaimsPerSeat = 0
	obs, err := NewBacklogObserver(cfg, arb)
	require.NoError(t, err)
	assert.NotNil(t, obs.LoopState())
	assert.True(t, obs.EnqueueTask("t-1"))
	assert.False(t, obs.EnqueueTask("t-1")) // duplicate
	_, err = arb.ProposeTask("t-committed", nil)
	require.NoError(t, err)
	_, err = arb.LeaseTask("t-committed", "seat-x", time.Minute)
	require.NoError(t, err)
	require.NoError(t, arb.CommitTask("t-committed", "seat-x"))
	assert.False(t, obs.EnqueueTask("t-committed")) // arbiter rejects committed task

	require.ErrorIs(t, obs.CompleteTask("", "s"), ErrInvalidTaskID)
	require.ErrorIs(t, obs.CompleteTask("t-1", ""), ErrInvalidWorkerID)

	// Lease and tamper arbiter state to trigger CommitTask & RevokeTask errors, plus YieldTask default MaxRetries.
	require.NoError(t, obs.RegisterPeerSeat("seat-1", "worker"))
	assert.Equal(t, 1, obs.AutoClaimTick(context.Background()))
	require.NoError(t, obs.YieldTask("t-1", "seat-1", "retry me"))

	// Force local lease entry whose arbiter task does not exist to trigger arbiter error paths.
	obs.mu.Lock()
	obs.leases["ghost-complete"] = &SwarmTaskLease{TaskID: "ghost-complete", PeerSeatID: "seat-1"}
	obs.leases["ghost-yield"] = &SwarmTaskLease{TaskID: "ghost-yield", PeerSeatID: "seat-1"}
	obs.mu.Unlock()
	require.Error(t, obs.CompleteTask("ghost-complete", "seat-1"))
	require.Error(t, obs.YieldTask("ghost-yield", "seat-1", "why"))

	// AutoClaimTick dispatch error branch when arbiter is closed.
	require.NoError(t, arb.Close())
	obs.loopState.Enqueue("overflow-task")
	assert.Equal(t, 0, obs.AutoClaimTick(context.Background()))
}

func TestAmbientWave7_EngineConfigFallbacksAndSaveErrors(t *testing.T) {
	t.Parallel()

	// Validate invalid alias subconfigs (ConsensusArbiterConfig, ReflexLoopConfig, SwarmDispatcherConfig).
	base := DefaultAmbientEngineConfig()
	badCon := DefaultConsensusArbiterConfig()
	badCon.MaxTasks = 0
	c1 := base
	c1.ConsensusArbiterConfig = &badCon
	require.Error(t, c1.Validate())

	badRef := DefaultReflexConfig()
	badRef.MaxAllowedLatency = 0
	c2 := base
	c2.ReflexLoopConfig = &badRef
	require.Error(t, c2.Validate())

	badSwarm := DefaultSwarmDispatchConfig()
	badSwarm.MaxConcurrentLeases = 0
	c3 := base
	c3.SwarmDispatcherConfig = &badSwarm
	require.Error(t, c3.Validate())

	// NewAmbientEngine fallback selection when primary pointers are nil.
	cFallback := DefaultAmbientEngineConfig()
	cFallback.ConsensusConfig = nil
	cFallback.ReflexConfig = nil
	cFallback.SwarmDispatchConfig = nil
	eng1, err := NewAmbientEngine(cFallback)
	require.NoError(t, err)
	assert.NotNil(t, eng1)

	cNoSwarm := DefaultAmbientEngineConfig()
	cNoSwarm.SwarmDispatchConfig = nil
	cNoSwarm.SwarmDispatcherConfig = nil
	eng2, err := NewAmbientEngine(cNoSwarm)
	require.NoError(t, err)
	assert.NotNil(t, eng2)

	// Invalid transition Stopping -> Stopping hits Transition guard.
	eng2.mu.Lock()
	eng2.state = EngineStateStopping
	eng2.mu.Unlock()
	require.Error(t, eng2.Transition(EngineStateStopping))

	// SaveTelemetryReport to a directory path fails and joins errors.
	require.Error(t, eng1.SaveTelemetryReport(t.TempDir()))
}

func TestAmbientWave7_EngineLifecycleStartStopHealthAndResilience(t *testing.T) {
	t.Parallel()

	// Start with nil ctx & zero TickInterval; Stop with zero GracefulStopTimeout.
	eng, err := NewAmbientEngine(DefaultAmbientEngineConfig())
	require.NoError(t, err)
	eng.config.TickInterval = 0
	eng.config.GracefulStopTimeout = 0
	var nilCtx context.Context
	require.NoError(t, eng.Start(nilCtx))
	require.NoError(t, eng.Stop())

	// Status/Telemetry with active epoch, checkpoint, closed regulator, open circuit, ischemic holon.
	eng2, err := NewAmbientEngine(DefaultAmbientEngineConfig())
	require.NoError(t, err)
	require.NoError(t, eng2.epochSynchronizer.RegisterParticipant("p-1"))
	_, err = eng2.epochSynchronizer.StartEpoch(context.Background(), 1)
	require.NoError(t, err)
	require.NoError(t, eng2.backpressureRegulator.Close())
	require.NoError(t, eng2.faultIsolator.Trip())
	dt := liveness.NewDecayTracker(nil, nil)
	dt.RecordPulse(&liveness.PulsePacket{HolonID: "h-1", PID: 1, CadenceMS: 1, Timestamp: time.Now().UnixMilli()})
	dt.Sweep(time.Now().Add(time.Hour))
	eng2.decayTracker = dt
	eng2.livenessListener = &liveness.PulseListener{}

	st := eng2.Status()
	assert.Equal(t, "closed", st.Subcomponents["backpressure_regulator"])
	assert.NotEqual(t, "ready", st.Subcomponents["epoch_synchronizer"])
	assert.Equal(t, uint64(1), eng2.Telemetry().EpochNumber)
	rep := eng2.TelemetryReport()
	assert.Equal(t, TelemetryStatusDegraded, rep.Components["fault_isolator"].Status)
	assert.Equal(t, TelemetryStatusDegraded, rep.Components["liveness_listener"].Status)

	// Checkpoint fallback when CurrentEpoch is nil.
	_, err = eng2.epochSynchronizer.ArriveAtBarrier(context.Background(), "p-1", 1, "state-hash-1")
	require.NoError(t, err)
	_, err = eng2.epochSynchronizer.CommitEpoch(context.Background(), 1)
	require.NoError(t, err)
	assert.Equal(t, uint64(1), eng2.Telemetry().EpochNumber)
}

func TestAmbientWave7_EngineStopTimeoutSubErrorsAndResilience(t *testing.T) {
	t.Parallel()

	// Stop timeout branch with unclosed supervisorDone channel.
	timeoutEng := &AmbientEngine{
		state:          EngineStateRunning,
		supervisorDone: make(chan struct{}),
		config:         AmbientEngineConfig{GracefulStopTimeout: time.Millisecond},
	}
	err := timeoutEng.Stop()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")

	// Start failure propagation when reflexLoop is already closed.
	engFailStart, err := NewAmbientEngine(DefaultAmbientEngineConfig())
	require.NoError(t, err)
	require.NoError(t, engFailStart.reflexLoop.Close())
	require.Error(t, engFailStart.Start(context.Background()))
	// Drain supervisor goroutine started before reflexLoop failed.
	engFailStart.mu.Lock()
	cancel := engFailStart.cancelFn
	engFailStart.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	engFailStart.supervisorWg.Wait()
	require.NoError(t, engFailStart.consensusArbiter.Stop())

	// SafeExecute on already-stopped engine exercises Transition(EngineStateDegraded) error path.
	engRes, err := NewAmbientEngine(DefaultAmbientEngineConfig())
	require.NoError(t, err)
	recovered := engRes.SafeExecute(func() { panic("boom-stopped") })
	assert.Equal(t, "boom-stopped", recovered)

	// SubmitIntent when backpressure rejects or intentStream is closed.
	require.NoError(t, engRes.Transition(EngineStateStarting))
	require.NoError(t, engRes.Transition(EngineStateRunning))
	require.NoError(t, engRes.backpressureRegulator.Close())
	evt := IntentEvent{ID: "evt-1", AgentID: "agent-1", Intent: "ping", Timestamp: time.Now()}
	require.ErrorIs(t, engRes.SubmitIntent(evt), ErrEventRejected)
}

func TestAmbientWave7_ReflexLoopFaultIsolatorAndSuspensionBoundaries(t *testing.T) {
	t.Parallel()

	// ReflexLoop: Start(nil), Close while running, idempotent second Close, Start after Close, Stop when idle.
	rl := NewReflexLoop()
	var nilCtx context.Context
	require.NoError(t, rl.Start(nilCtx))
	require.NoError(t, rl.Close())
	require.NoError(t, rl.Close())
	require.Error(t, rl.Start(context.Background()))

	rlIdle := NewReflexLoop()
	require.NoError(t, rlIdle.Stop())

	// FaultIsolator: invalid NumBuckets rejection and unknown CircuitBreakerState default switch branches.
	fiCfg := DefaultFaultIsolatorConfig()
	fiCfg.NumBuckets = 0
	_, err := NewFaultIsolator(fiCfg)
	require.Error(t, err)
	fi := DefaultFaultIsolator()
	fi.mu.Lock()
	fi.state = CircuitBreakerState("unknown_state")
	fi.mu.Unlock()
	require.ErrorIs(t, fi.Allow(), ErrCircuitOpen)
	require.NoError(t, fi.RecordResult(true))

	// Suspension: WriteCompressedSnapshot error (file blocker) & WakeContext empty snapshot.
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	stateDir := filepath.Join(root, paths.ProjectStateDir)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(stateDir, "suspended_agents"), []byte("blocker")))
	_, err = SuspendContext(root, "agent-blocked", map[string]any{"k": "v"}, logger)
	require.Error(t, err)

	root2 := t.TempDir()
	emptySnapPath := filepath.Join(root2, paths.ProjectStateDir, "suspended_agents", "empty-agent"+storage.CompressedSnapshotFileExtension)
	cs, err := storage.CreateCompressedSnapshot([]map[string]any{}, time.Now().UTC(), logger)
	require.NoError(t, err)
	require.NoError(t, storage.WriteCompressedSnapshot(cs, emptySnapPath))
	_, err = WakeContext(root2, "empty-agent", logger)
	require.Error(t, err)
}

func TestAmbientWave7_AutoMergePredictiveAndHeuristicsErrors(t *testing.T) {
	t.Parallel()

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	pr := PR{Number: 42, Title: "Boundary PR", HeadRefName: "feat/boundary", Mergeable: "MERGEABLE"}
	for _, failStep := range []string{"worktree_add", "worktree_rm", "build", "verify", "merge"} {
		d := NewAutoMergeDaemon(logger)
		d.execFn = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
			isMatch := (failStep == "worktree_add" && name == gitCmd && len(arg) > 1 && arg[1] == "add") ||
				(failStep == "worktree_rm" && name == gitCmd && len(arg) > 1 && arg[1] == "remove") ||
				(failStep == "build" && name == "make" && len(arg) > 0 && arg[0] == "build-all") ||
				(failStep == "verify" && name == "make" && len(arg) > 0 && arg[0] == "verify") ||
				(failStep == "merge" && name == ghCmd && len(arg) > 1 && arg[1] == "merge")
			if isMatch {
				return testkit.ManagedCommand(t, ctx, "false")
			}
			return testkit.ManagedCommand(t, ctx, "echo", "ok")
		}
		err := d.verifyAndMerge(context.Background(), pr)
		if failStep == "worktree_rm" {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}

	// poll logs verifyAndMerge errors cleanly.
	dPoll := NewAutoMergeDaemon(logger)
	prJSON, err := json.Marshal([]PR{pr})
	require.NoError(t, err)
	dPoll.execFn = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		if name == ghCmd && len(arg) > 1 && arg[1] == "list" {
			return testkit.ManagedCommand(t, ctx, "echo", string(prJSON))
		}
		return testkit.ManagedCommand(t, ctx, "false")
	}
	dPoll.poll(context.Background())

	// Predictive & Heuristics non-map payload and publish/write error paths.
	hub := NewEventHub()
	rootFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteStandardFile(rootFile, []byte("x")))
	assert.NotNil(t, NewPredictiveTaskSpawner(hub))
	assert.NotNil(t, NewCoachHeuristicsWithRoot(hub, rootFile))
	hub.Subscribe(EventTypeSession, func(context.Context, Event) error { return errors.New("session fail") })

	require.NoError(t, hub.Publish(context.Background(), Event{Type: EventTypeFilesystem, Payload: "not-a-map"}))
	require.NoError(t, hub.Publish(context.Background(), Event{Type: EventTypeFilesystem, Payload: map[string]any{
		objects.FieldKeyTargetID:  filepath.Join(rootFile, "missing.go"),
		objects.FieldKeyOperation: "CREATE",
		objects.FieldKeySource:    "fswatcher",
	}}))
	require.Error(t, hub.Publish(context.Background(), Event{Type: EventTypeFilesystem, Payload: map[string]any{
		objects.FieldKeyTargetID:  filepath.Join(paths.ProcessDir, "backlog_items", "BLI-1.yaml"),
		objects.FieldKeyOperation: "WRITE",
		objects.FieldKeySource:    "fswatcher",
	}}))
	require.Error(t, hub.Publish(context.Background(), Event{Type: EventTypeSession, Payload: "not-a-map"}))
	require.Error(t, hub.Publish(context.Background(), Event{Type: EventTypeSession, Payload: map[string]any{objects.FieldKeyCommand: "grep foo bar"}}))
	require.Error(t, hub.Publish(context.Background(), Event{Type: EventTypeSession, Payload: map[string]any{objects.FieldKeyCommand: "go test", "timed_out": true}}))
}

func TestAmbientWave7_WatcherDaemonAndInvalidatorBoundaries(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	singleFile := filepath.Join(dir, "watchme.txt")
	require.NoError(t, fileutil.WriteStandardFile(singleFile, []byte("hi")))

	// FSWatcher with missing dir + file target + subscriber publish error.
	hub := NewEventHub()
	hub.Subscribe(EventTypeFilesystem, func(context.Context, Event) error { return errors.New("pub err") })
	fw, err := NewFSWatcherWithConfig(dir, hub, WatcherConfig{
		WatchDirs: []string{"does-not-exist", singleFile},
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, fw.Start(ctx))
	fw.handleFSEvent(ctx, fsnotify.Event{Name: singleFile, Op: fsnotify.Write})
	cancel()
	require.NoError(t, fw.Stop())

	// BindProcessYAMLInvalidator recovers error panic in onActivity & handles missing operation.
	hub2 := NewEventHub()
	BindProcessYAMLInvalidator(hub2, func() { panic(errors.New("activity error panic")) })
	require.NoError(t, hub2.Publish(context.Background(), Event{
		Type:    EventTypeFilesystem,
		Payload: map[string]any{objects.FieldKeyTargetID: filepath.Join(dir, "readme.txt")},
	}))

	// setupDaemonEngine & resolveAmbientEngine branches.
	eng, created, err := setupDaemonEngine(context.Background(), WatcherDaemonConfig{EnableEngine: false})
	require.NoError(t, err)
	assert.Nil(t, eng)
	assert.False(t, created)

	badEngCfg := DefaultAmbientEngineConfig()
	badEngCfg.TickInterval = 0
	_, _, err = setupDaemonEngine(context.Background(), WatcherDaemonConfig{EnableEngine: true, EngineConfig: &badEngCfg})
	require.Error(t, err)

	defEng, created, err := setupDaemonEngine(context.Background(), WatcherDaemonConfig{EnableEngine: true})
	require.NoError(t, err)
	assert.True(t, created)
	sameEng, created2, err := resolveAmbientEngine(context.Background(), defEng)
	require.NoError(t, err)
	assert.Same(t, defEng, sameEng)
	assert.False(t, created2)
	require.NoError(t, defEng.Stop())

	// RunWatcherDaemonWithConfig with TelemetryInterval<=0 and custom StatePath.
	runCtx, runCancel := context.WithCancel(context.Background())
	runCancel()
	cfg := DefaultWatcherDaemonConfig(dir)
	cfg.TelemetryInterval = 0
	cfg.StatePath = filepath.Join(dir, "custom-state.json")
	cfg.EnableEngine = true
	require.NoError(t, RunWatcherDaemonWithConfig(runCtx, cfg))
}
