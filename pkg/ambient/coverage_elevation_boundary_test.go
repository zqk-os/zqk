package ambient

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/liveness"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	testAmbientTickShort      = 5 * time.Millisecond
	testAmbientPollWait       = 25 * time.Millisecond
	testAmbientLeaseTTL       = 2 * time.Second
	testAmbientHalfLoad       = 0.5
	testAmbientExcessLoad     = 2.0
	testAmbientRingCap        = 2
	testAmbientExcessCost     = 999999
	testAmbientTooManyRetries = 50
	testAmbientSampleLatency  = 25 * time.Millisecond
	testAmbientSamplePID      = 4242
	testAmbientCadenceMS      = 50
)

type failingPruner struct {
	calls atomic.Int64
}

func (f *failingPruner) PruneMergedBranches(ctx context.Context, dryRun bool) ([]string, error) {
	f.calls.Add(1)
	return nil, errors.New("prune failed")
}

func TestAmbientBoundary_EngineConfigValidation(t *testing.T) {
	valid := DefaultAmbientEngineConfig()
	require.NoError(t, valid.Validate())

	badTick := valid
	badTick.TickInterval = 0
	require.ErrorIs(t, badTick.Validate(), ErrInvalidTickInterval)

	badTimeout := valid
	badTimeout.GracefulStopTimeout = 0
	require.ErrorIs(t, badTimeout.Validate(), ErrInvalidGracefulTimeout)

	nilSub := valid
	nilSub.IntentStreamConfig = nil
	require.ErrorIs(t, nilSub.Validate(), ErrNilSubConfig)

	badBP := DefaultBackpressureConfig()
	badBP.BaselineCapacity = 0
	withBadBP := valid
	withBadBP.BackpressureConfig = &badBP
	require.Error(t, withBadBP.Validate())

	badFI := DefaultFaultIsolatorConfig()
	badFI.FailureRateThreshold = 0
	withBadFI := valid
	withBadFI.FaultIsolatorConfig = &badFI
	require.Error(t, withBadFI.Validate())

	nilConsensus := valid
	nilConsensus.ConsensusConfig = nil
	nilConsensus.ConsensusArbiterConfig = nil
	require.ErrorIs(t, nilConsensus.Validate(), ErrNilSubConfig)

	badCon := DefaultConsensusArbiterConfig()
	badCon.MaxTasks = 0
	withBadCon := valid
	withBadCon.ConsensusConfig = &badCon
	require.Error(t, withBadCon.Validate())

	nilReflex := valid
	nilReflex.ReflexConfig = nil
	nilReflex.ReflexLoopConfig = nil
	require.ErrorIs(t, nilReflex.Validate(), ErrNilSubConfig)

	badRef := DefaultReflexConfig()
	badRef.MaxAllowedLatency = 0
	withBadRef := valid
	withBadRef.ReflexConfig = &badRef
	require.Error(t, withBadRef.Validate())

	badSwarm := DefaultSwarmDispatchConfig()
	badSwarm.MaxConcurrentLeases = 0
	withBadSwarm := valid
	withBadSwarm.SwarmDispatchConfig = &badSwarm
	require.Error(t, withBadSwarm.Validate())
}

func TestAmbientBoundary_EngineLivenessAndIschemiaReflex(t *testing.T) {
	dir := t.TempDir()
	assert.Equal(t, filepath.Join(dir, "custom.sock"), resolveLivenessSocketPath(AmbientEngineConfig{LivenessSocketPath: filepath.Join(dir, "custom.sock")}))
	assert.Equal(t, paths.LivenessSocketPath(dir), resolveLivenessSocketPath(AmbientEngineConfig{ProjectRoot: dir}))
	assert.Equal(t, filepath.Join(dir, paths.LivenessSocketFile), resolveLivenessSocketPath(AmbientEngineConfig{StatePath: dir}))
	assert.NotEmpty(t, resolveLivenessSocketPath(AmbientEngineConfig{}))

	handleIschemiaReflex(nil, nil)
	handleIschemiaReflex(&liveness.HolonRecord{}, NewReflexLoop())

	rl := NewReflexLoop()
	require.NoError(t, rl.Close())
	rec := &liveness.HolonRecord{
		LastPacket: &liveness.PulsePacket{
			HolonID:   "holon-ischemia",
			PID:       testAmbientSamplePID,
			CadenceMS: testAmbientCadenceMS,
		},
	}
	handleIschemiaReflex(rec, rl)

	rlLive := NewReflexLoop()
	t.Cleanup(func() {
		require.NoError(t, rlLive.Close())
	})
	handleIschemiaReflex(rec, rlLive)
	assert.Equal(t, int64(1), rlLive.Metrics().ActionsTriggered)
}

func TestAmbientBoundary_EngineNilAndEmptyGuards(t *testing.T) {
	var nilEng *AmbientEngine
	assert.Nil(t, nilEng.TaskLeaseChannel())
	assert.Nil(t, nilEng.TaskEvents())
	assert.False(t, nilEng.EnqueueTask("t1"))
	_, ok := nilEng.GetActiveLease("t1")
	assert.False(t, ok)
	_, err := nilEng.DispatchWorkClaim("s1", "b1")
	require.ErrorIs(t, err, ErrNilEngine)
	require.ErrorIs(t, nilEng.RecordSeatHeartbeat("s1"), ErrNilEngine)
	require.ErrorIs(t, nilEng.EnqueuePlannedBLI("b1"), ErrNilEngine)
	require.ErrorIs(t, nilEng.Transition(EngineStateStarting), ErrNilEngine)
	assert.Equal(t, "", nilEng.StatePath())
	nilEng.SetStatePath("ignored")
	require.ErrorIs(t, nilEng.SaveTelemetryReport(), ErrNilEngine)
	require.ErrorIs(t, nilEng.Start(context.Background()), ErrNilEngine)
	require.ErrorIs(t, nilEng.Stop(), ErrNilEngine)

	emptyEng := &AmbientEngine{}
	assert.Nil(t, emptyEng.TaskLeaseChannel())
	assert.Nil(t, emptyEng.TaskEvents())
	assert.False(t, emptyEng.EnqueueTask("t1"))
	_, ok = emptyEng.GetActiveLease("t1")
	assert.False(t, ok)
	_, err = emptyEng.DispatchWorkClaim("s1", "b1")
	require.ErrorIs(t, err, ErrNilSwarmDispatcher)
	require.ErrorIs(t, emptyEng.RecordSeatHeartbeat("s1"), ErrNilSwarmDispatcher)
}

