package transceiver

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/transceiver/types"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type callbackProtocolAdapter struct {
	name   string
	sendFn func(ctx context.Context, msg types.Message, action types.Action) error
}

func (a *callbackProtocolAdapter) Name() string { return a.name }

func (a *callbackProtocolAdapter) Validate(types.Action) error { return nil }

//nolint:gocritic // Message passed by value to satisfy ProtocolAdapter contract
func (a *callbackProtocolAdapter) Send(ctx context.Context, msg types.Message, action types.Action) error {
	return a.sendFn(ctx, msg, action)
}

func TestTransceiverCoverageElevation_RouterDispatchAndTransformBoundaries(t *testing.T) {
	t.Parallel()

	router := NewRouter(logging.GetLoggerFromProfile("test"))

	// Duplicate and empty-name adapters are logged and swallowed by registerAdaptersBestEffort.
	validAdapter := &MockAdapter{name: "webhook"}
	duplicateAdapter := &MockAdapter{name: "webhook"}
	emptyNameAdapter := &MockAdapter{name: ""}
	RegisterDefaultAdapters(router, validAdapter, duplicateAdapter, emptyNameAdapter)

	// Unregistered adapter fails closed during executeAction.
	missingErr := router.executeAction(
		context.Background(),
		types.Message{EventType: "job_done"},
		types.Action{Protocol: "unregistered_proto"},
		"missing-adapter-rule",
	)
	require.Error(t, missingErr)
	assert.Contains(t, missingErr.Error(), "protocol adapter not found")

	// Source mismatch rejects match cleanly.
	matched := router.matches(
		types.Message{EventType: "job_done", Source: "other_source"},
		MessageMatcher{EventType: "job_done", Source: "scheduler"},
	)
	assert.False(t, matched)

	// transformPayload with empty IncludeFields copies all payload fields, applies exclude/rename/add, and preserves original.
	origMsg := types.Message{
		EventType: "job_done",
		Source:    "scheduler",
		Payload: map[string]any{
			"keep":   "v1",
			"drop":   "secret",
			"rename": 42,
		},
		Metadata: map[string]string{"job_id": "SCH-99"},
	}
	transformed := router.transformPayload(origMsg, &types.PayloadTransform{
		ExcludeFields: []string{"drop"},
		RenameFields:  map[string]string{"rename": "renamed"},
		AddFields:     map[string]any{"added": true},
	})
	assert.Equal(t, "v1", transformed.Payload["keep"])
	assert.Equal(t, 42, transformed.Payload["renamed"])
	assert.Equal(t, true, transformed.Payload["added"])
	_, hasDrop := transformed.Payload["drop"]
	assert.False(t, hasDrop)
	_, hasOrigDrop := origMsg.Payload["drop"]
	assert.True(t, hasOrigDrop)
	assert.Equal(t, "SCH-99", transformed.Metadata["job_id"])
}

func TestTransceiverCoverageElevation_RetryBackoffMetricsAndRegexCache(t *testing.T) {
	t.Parallel()

	router := NewRouter(logging.GetLoggerFromProfile("test"))

	// executeWithRetry with positive action.Timeout retries and succeeds on second attempt.
	var attempts atomic.Int32
	var sawDeadline atomic.Bool
	flakyAdapter := &callbackProtocolAdapter{
		name: "flaky_timeout",
		sendFn: func(ctx context.Context, _ types.Message, _ types.Action) error {
			if _, ok := ctx.Deadline(); ok {
				sawDeadline.Store(true)
			}
			if attempts.Add(1) == 1 {
				return errors.New("transient failure")
			}
			return nil
		},
	}
	require.NoError(t, router.RegisterAdapter(flakyAdapter))

	router.LoadRules([]RoutingRule{{
		Name:    "retry_with_timeout",
		Enabled: true,
		Match:   MessageMatcher{EventType: "retry_timeout_event"},
		Actions: []types.Action{{
			Protocol: "flaky_timeout",
			Endpoint: "http://127.0.0.1/hook",
			Timeout:  250 * time.Millisecond,
			Retry: &types.RetryConfig{
				MaxAttempts:  3,
				Backoff:      "exponential",
				InitialDelay: time.Millisecond,
				MaxDelay:     5 * time.Millisecond,
			},
		}},
	}})
	require.NoError(t, router.Route(context.Background(), types.Message{EventType: "retry_timeout_event"}))
	assert.Equal(t, int32(2), attempts.Load())
	assert.True(t, sawDeadline.Load())

	// executeWithRetry returns ctx.Err() immediately when context is cancelled during Send.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancelOnSendAdapter := &callbackProtocolAdapter{
		name: "cancel_on_send",
		sendFn: func(_ context.Context, _ types.Message, _ types.Action) error {
			cancel()
			return errors.New("aborted send")
		},
	}
	require.NoError(t, router.RegisterAdapter(cancelOnSendAdapter))
	cancelErr := router.executeWithRetry(
		cancelCtx,
		cancelOnSendAdapter,
		types.Message{EventType: "cancel_event"},
		types.Action{
			Protocol: "cancel_on_send",
			Retry: &types.RetryConfig{
				MaxAttempts:  3,
				InitialDelay: 50 * time.Millisecond,
			},
		},
		"cancel-rule",
	)
	require.ErrorIs(t, cancelErr, context.Canceled)

	// calculateBackoff default/unknown strategy clamps to MaxDelay.
	clamped := router.calculateBackoff(10*time.Millisecond, &types.RetryConfig{
		Backoff:  "custom_unknown",
		MaxDelay: 15 * time.Millisecond,
	})
	assert.Equal(t, 15*time.Millisecond, clamped)

	// RouterMetrics.GetSnapshot computes AvgRoutingTime when RoutingCount > 0.
	metrics := router.GetMetrics()
	metrics.RecordRoutingTime(4 * time.Millisecond)
	metrics.RecordRoutingTime(8 * time.Millisecond)
	snap := metrics.GetSnapshot()
	assert.Greater(t, snap.AvgRoutingTime, time.Duration(0))
	assert.GreaterOrEqual(t, snap.MaxRoutingTime, 8*time.Millisecond)

	// getCachedRegexp exercises cache miss followed by deterministic cache hit.
	re1, err := getCachedRegexp(`^coverage_elevation_[0-9]+$`)
	require.NoError(t, err)
	re2, err := getCachedRegexp(`^coverage_elevation_[0-9]+$`)
	require.NoError(t, err)
	assert.Same(t, re1, re2)
	assert.True(t, re2.MatchString("coverage_elevation_42"))
}

func TestTransceiverCoverageElevation_RuleLoaderAndValidationBoundaries(t *testing.T) {
	t.Parallel()

	// LoadAndValidateRules propagates read errors cleanly.
	tmpDir := t.TempDir()
	loader := NewRoutingRuleLoader(tmpDir, logging.GetLoggerFromProfile("test"))
	rules, valErrs, err := loader.LoadAndValidateRules(filepath.Join(tmpDir, "missing.yaml"), nil)
	require.Error(t, err)
	assert.Nil(t, rules)
	assert.Nil(t, valErrs)

	// LoadAllRules returns an error when rulesDir points to a regular file instead of a directory.
	regularFile := filepath.Join(tmpDir, "not_a_dir.yaml")
	require.NoError(t, fileutil.WriteFile(regularFile, []byte("[]\n"), paths.FilePerm644))
	fileLoader := NewRoutingRuleLoader(regularFile, logging.GetLoggerFromProfile("test"))
	_, err = fileLoader.LoadAllRules()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read routing rules directory")

	// LoadAllRules skips subdirectories and loads valid YAML rules.
	rulesDir := filepath.Join(tmpDir, "rules")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(rulesDir, "nested_subdir"), paths.DirPerm755))
	ruleYAML := `- name: valid_rule
  enabled: true
  priority: 10
  match:
    event_type: job_completed
  actions:
    - protocol: webhook
      endpoint: https://example.invalid/hook
      retry:
        max_attempts: 2
        backoff: exponential
        initial_delay: 10ms
        max_delay: 100ms
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(rulesDir, "valid.yaml"), []byte(ruleYAML), paths.FilePerm644))
	dirLoader := NewRoutingRuleLoader(rulesDir, logging.GetLoggerFromProfile("test"))
	loaded, err := dirLoader.LoadAllRules()
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	assert.Equal(t, "valid_rule", loaded[0].Name)

	// ValidateRoutingRule with nil router skips adapter lookup and accepts valid backoff strategies.
	for _, backoff := range []string{"exponential", "linear", "fixed"} {
		rule := RoutingRule{
			Name:     "rule_" + backoff,
			Enabled:  true,
			Priority: 5,
			Match:    MessageMatcher{EventType: "job_completed"},
			Actions: []types.Action{{
				Protocol: "webhook",
				Endpoint: "https://example.invalid/hook",
				Retry: &types.RetryConfig{
					MaxAttempts:  2,
					Backoff:      backoff,
					InitialDelay: time.Millisecond,
					MaxDelay:     10 * time.Millisecond,
				},
			}},
		}
		errs := ValidateRoutingRule(rule, nil)
		assert.Empty(t, errs, "expected valid backoff %q with nil router to produce zero errors", backoff)
	}
}

func withTestDefaultGoroutineBudget(t *testing.T) {
	t.Helper()
	prevBudget := goroutinelabels.DefaultBudget()
	goroutinelabels.SetDefaultBudget(goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 64}))
	t.Cleanup(func() {
		goroutinelabels.SetDefaultBudget(prevBudget)
	})
}

func TestTransceiverCoverageElevation_AsyncRouterBudgetAndQueueCloseBoundaries(t *testing.T) {
	// Serial: temporarily configures process-wide goroutinelabels.DefaultBudget.
	withTestDefaultGoroutineBudget(t)

	// MessageVerification.StartCleanup honors active DefaultBudget and stops on context cancellation.
	mv := NewMessageVerification(logging.GetLoggerFromProfile("test"), time.Second)
	cleanupCtx, cleanupCancel := context.WithCancel(context.Background())
	mv.StartCleanup(cleanupCtx)
	cleanupCancel()

	// InitiateShutdown on an unstarted AsyncRouter is a safe no-op.
	unstartedRouter := NewRouter(logging.GetLoggerFromProfile("test"))
	unstartedAsync := NewAsyncRouter(context.Background(), unstartedRouter, 1, 4, nil)
	require.NoError(t, unstartedAsync.InitiateShutdown())

	// Stop on a router whose queue was already closed recovers from close-of-closed-channel panic and waits cleanly.
	preClosedRouter := NewRouter(logging.GetLoggerFromProfile("test"))
	preClosedAsync := NewAsyncRouter(context.Background(), preClosedRouter, 1, 4, nil)
	require.NoError(t, preClosedAsync.Start(context.Background()))
	close(preClosedAsync.queue)
	require.NoError(t, preClosedAsync.Stop())

	// Worker exits cleanly when its queue channel is closed directly while ctx/shutdown remain open.
	closeQueueRouter := NewRouter(logging.GetLoggerFromProfile("test"))
	deliveredCh := make(chan struct{}, 1)
	require.NoError(t, closeQueueRouter.RegisterAdapter(&callbackProtocolAdapter{
		name: "signal_proto",
		sendFn: func(_ context.Context, _ types.Message, _ types.Action) error {
			select {
			case deliveredCh <- struct{}{}:
			default:
			}
			return nil
		},
	}))
	closeQueueRouter.LoadRules([]RoutingRule{{
		Name:    "signal_rule",
		Enabled: true,
		Match:   MessageMatcher{EventType: "signal_event"},
		Actions: []types.Action{{Protocol: "signal_proto", Endpoint: "local"}},
	}})
	closeQueueAsync := NewAsyncRouter(context.Background(), closeQueueRouter, 1, 4, nil)
	require.NoError(t, closeQueueAsync.Start(context.Background()))
	require.NoError(t, closeQueueAsync.RouteAsync(context.Background(), types.Message{EventType: "signal_event"}))
	select {
	case <-deliveredCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async worker delivery")
	}
	close(closeQueueAsync.queue)
	require.Eventually(t, func() bool {
		return closeQueueAsync.GetActiveWorkers() == 0
	}, 2*time.Second, 5*time.Millisecond, "worker should exit when queue closes")
	require.NoError(t, closeQueueAsync.Stop())
}

func TestTransceiverCoverageElevation_AsyncRouterDrainCancellationBoundary(t *testing.T) {
	// Serial: temporarily configures process-wide goroutinelabels.DefaultBudget for Drain goroutines.
	withTestDefaultGoroutineBudget(t)

	startedCh := make(chan struct{}, 1)
	releaseCh := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorker := func() {
		releaseOnce.Do(func() { close(releaseCh) })
	}
	t.Cleanup(releaseWorker)

	drainRouter := NewRouter(logging.GetLoggerFromProfile("test"))
	require.NoError(t, drainRouter.RegisterAdapter(&callbackProtocolAdapter{
		name: "blocking_proto",
		sendFn: func(_ context.Context, _ types.Message, _ types.Action) error {
			select {
			case startedCh <- struct{}{}:
			default:
			}
			<-releaseCh
			return nil
		},
	}))
	drainRouter.LoadRules([]RoutingRule{{
		Name:    "block_rule",
		Enabled: true,
		Match:   MessageMatcher{EventType: "block_event"},
		Actions: []types.Action{{Protocol: "blocking_proto", Endpoint: "local"}},
	}})

	drainAsync := NewAsyncRouter(context.Background(), drainRouter, 1, 4, nil)
	require.NoError(t, drainAsync.Start(context.Background()))
	require.NoError(t, drainAsync.RouteAsync(context.Background(), types.Message{EventType: "block_event"}))

	select {
	case <-startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for blocking worker to begin")
	}

	shortDrainCtx, shortDrainCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer shortDrainCancel()
	drainErr := drainAsync.Drain(shortDrainCtx)
	require.ErrorIs(t, drainErr, context.DeadlineExceeded)

	releaseWorker()
	fullDrainCtx, fullDrainCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer fullDrainCancel()
	require.NoError(t, drainAsync.Drain(fullDrainCtx))
	require.NoError(t, drainAsync.Stop())
	assert.True(t, drainAsync.IsDrained())
}