func newTestBoundaryEngine(t *testing.T, customize func(*AmbientEngineConfig)) *AmbientEngine {
	t.Helper()
	cfg := DefaultAmbientEngineConfig()
	cfg.TickInterval = testAmbientTickShort
	cfg.GracefulStopTimeout = time.Second
	if customize != nil {
		customize(&cfg)
	}
	eng, err := NewAmbientEngine(cfg)
	require.NoError(t, err)
	return eng
}

func TestAmbientBoundary_EngineTransitionsAndDelegation(t *testing.T) {
	eng := newTestBoundaryEngine(t, nil)

	require.Error(t, eng.Transition(EngineStateRunning))
	require.ErrorIs(t, eng.Transition(EngineStateStopping), ErrEngineStopped)
	require.Error(t, eng.Transition(EngineStateStopped))
	require.Error(t, eng.Transition(EngineState("Bogus")))

	require.NoError(t, eng.Transition(EngineStateStarting))
	require.Error(t, eng.Transition(EngineStateStarting))
	require.NoError(t, eng.Transition(EngineStateRunning))
	require.ErrorIs(t, eng.Transition(EngineStateStarting), ErrEngineAlreadyRunning)
	require.NoError(t, eng.Transition(EngineStateDegraded))
	require.Error(t, eng.Transition(EngineStateDegraded))
	require.NoError(t, eng.Transition(EngineStateStopping))
	require.NoError(t, eng.Transition(EngineStateStopped))

	assert.NotNil(t, eng.TaskLeaseChannel())
	assert.NotNil(t, eng.TaskEvents())
	require.NoError(t, eng.RegisterPeerSeat(PeerSeat{SeatID: "seat-a", Role: "coder"}))
	require.NoError(t, eng.RecordSeatHeartbeat("seat-a"))
	require.NoError(t, eng.EnqueuePlannedBLI("bli-planned-1"))
	assert.True(t, eng.EnqueueTask("task-queued-1"))

	lease, claimErr := eng.DispatchWorkClaim("seat-a", "bli-planned-1")
	require.NoError(t, claimErr)
	require.NotNil(t, lease)
	gotLease, found := eng.GetActiveLease("bli-planned-1")
	assert.True(t, found)
	assert.Equal(t, lease.TaskID, gotLease.TaskID)

	require.ErrorIs(t, eng.SaveTelemetryReport(), ErrStatePathRequired)
	reportPath := filepath.Join(t.TempDir(), "telemetry.json")
	eng.SetStatePath(reportPath)
	assert.Equal(t, reportPath, eng.StatePath())
	require.NoError(t, eng.SaveTelemetryReport())
}

func TestAmbientBoundary_ToolSensorLifecycleAndPersistence(t *testing.T) {
	assert.False(t, IsSpecializedTool(""))
	assert.True(t, IsSpecializedTool("zqk grep"))
	assert.True(t, IsSpecializedTool("zqk_grep"))
	assert.False(t, IsFallbackTool(""))
	assert.False(t, IsFallbackTool("zqk grep"))
	assert.True(t, IsFallbackTool("grep foo"))

	var nilMetrics *ToolUtilizationMetrics
	assert.Equal(t, "<nil tool metrics>", nilMetrics.SummaryTable())
	nilJSON, err := nilMetrics.ToJSON()
	require.NoError(t, err)
	assert.Equal(t, "null", string(nilJSON))

	var nilSensor *ToolSensor
	require.ErrorIs(t, nilSensor.Record(ToolExecutionRecord{ToolName: "x"}), ErrNilSensor)
	assert.Equal(t, 0, nilSensor.Count())
	nilSensor.Clear()
	assert.Nil(t, nilSensor.GetRecords())
	assert.NotNil(t, nilSensor.Aggregate())
	assert.NotNil(t, nilSensor.AggregateWindow(time.Minute))
	require.ErrorIs(t, nilSensor.SaveToFile("x.json"), ErrNilSensor)
	require.ErrorIs(t, nilSensor.LoadFromFile("x.json"), ErrNilSensor)

	sensor := NewToolSensor(testAmbientRingCap)
	require.ErrorIs(t, sensor.Record(ToolExecutionRecord{ToolName: "   "}), ErrEmptyToolName)
	require.NoError(t, sensor.Record(ToolExecutionRecord{ToolName: "zqk grep", Success: true, Duration: testAmbientSampleLatency, TokensSaved: 10}))
	require.NoError(t, sensor.Record(ToolExecutionRecord{ToolName: "grep", Success: false, Duration: testAmbientSampleLatency}))
	require.NoError(t, sensor.Record(ToolExecutionRecord{ToolName: "awk", Success: true}))
	assert.Equal(t, testAmbientRingCap, sensor.Count())
	assert.NotEmpty(t, sensor.Summary())
	assert.Equal(t, int64(testAmbientRingCap), sensor.AggregateWindow(0).TotalInvocations)
	assert.Equal(t, int64(testAmbientRingCap), sensor.AggregateWindow(time.Hour).TotalInvocations)

	dir := t.TempDir()
	require.ErrorIs(t, sensor.SaveToFile(" "), ErrEmptyPayloadPath)
	require.ErrorIs(t, sensor.LoadFromFile(" "), ErrEmptyPayloadPath)
	require.Error(t, sensor.SaveToFile(dir))

	saveFile := filepath.Join(dir, "sensor.json")
	require.NoError(t, sensor.SaveToFile(saveFile))
	sensor.Clear()
	assert.Equal(t, 0, sensor.Count())
	assert.Empty(t, sensor.GetRecords())

	require.Error(t, sensor.LoadFromFile(filepath.Join(dir, "missing.json")))
	badJSONFile := filepath.Join(dir, "bad.json")
	require.NoError(t, fileutil.WriteFile(badJSONFile, []byte("{bad"), paths.FilePerm644))
	require.Error(t, sensor.LoadFromFile(badJSONFile))
	require.NoError(t, sensor.LoadFromFile(saveFile))
	assert.Equal(t, testAmbientRingCap, sensor.Count())
}

func TestAmbientBoundary_ToolUtilizationAggregatorJob(t *testing.T) {
	var nilSensor *ToolSensor
	var nilCtx context.Context
	_, jobErr := RunToolUtilizationAggregatorJob(nilCtx, nilSensor, "")
	require.ErrorIs(t, jobErr, ErrNilSensor)

	sensor := NewToolSensor(testAmbientRingCap)
	require.NoError(t, sensor.Record(ToolExecutionRecord{ToolName: "zqk grep", Success: true}))

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, jobErr = RunToolUtilizationAggregatorJob(canceledCtx, sensor, "")
	require.ErrorIs(t, jobErr, context.Canceled)

	dir := t.TempDir()
	_, jobErr = RunToolUtilizationAggregatorJob(context.Background(), sensor, dir)
	require.Error(t, jobErr)

	outFile := filepath.Join(dir, "metrics.json")
	agg, jobErr := RunToolUtilizationAggregatorJob(context.Background(), sensor, outFile)
	require.NoError(t, jobErr)
	assert.Equal(t, int64(1), agg.TotalInvocations)
}

func TestAmbientBoundary_EventHubPredictiveAndHostDaemon(t *testing.T) {
	_, _, _, ok := ExtractFilesystemEventPayload(Event{Payload: "not-a-map"})
	assert.False(t, ok)

	var nilHub *eventHubImpl
	nilHub.Subscribe(EventTypeFilesystem, nil)
	require.NoError(t, nilHub.Publish(context.Background(), Event{}))

	hub := NewEventHub()
	assert.Equal(t, "idle", hub.Status())
	hub.Subscribe(EventTypeFilesystem, func(ctx context.Context, event Event) error {
		panic("boom")
	})
	assert.Equal(t, "active", hub.Status())
	require.NoError(t, hub.Publish(context.Background(), Event{Type: EventTypeFilesystem}))

	errHub := NewEventHub()
	wantErr := errors.New("handler failed")
	errHub.Subscribe(EventTypeSession, func(ctx context.Context, event Event) error {
		return wantErr
	})
	require.ErrorIs(t, errHub.Publish(context.Background(), Event{Type: EventTypeSession}), wantErr)

	predHub := NewEventHub()
	var sessionEvents int
	predHub.Subscribe(EventTypeSession, func(ctx context.Context, event Event) error {
		sessionEvents++
		return nil
	})
	spawner := NewPredictiveTaskSpawner(predHub)
	require.NotNil(t, spawner)

	dir := t.TempDir()
	goFile := filepath.Join(dir, "sample.go")
	require.NoError(t, predHub.Publish(context.Background(), Event{
		Type: EventTypeFilesystem,
		Payload: map[string]any{
			objects.FieldKeyTargetID:  goFile,
			objects.FieldKeyOperation: "CREATE",
			objects.FieldKeySource:    "fswatcher",
		},
	}))
	_, statErr := fileutil.Stat(filepath.Join(dir, "sample_test.go"))
	require.NoError(t, statErr)

	require.NoError(t, predHub.Publish(context.Background(), Event{
		Type: EventTypeFilesystem,
		Payload: map[string]any{
			objects.FieldKeyTargetID:  filepath.Join(dir, "priority_plans", "PRI-1.yaml"),
			objects.FieldKeyOperation: "WRITE",
			objects.FieldKeySource:    "fswatcher",
		},
	}))
	assert.Equal(t, 2, sessionEvents)
	assert.False(t, HostDaemonEnabled(""))
	assert.False(t, HostDaemonEnabled(dir))
}

func TestAmbientBoundary_TokenBucketLimiterGuards(t *testing.T) {
	var nilLimiter *TokenBucketLimiter
	assert.False(t, nilLimiter.TryAcquire(1))
	assert.Equal(t, 0.0, nilLimiter.AvailableTokens())
	assert.Equal(t, 0.0, nilLimiter.Capacity())
	assert.Equal(t, 0.0, nilLimiter.RefillRate())
	require.ErrorIs(t, nilLimiter.SetCapacity(10), ErrNilLimiter)
	require.ErrorIs(t, nilLimiter.SetRefillRate(10), ErrNilLimiter)

	limiter, err := NewTokenBucketLimiter(10, 5)
	require.NoError(t, err)
	assert.Equal(t, 10.0, limiter.Capacity())
	assert.Equal(t, 5.0, limiter.RefillRate())
	require.ErrorIs(t, limiter.SetCapacity(0), ErrInvalidCapacity)
	require.NoError(t, limiter.SetCapacity(4))
	assert.Equal(t, 4.0, limiter.AvailableTokens())
	require.ErrorIs(t, limiter.SetRefillRate(0), ErrInvalidRefillRate)
	require.NoError(t, limiter.SetRefillRate(8))
	assert.Equal(t, 8.0, limiter.RefillRate())
}

func TestAmbientBoundary_BackpressureRegulatorGuards(t *testing.T) {
	var nilReg *BackpressureRegulator
	assert.Equal(t, 0.0, nilReg.CurrentThroughput())
	assert.Equal(t, 1.0, nilReg.CurrentSaturation())
	assert.False(t, nilReg.Admit(1))
	assert.Equal(t, DefaultMinBackoff, nilReg.CalculateBackoff(1))
	assert.Equal(t, 0, nilReg.CurrentCapacity())
	assert.Equal(t, 0.0, nilReg.AvailableTokens())
	assert.NotZero(t, nilReg.Config().BaselineCapacity)
	assert.NotZero(t, nilReg.Policy().LoadSheddingThreshold)
	require.ErrorIs(t, nilReg.Close(), ErrNilRegulator)
	_, _, evalErr := nilReg.EvaluateAdmission(1)
	require.ErrorIs(t, evalErr, ErrNilRegulator)

	cfg := DefaultElasticCapacityConfig()
	cfg.BaselineCapacity = 4
	cfg.MaxCapacityMultiplier = 2.0
	cfg.LoadSheddingThreshold = 0.9
	cfg.WindowDuration = time.Second
	reg, err := NewBackpressureRegulator(cfg)
	require.NoError(t, err)

	_, scaleErr := reg.ScaleCapacity(-1)
	require.ErrorIs(t, scaleErr, ErrInvalidLoadRatio)
	scaled, err := reg.ScaleCapacity(testAmbientHalfLoad)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, scaled, cfg.BaselineCapacity)
	maxScaled, err := reg.ScaleCapacity(testAmbientExcessLoad)
	require.NoError(t, err)
	assert.Equal(t, 8, maxScaled)

	require.NoError(t, reg.RecordArrivalAt(time.Now().Add(-time.Minute)))
	require.NoError(t, reg.RecordArrival())
	assert.Greater(t, reg.CurrentThroughput(), 0.0)
	assert.GreaterOrEqual(t, reg.CurrentSaturation(), 0.0)
	assert.GreaterOrEqual(t, reg.CalculateBackoff(-1), cfg.MinBackoff)
	assert.LessOrEqual(t, reg.CalculateBackoff(testAmbientTooManyRetries), cfg.MaxBackoff)

	_, _, err = reg.EvaluateAdmission(0)
	require.ErrorIs(t, err, ErrInvalidCost)
	_, _, err = reg.EvaluateAdmission(testAmbientExcessCost)
	require.ErrorIs(t, err, ErrCostExceedsCapacity)
	require.NoError(t, reg.Close())
	_, _, err = reg.EvaluateAdmission(1)
	require.ErrorIs(t, err, ErrRegulatorClosed)
}

func TestAmbientBoundary_ReflexEngineAndDecisions(t *testing.T) {
	assert.NotZero(t, DefaultReflexLoopConfig().MaxAllowedLatency)
	_, cfgErr := NewReflexLoopWithConfig(SpinalCordReflexConfig{})
	require.Error(t, cfgErr)

	badDrops := DefaultReflexConfig()
	badDrops.MaxAllowedDrops = -1
	require.Error(t, badDrops.Validate())
	badAlign := DefaultReflexConfig()
	badAlign.MinAlignmentScore = 2.0
	require.Error(t, badAlign.Validate())
	badHolons := DefaultReflexConfig()
	badHolons.MinHealthyHolonCount = -1
	require.Error(t, badHolons.Validate())

	var nilEng *SpinalCordReflexEngine
	_, evalErr := nilEng.Evaluate(context.Background(), nil)
	require.ErrorIs(t, evalErr, ErrNilReflexEngine)
	require.ErrorIs(t, nilEng.TriggerAction(context.Background(), ReflexAction{Type: ActionNoop}), ErrNilReflexEngine)
	require.ErrorIs(t, nilEng.RegisterRule(nil), ErrNilReflexEngine)
	require.ErrorIs(t, nilEng.RegisterHandler(ActionNoop, nil), ErrNilReflexEngine)
	assert.NotNil(t, nilEng.Metrics().ActionCounts)
	assert.Nil(t, nilEng.History())
	require.NoError(t, nilEng.Close())
	require.NoError(t, nilEng.Start(context.Background()))
	require.NoError(t, nilEng.Stop())

	eng := NewSpinalCordReflexEngine(
		WithEvaluationTimeout(testAmbientTickShort),
		WithTriggerRule(func(snap *MiddleBrainTelemetrySnapshot) ([]ReflexAction, bool) {
			return []ReflexAction{{ID: "a1", Type: ActionIntentRealign}}, false
		}),
		WithActionHandler(ActionIntentRealign, func(ctx context.Context, action ReflexAction) error {
			panic("handler panic")
		}),
		nil,
	)
	require.ErrorIs(t, eng.RegisterRule(nil), ErrNilTriggerRule)
	require.NoError(t, eng.RegisterRule(nilFuncRule()))

	resNilSnap, err := eng.Evaluate(context.Background(), nil)
	require.NoError(t, err)
	assert.False(t, resNilSnap.Healthy)

	res, err := eng.Evaluate(context.Background(), &MiddleBrainTelemetrySnapshot{HealthStatus: TelemetryHealthDegraded})
	require.NoError(t, err)
	assert.False(t, res.Healthy)
	assert.GreaterOrEqual(t, eng.Metrics().ActionsFailed, int64(1))

	require.NoError(t, eng.Start(context.Background()))
	require.NoError(t, eng.Start(context.Background()))
	require.NoError(t, eng.Stop())
	require.NoError(t, eng.Stop())

	_, closedEvalErr := eng.Evaluate(context.Background(), &MiddleBrainTelemetrySnapshot{})
	require.ErrorIs(t, closedEvalErr, ErrReflexEngineClosed)

	_, snapErr := EvaluateSnapshot(nil)
	require.ErrorIs(t, snapErr, ErrNilTelemetrySnapshot)
	decThrottle, err := EvaluateSnapshot(&HolonTelemetrySnapshot{RiverConvergenceLatency: time.Hour})
	require.NoError(t, err)
	assert.Equal(t, ActionRateThrottle, decThrottle.Action)

	decNoop, err := EvaluateSnapshot(&HolonTelemetrySnapshot{HealthStatus: TelemetryHealthHealthy, AlignmentScore: 1.0, ActiveHolonCount: 2})
	require.NoError(t, err)
	assert.Equal(t, ActionNoop, decNoop.Action)

	_, execErr := ExecuteDecision(context.Background(), nil)
	require.ErrorIs(t, execErr, ErrNilReflexDecision)
	execRes, err := ExecuteDecision(context.Background(), decNoop)
	require.NoError(t, err)
	assert.True(t, execRes.Success)
	execThrottle, err := ExecuteDecision(context.Background(), decThrottle)
	require.NoError(t, err)
	assert.Equal(t, ActionRateThrottle, execThrottle.Action)
	_, badActionErr := ExecuteDecision(context.Background(), &ReflexDecision{RequiresAction: true, Action: ReflexActionType("unknown")})
	require.ErrorIs(t, badActionErr, ErrUnsupportedAction)

	assert.Nil(t, FromMiddleBrainSnapshot(nil))
	mapped := FromMiddleBrainSnapshot(&MiddleBrainTelemetrySnapshot{HealthStatus: TelemetryHealthHealthy, ActiveHolonCount: 3})
	require.NotNil(t, mapped)
	assert.Equal(t, 3, mapped.ActiveHolonCount)
}

func TestAmbientBoundary_RingBufferAndIntentStream(t *testing.T) {
	rb := NewRingBuffer(0)
	assert.Equal(t, DefaultRingBufferCapacity, rb.Capacity())

	small := NewRingBuffer(testAmbientRingCap)
	assert.True(t, small.IsEmpty())
	_, ok := small.Pop()
	assert.False(t, ok)
	_, ok = small.Peek()
	assert.False(t, ok)

	ev1 := IntentEvent{ID: "i1", AgentID: "a1", Intent: "claim"}
	ev2 := IntentEvent{ID: "i2", AgentID: "a1", Intent: "claim"}
	ev3 := IntentEvent{ID: "i3", AgentID: "a1", Intent: "claim"}
	evicted, err := small.PushBatch([]IntentEvent{ev1, ev2, ev3})
	require.NoError(t, err)
	assert.Equal(t, 1, evicted)
	assert.True(t, small.IsFull())

	peeked, ok := small.Peek()
	assert.True(t, ok)
	assert.Equal(t, "i2", peeked.ID)

	popped, ok := small.Pop()
	assert.True(t, ok)
	assert.Equal(t, "i2", popped.ID)
	poppedLast, ok := small.Pop()
	assert.True(t, ok)
	assert.Equal(t, "i3", poppedLast.ID)
	assert.True(t, small.IsEmpty())

	agg := NewIntentStreamAggregator()
	agg.SetActiveAgents(0)
	assert.Equal(t, 1, agg.ActiveAgents())
	agg.SetActiveAgents(testAmbientRingCap)
	assert.Equal(t, testAmbientRingCap, agg.ActiveAgents())

	ctx, cancel := context.WithTimeout(context.Background(), testAmbientPollWait)
	defer cancel()
	agg.StartRunwayMonitor(ctx, 0)
	<-ctx.Done()
}

func nilFuncRule() ReflexTriggerPredicate {
	return func(snap *MiddleBrainTelemetrySnapshot) ([]ReflexAction, bool) {
		return nil, true
	}
}

func TestAmbientBoundary_SwarmTaskLeaseAndConsensusValidation(t *testing.T) {
	var nilLease *SwarmTaskLease
	require.ErrorIs(t, nilLease.Validate(), ErrNilSwarmTaskLease)
	assert.True(t, nilLease.IsExpired())
	assert.Nil(t, nilLease.Clone())

	badLease := &SwarmTaskLease{TaskID: " ", State: ConsensusStateLeased, LeaseDuration: time.Second}
	require.ErrorIs(t, badLease.Validate(), ErrInvalidTaskID)
	badLease.TaskID = "t1"
	badLease.State = ConsensusState("bogus")
	require.ErrorIs(t, badLease.Validate(), ErrInvalidConsensusState)
	badLease.State = ConsensusStateLeased
	badLease.LeaseDuration = 0
	require.ErrorIs(t, badLease.Validate(), ErrInvalidLeaseDuration)

	noExpiry := &SwarmTaskLease{Payload: []byte("abc")}
	assert.False(t, noExpiry.IsExpired())
	cp := noExpiry.Clone()
	assert.Equal(t, []byte("abc"), cp.Payload)

	badCon := DefaultConsensusArbiterConfig()
	badCon.DefaultLeaseTTL = 0
	require.ErrorIs(t, badCon.Validate(), ErrInvalidLeaseDuration)
	badCon.DefaultLeaseTTL = time.Second
	badCon.ReapInterval = 0
	require.ErrorIs(t, badCon.Validate(), ErrInvalidReapInterval)
	badCon.ReapInterval = time.Second
	badCon.MaxTasks = 0
	require.ErrorIs(t, badCon.Validate(), ErrInvalidMaxTasks)
	_, err := NewConsensusArbiterWithConfig(badCon)
	require.Error(t, err)

	var nilTL *TaskLease
	require.ErrorIs(t, nilTL.Validate(), ErrNilTaskLease)
	assert.Nil(t, nilTL.Clone())
	assert.True(t, nilTL.IsExpired())
	assert.False(t, nilTL.IsActive())
}

func TestAmbientBoundary_BacklogObserverDispatchAndYield(t *testing.T) {
	var nilObs *BacklogObserver
	assert.Equal(t, SwarmDispatcherConfig{}, nilObs.Config())
	assert.Nil(t, nilObs.Arbiter())
	assert.Nil(t, nilObs.LeaseChannel())
	assert.False(t, nilObs.IsRunning())
	require.ErrorIs(t, nilObs.Start(context.Background()), ErrNilBacklogObserver)
	require.ErrorIs(t, nilObs.Stop(), ErrNilBacklogObserver)
	assert.Nil(t, nilObs.HealthySeats())
	assert.False(t, nilObs.IsSeatHealthy("s"))
	assert.Equal(t, 0, nilObs.EvictExpiredLeases())
	nilObs.ObserveTick(context.Background())
	assert.Nil(t, nilObs.ActiveLeases())
	assert.Equal(t, 0, nilObs.LeaseCount())
	_, ok := nilObs.GetLease("t")
	assert.False(t, ok)
	assert.False(t, nilObs.PublishLease(SwarmTaskLease{}))
	_, err := nilObs.DispatchLease("t", "s", time.Second)
	require.ErrorIs(t, err, ErrNilBacklogObserver)
	_, err = nilObs.DispatchWorkClaim("s", "t")
	require.ErrorIs(t, err, ErrNilBacklogObserver)
	require.ErrorIs(t, nilObs.EnqueuePlannedBLI("t"), ErrNilBacklogObserver)
	_, err = nilObs.DetectAndLeaseTasks([]string{"t"})
	require.ErrorIs(t, err, ErrNilBacklogObserver)

	arb := NewConsensusArbiter()
	t.Cleanup(func() {
		require.NoError(t, arb.Close())
	})
	cfg := DefaultSwarmDispatcherConfig()
	cfg.ChannelBufferSize = 1
	cfg.MaxConcurrentLeases = 2
	cfg.MaxRetries = 1
	obs, err := NewBacklogObserver(cfg, arb)
	require.NoError(t, err)
	assert.Equal(t, cfg.MaxConcurrentLeases, obs.Config().MaxConcurrentLeases)

	assert.True(t, obs.PublishLease(SwarmTaskLease{TaskID: "p1"}))
	assert.False(t, obs.PublishLease(SwarmTaskLease{TaskID: "p2"}))

	require.ErrorIs(t, obs.EnqueuePlannedBLI(" "), ErrInvalidTaskID)
	require.NoError(t, obs.EnqueuePlannedBLI("bli-1"))
	require.NoError(t, obs.EnqueuePlannedBLI("bli-1"))

	_, err = obs.DetectAndLeaseTasks([]string{"bli-1"})
	require.ErrorIs(t, err, ErrNoHealthySeats)

	require.NoError(t, obs.RegisterPeerSeat("seat-1", "coder"))
	assert.True(t, obs.IsSeatHealthy("seat-1"))
	assert.False(t, obs.IsSeatHealthy("missing"))

	leased, err := obs.DetectAndLeaseTasks([]string{"bli-1", "bli-2"})
	require.NoError(t, err)
	assert.Len(t, leased, 2)

	_, err = obs.DispatchLease("bli-3", "seat-1", testAmbientLeaseTTL)
	require.Error(t, err)

	require.NoError(t, obs.YieldTask("bli-1", "seat-1", "retry-1"))
	_, err = obs.DispatchWorkClaim("seat-1", "bli-1")
	require.NoError(t, err)
	require.NoError(t, obs.YieldTask("bli-1", "seat-1", "retry-2"))
	q, qReason := obs.IsTaskQuarantined("bli-1")
	assert.True(t, q)
	assert.Equal(t, "retry-2", qReason)
}

func TestAmbientBoundary_WatcherAndHygieneDaemonAndTelemetry(t *testing.T) {
	var nilWatcher *FSWatcher
	require.Error(t, nilWatcher.Start(context.Background()))
	require.NoError(t, nilWatcher.Stop())

	dir := t.TempDir()
	subDir := filepath.Join(dir, "pkg_sub")
	ignoredDir := filepath.Join(dir, ".tmp-ignore")
	fileTarget := filepath.Join(dir, "single.go")
	require.NoError(t, fileutil.MkdirAll(subDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(ignoredDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(fileTarget, []byte("package x\n"), paths.FilePerm644))

	assert.True(t, isIgnoredDirName(".tmp-x"))
	assert.True(t, isIgnoredDirName("dist-out"))
	assert.False(t, isIgnoredDirName("pkg_sub"))
	assert.True(t, isIgnoredFSPath("/repo/.git/index"))
	assert.False(t, isIgnoredFSPath("/repo/pkg/main.go"))

	hub := NewEventHub()
	BindProcessYAMLInvalidator(nil, nil)
	BindProcessYAMLInvalidator(hub, func() { panic("activity panic") })

	wCfg := DefaultWatcherConfig()
	wCfg.WatchDirs = []string{" ", subDir, "single.go", ".tmp-ignore"}
	fw, err := NewFSWatcherWithConfig(dir, hub, wCfg)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, fw.Start(ctx))

	fw.handleFSEvent(ctx, fsnotify.Event{Name: fileTarget, Op: fsnotify.Remove})
	fw.handleFSEvent(ctx, fsnotify.Event{Name: filepath.Join(dir, ".git", "HEAD"), Op: fsnotify.Write})
	fw.handleFSEvent(ctx, fsnotify.Event{Name: subDir, Op: fsnotify.Create})
	fw.handleFSEvent(ctx, fsnotify.Event{Name: filepath.Join(dir, ".zqk", "process", "goals", "G-1.yaml"), Op: fsnotify.Write})
	fw.handleFSEvent(ctx, fsnotify.Event{Name: filepath.Join(dir, ".zqk", "process", "goals", "G-1.yaml"), Op: fsnotify.Remove})

	cancel()
	fw.handleFSEvent(ctx, fsnotify.Event{Name: fileTarget, Op: fsnotify.Write})
	require.NoError(t, fw.Stop())

	var nilCtx context.Context
	require.ErrorIs(t, RunWatcherDaemonWithConfig(nilCtx, WatcherDaemonConfig{}), ErrNilContext)
	require.ErrorIs(t, RunWatcherDaemonWithConfig(context.Background(), WatcherDaemonConfig{}), ErrInvalidProjectRoot)
	require.Error(t, RunWatcherDaemonWithConfig(context.Background(), WatcherDaemonConfig{ProjectRoot: fileTarget}))

	_, err = NewBranchHygieneDaemon(nil)
	require.ErrorIs(t, err, ErrBranchHygieneEngineRequired)
	pruner := &failingPruner{}
	daemon, err := NewBranchHygieneDaemon(pruner, WithHygieneInterval(testAmbientTickShort), nil)
	require.NoError(t, err)

	dCtx, dCancel := context.WithTimeout(context.Background(), testAmbientPollWait)
	defer dCancel()
	startErr := daemon.Start(dCtx)
	require.ErrorIs(t, startErr, context.DeadlineExceeded)
	assert.GreaterOrEqual(t, pruner.calls.Load(), int64(1))
	require.NoError(t, daemon.Stop())
}

func TestAmbientBoundary_TelemetryReportNilAndSerialization(t *testing.T) {
	var nilReport *AmbientTelemetryReport
	b, err := nilReport.MarshalJSON()
	require.NoError(t, err)
	assert.Equal(t, "null", string(b))
	_, ok := nilReport.GetComponent("c")
	assert.False(t, ok)
	assert.Nil(t, nilReport.GetComponents())
	nilReport.SetComponent(ComponentHealth{Name: "c"})
	assert.Nil(t, nilReport.GetWarnings())
	nilReport.AddWarning("w")
	assert.NotEmpty(t, nilReport.SummaryTable())
	assert.False(t, nilReport.IsHealthy())

	parsedNil, err := FromJSON([]byte("null"))
	require.NoError(t, err)
	assert.Nil(t, parsedNil)

	parsedStr, err := FromJSON([]byte(`{"status":"healthy","uptime":"5s","consensus_leases_active":2}`))
	require.NoError(t, err)
	assert.Equal(t, 5*time.Second, parsedStr.Uptime)
	assert.Equal(t, 2, parsedStr.MeshMetrics.ConsensusLeasesActive)

	dir := t.TempDir()
	missingRep, missingErr := SafeLoadTelemetryReport(filepath.Join(dir, "nonexistent.json"))
	require.ErrorIs(t, missingErr, ErrStateFileNotFound)
	assert.Equal(t, TelemetryStatusStopped, missingRep.GetStatus())

	badRepFile := filepath.Join(dir, "bad_rep.json")
	require.NoError(t, fileutil.WriteFile(badRepFile, []byte("{"), paths.FilePerm644))
	badRep, badErr := SafeLoadTelemetryReport(badRepFile)
	require.ErrorIs(t, badErr, ErrCorruptAmbientState)
	assert.Equal(t, TelemetryStatusDegraded, badRep.GetStatus())

	ch := make(chan *AmbientTelemetryReport, 1)
	require.NoError(t, EmitTelemetryReport(context.Background(), ch, parsedStr))
	assert.Len(t, ch, 1)
	require.ErrorIs(t, EmitTelemetryReportWithTimeout(context.Background(), ch, parsedStr, testAmbientTickShort), ErrTelemetryTimeout)
	require.ErrorIs(t, EmitTelemetryReportWithTimeout(context.Background(), ch, nil, testAmbientTickShort), ErrNilTelemetryReport)
}

func TestAmbientBoundary_StreamHydratorAndSeedHydrator(t *testing.T) {
	var nilSH *StreamHydrator
	require.Error(t, nilSH.PoolRaindrop(context.Background(), "s1", IntentRaindrop{ID: "d1"}))
	_, ok := nilSH.GetStream("s1")
	assert.False(t, ok)
	assert.Nil(t, nilSH.ListStreams())
	_, err := nilSH.MergeStream("s1")
	require.Error(t, err)

	sh := NewStreamHydrator(0, 0)
	assert.Equal(t, DefaultStreamCapacity, sh.capacity)
	assert.Equal(t, DefaultMinWeightFloor, sh.minWeight)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, sh.PoolRaindrop(canceled, "s1", IntentRaindrop{ID: "d1", Weight: 1}), context.Canceled)
	require.Error(t, sh.PoolRaindrop(context.Background(), " ", IntentRaindrop{ID: "d1", Weight: 1}))
	require.Error(t, sh.PoolRaindrop(context.Background(), "s1", IntentRaindrop{ID: " ", Weight: 1}))
	require.Error(t, sh.PoolRaindrop(context.Background(), "s1", IntentRaindrop{ID: "d1", Weight: 0}))

	shCap := NewStreamHydrator(1, DefaultMinWeightFloor)
	require.NoError(t, shCap.PoolRaindrop(context.Background(), "s1", IntentRaindrop{ID: "d1", Content: "c1", Weight: 1}))
	require.Error(t, shCap.PoolRaindrop(context.Background(), "s1", IntentRaindrop{ID: "d1", Content: "c1", Weight: 1}))
	require.Error(t, shCap.PoolRaindrop(context.Background(), "s2", IntentRaindrop{ID: "d2", Content: "c2", Weight: 1}))

	st, ok := shCap.GetStream("s1")
	assert.True(t, ok)
	assert.Equal(t, "s1", st.ID)
	assert.Len(t, shCap.ListStreams(), 1)

	merged, err := shCap.MergeStream("s1")
	require.NoError(t, err)
	assert.Equal(t, StreamStatusMerged, merged.Status)
	require.Error(t, shCap.PoolRaindrop(context.Background(), "s1", IntentRaindrop{ID: "d3", Content: "c3", Weight: 1}))
	_, err = shCap.MergeStream("missing")
	require.Error(t, err)

	seedH := NewSeedHydrator()
	emptyStreams, err := seedH.Hydrate(nil)
	require.NoError(t, err)
	assert.Empty(t, emptyStreams)

	_, err = seedH.Hydrate([]IntentSeed{{ID: " ", Title: "t"}})
	require.ErrorIs(t, err, ErrIntentSeedIDRequired)
	_, err = seedH.Hydrate([]IntentSeed{{ID: "1", Title: " "}})
	require.ErrorIs(t, err, ErrIntentSeedTitleRequired)
	_, err = seedH.Hydrate([]IntentSeed{{ID: "1", Title: "t"}})
	require.ErrorIs(t, err, ErrIntentSeedUnanchored)
	_, err = seedH.Hydrate([]IntentSeed{{ID: "1", Title: "t", VisionRef: "BAD", MissionRef: "MIS-1", GoalRef: "GOAL-1"}})
	require.ErrorIs(t, err, ErrIntentSeedCorrupt)

	streams, err := seedH.Hydrate([]IntentSeed{
		{ID: "s1", Title: "t1", VisionRef: "VIS-1", MissionRef: "MIS-1", GoalRef: "GOAL-1"},
		{ID: "s1", Title: "t1", VisionRef: "VIS-1", MissionRef: "MIS-1", GoalRef: "GOAL-1"},
	})
	require.NoError(t, err)
	require.Len(t, streams, 1)
	assert.Equal(t, []string{"s1"}, streams[0].SeedIDs)
}

func TestAmbientBoundary_ConsensusLifecycleAndTransceiver(t *testing.T) {
	var nilArb *AmbientConsensusArbiter
	require.ErrorIs(t, nilArb.Start(context.Background()), ErrNilReceiver)
	require.ErrorIs(t, nilArb.Stop(), ErrNilReceiver)
	assert.Equal(t, 0, nilArb.ReapExpiredLeases())
	_, err := nilArb.ProposeTask("t", nil)
	require.ErrorIs(t, err, ErrNilReceiver)

	arb := NewConsensusArbiter(WithReapInterval(testAmbientTickShort))
	require.NoError(t, arb.Start(context.Background()))
	require.ErrorIs(t, arb.Start(context.Background()), ErrArbiterAlreadyRun)

	_, err = arb.ProposeTask("t-live", nil)
	require.NoError(t, err)
	_, err = arb.LeaseTask("t-live", "w1", testAmbientLeaseTTL)
	require.NoError(t, err)
	_, err = arb.ProposeTask("t-live", nil)
	require.ErrorIs(t, err, ErrTaskAlreadyLeased)
	require.NoError(t, arb.CommitTask("t-live", "w1"))
	_, err = arb.ProposeTask("t-live", nil)
	require.ErrorIs(t, err, ErrTaskAlreadyCommitted)
	_, err = arb.LeaseTask("t-bad-dur", "w1", 0)
	require.ErrorIs(t, err, ErrInvalidLeaseDuration)

	require.NoError(t, arb.Stop())
	require.NoError(t, arb.Close())
	require.ErrorIs(t, arb.Start(context.Background()), ErrArbiterClosed)

	// Transceiver nil inbox boundary
	tr := &Transceiver{}
	require.Error(t, tr.EmitEnvelope(context.Background(), "file.go", []byte("package x")))

	// ASTAnalyzer on non-go and _test.go paths
	an := NewASTAnalyzer()
	preds, err := an.Analyze("readme.md")
	require.NoError(t, err)
	assert.Nil(t, preds)
	preds, err = an.Analyze("foo_test.go")
	require.NoError(t, err)
	assert.Nil(t, preds)
	preds, err = an.Analyze(filepath.Join(t.TempDir(), "missing.go"))
	require.NoError(t, err)
	assert.Nil(t, preds)

	// SuspendContext / WakeContext missing arg errors
	_, err = SuspendContext("", "a", map[string]any{"k": 1}, nil)
	require.Error(t, err)
	_, err = SuspendContext(t.TempDir(), "", map[string]any{"k": 1}, nil)
	require.Error(t, err)
	_, err = SuspendContext(t.TempDir(), "a", nil, nil)
	require.Error(t, err)
	_, err = WakeContext("", "a", nil)
	require.Error(t, err)
	_, err = WakeContext(t.TempDir(), "", nil)
	require.Error(t, err)
	_, err = WakeContext(t.TempDir(), "missing-agent", nil)
	require.Error(t, err)
}

func TestAmbientBoundary_EngineLifecycleAndHolonSupervisor(t *testing.T) {
	var nilEng *AmbientEngine
	assert.Equal(t, EngineStateStopped, nilEng.Status().State)
	assert.Equal(t, EngineTelemetry{}, nilEng.Telemetry())
	assert.Equal(t, TelemetryStatusStopped, nilEng.TelemetryReport().GetStatus())

	eng := newTestBoundaryEngine(t, func(cfg *AmbientEngineConfig) {
		cfg.EnableLiveness = true
		cfg.ProjectRoot = t.TempDir()
	})

	require.NoError(t, eng.Start(context.Background()))
	status := eng.Status()
	assert.Equal(t, EngineStateRunning, status.State)
	assert.NotEmpty(t, status.Subcomponents)
	telem := eng.Telemetry()
	assert.GreaterOrEqual(t, telem.CurrentCapacity, 0)
	report := eng.TelemetryReport()
	assert.Equal(t, TelemetryStatusHealthy, report.GetStatus())
	require.NoError(t, eng.Stop())

	// HolonLifecycleRegistry and InvariantConcurrencySupervisor errors
	reg := NewHolonLifecycleRegistry()
	_, found := reg.Get("missing")
	assert.False(t, found)
	require.ErrorIs(t, reg.Transition("missing", HolonPhaseStarting), ErrHolonNotFound)
	require.NoError(t, reg.Register("h1", "purpose"))
	require.ErrorIs(t, reg.Transition("h1", HolonPhaseRegistered), ErrHolonIllegalTransition)
	require.NoError(t, reg.Transition("h1", HolonPhaseFailed))
	require.NoError(t, reg.Transition("h1", HolonPhaseRegistered))

	var nilSup *InvariantConcurrencySupervisor
	require.ErrorIs(t, nilSup.AssertZeroUnmanaged(), ErrConcurrencySupervisorMisconfigured)
	require.ErrorIs(t, nilSup.Go(context.Background(), "h1", "n", "p", func(context.Context) {}), ErrConcurrencySupervisorMisconfigured)
	require.ErrorIs(t, nilSup.StopHolon(context.Background(), "h1"), ErrConcurrencySupervisorMisconfigured)

	sup := NewInvariantConcurrencySupervisor(reg, goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: testAmbientRingCap}))
	require.ErrorIs(t, sup.Go(context.Background(), "", "n", "p", nil), ErrConcurrencySupervisorMisconfigured)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, sup.Go(canceledCtx, "h1", "n", "p", func(context.Context) {}), context.Canceled)
	require.ErrorIs(t, sup.Go(context.Background(), "missing", "n", "p", func(context.Context) {}), ErrHolonNotFound)
	require.ErrorIs(t, sup.StopHolon(context.Background(), "missing"), ErrHolonNotFound)
	require.ErrorIs(t, sup.StopHolon(context.Background(), "h1"), ErrHolonIllegalTransition)
}

func TestAmbientBoundary_HeuristicsIngestAutoMergeAndRiver(t *testing.T) {
	dir := t.TempDir()
	hub := NewEventHub()
	coach := NewCoachHeuristicsWithRoot(hub, dir)
	require.NotNil(t, coach)

	require.NoError(t, hub.Publish(context.Background(), Event{
		Type: EventTypeFilesystem,
		Payload: map[string]any{
			objects.FieldKeyTargetID:  filepath.Join(dir, paths.ProcessDir, "goals", "G-1.yaml"),
			objects.FieldKeyOperation: "WRITE",
			objects.FieldKeySource:    "fswatcher",
		},
	}))
	require.NoError(t, hub.Publish(context.Background(), Event{
		Type: EventTypeSession,
		Payload: map[string]any{
			objects.FieldKeySource:  "cli",
			objects.FieldKeyCommand: "grep foo bar | grep baz",
			"timed_out":             true,
		},
	}))

	secCtx := pkgctx.NewSecurityContext(pkgctx.SystemAccountID, []string{"system"}, []string{"*"})
	svc := NewAmbientIngestService(dir, secCtx)
	svc.BindToHub(hub)
	assert.False(t, svc.WaitForCount(1, testAmbientTickShort))
	assert.True(t, svc.WaitForIdle(testAmbientTickShort))
	svc.WaitForIngests()
	svc.Stop()

	// AutoMergeDaemon error paths
	am := NewAutoMergeDaemon(nil)
	am.execFn = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		if name == ghCmd && len(arg) > 0 && arg[0] == "pr" && arg[1] == "list" {
			return testkit.ManagedCommand(t, ctx, "echo", `[{"number": 1, "title": "Skip", "headRefName": "b", "mergeable": "CONFLICTING"}]`)
		}
		return testkit.ManagedCommand(t, ctx, "false")
	}
	am.poll(context.Background())

	am.execFn = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "echo", "not-json")
	}
	am.poll(context.Background())

	am.execFn = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "false")
	}
	require.Error(t, am.verifyAndMerge(context.Background(), PR{Number: 1, HeadRefName: "feat/x"}))

	// RiverConvergenceEngine boundaries
	_, err := NewRiverConvergenceEngine(context.Background(), RiverConfig{})
	require.Error(t, err)
	_, err = NewRiverConvergenceEngine(context.Background(), RiverConfig{RootVisionID: "v1"})
	require.Error(t, err)
	rc, err := NewRiverConvergenceEngine(context.Background(), RiverConfig{
		RootVisionID:      "v1",
		RootVisionVector:  []float64{1, 0},
		ConvergenceWindow: testAmbientTickShort,
	})
	require.NoError(t, err)
	require.ErrorIs(t, rc.IngestDrop(IntentDrop{}), ErrEmptyMissionID)
	require.ErrorIs(t, rc.IngestDrop(IntentDrop{MissionID: "m1", IntentVector: []float64{1}}), ErrDimensionMismatch)
	require.NoError(t, rc.IngestDrop(IntentDrop{MissionID: "m1", IntentVector: []float64{1, 0}}))
	assert.NotNil(t, rc.ListRivers())
	assert.GreaterOrEqual(t, rc.Metrics().TotalDropsIngested, int64(0))
	_, found := rc.GetRiver("missing")
	assert.False(t, found)
	require.NoError(t, rc.Close())
	require.ErrorIs(t, rc.IngestDrop(IntentDrop{MissionID: "m1", IntentVector: []float64{1, 0}}), ErrEngineClosed)
}
