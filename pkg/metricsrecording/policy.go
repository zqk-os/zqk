// Package metricsrecording centralizes whether test runs should record metrics (storage
// counters, pipeline sampling, metric object creation). Production binaries always record;
// binaries built with "go test" default to not recording unless opted in.
package metricsrecording

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// AsyncAuditMetricsEventsEnv is the supported switch for asynchronous audit and
// metrics event writes.
//
//   - unset: enabled in production binaries, disabled in Go test binaries
//   - "0" or "false": disabled
//   - "1" or "true": enabled, including in tests that verify persistence
//
// Go test binaries set the variable to "0" when it is unset, so child processes
// started by tests inherit the disabled setting. Tests that verify audit or
// metrics persistence can set it to "1", or call EnterAllowAsyncAuditMetricsEvents.
const asyncAuditMetricsEventsEnvSuffix = "TEST_ASYNC_AUDIT_METRICS_EVENTS"

var (
	allowAsyncAuditMetricsEventsRef int32
	asyncAuditMetricsEventsWG       sync.WaitGroup
	isInTest                        = zqkenv.IsInTest
)

func init() {
	initAsyncAuditMetricsEventsEnv(testing.Testing(), os.LookupEnv, os.Setenv)
}

func initAsyncAuditMetricsEventsEnv(isTest bool, lookupEnv func(string) (string, bool), setEnv func(string, string) error) {
	if !isTest {
		return
	}
	key := AsyncAuditMetricsEventsEnv()
	if _, set := lookupEnv(key); set {
		return
	}
	if err := setEnv(key, "0"); err != nil {
		logging.LogSwallowedError(err)
	}
}

// AsyncAuditMetricsEventsEnv returns the environment variable that controls
// asynchronous audit and metrics event writes.
func AsyncAuditMetricsEventsEnv() string {
	return brand.EnvVar(asyncAuditMetricsEventsEnvSuffix)
}

// EnterAllowAsyncAuditMetricsEvents allows asynchronous audit and metrics event
// writes for a test scope. Pair it with LeaveAllowAsyncAuditMetricsEvents.
func EnterAllowAsyncAuditMetricsEvents() {
	atomic.AddInt32(&allowAsyncAuditMetricsEventsRef, 1)
}

// LeaveAllowAsyncAuditMetricsEvents ends one scope started with
// EnterAllowAsyncAuditMetricsEvents.
func LeaveAllowAsyncAuditMetricsEvents() {
	decRef(&allowAsyncAuditMetricsEventsRef)
}

// AsyncAuditMetricsEventsEnabled reports whether asynchronous audit and metrics
// event writes should run.
//
// Production binaries enable these writes unless the switch is explicitly set to
// "0" or "false". Go test binaries disable them unless the switch is set to "1"
// or "true", or EnterAllowAsyncAuditMetricsEvents is active.
func AsyncAuditMetricsEventsEnabled() bool {
	if atomic.LoadInt32(&allowAsyncAuditMetricsEventsRef) > 0 {
		return true
	}
	value, set := os.LookupEnv(AsyncAuditMetricsEventsEnv())
	if set {
		value = strings.TrimSpace(value)
		if value == "0" || strings.EqualFold(value, "false") {
			return false
		}
		if isTruthy(value) {
			return true
		}
	}
	return !isInTest()
}

// AsyncAuditMetricsEventsRunInline reports whether enabled asynchronous audit
// and metrics event writes should run on the caller's goroutine. Test processes
// run them inline so writes that a test opted into finish before the test and
// its temporary-directory cleanup return.
func AsyncAuditMetricsEventsRunInline() bool {
	return isInTest()
}

// DispatchAsyncAuditMetricsEvent runs work according to the asynchronous audit
// and metrics event switch.
//
// Disabled work is skipped before it can open storage or start background
// writers. In tests, enabled work runs inline and is complete when this function
// returns. In production, start launches work asynchronously.
func DispatchAsyncAuditMetricsEvent(start func(work func()), work func()) {
	if work == nil || !AsyncAuditMetricsEventsEnabled() {
		return
	}
	if AsyncAuditMetricsEventsRunInline() {
		asyncAuditMetricsEventsWG.Add(1)
		defer asyncAuditMetricsEventsWG.Done()
		work()
		return
	}
	asyncAuditMetricsEventsWG.Add(1)
	tracked := func() {
		defer asyncAuditMetricsEventsWG.Done()
		work()
	}
	if start == nil {
		tracked()
		return
	}
	start(tracked)
}

// WaitForAsyncAuditMetricsEvents waits for asynchronous audit and metrics event
// writes that have already started.
func WaitForAsyncAuditMetricsEvents() {
	asyncAuditMetricsEventsWG.Wait()
}

const (
	envEnabledNumeric = "1"
	envEnabledLiteral = "true"
)

var allowRecordingRef int32
var hotPathNoPersistRef int32

// EnterAllowRecording marks the current test scope as allowed to record metrics (refcounted).
// Pair with LeaveAllowRecording via t.Cleanup. Used by storage.TestingFactory when
// TestEnvironmentOptions.NoopStorageMetrics is false, or by tests that exercise metrics.
func EnterAllowRecording() {
	atomic.AddInt32(&allowRecordingRef, 1)
}

// LeaveAllowRecording ends one scope started with EnterAllowRecording.
func LeaveAllowRecording() {
	decRef(&allowRecordingRef)
}

// EnterHotPathNoPersist suppresses metric-object Create (and related recording)
// for the rest of this process until LeaveHotPathNoPersist. system check was
// spawning hundreds of coordinator_metrics_router Gs that serialized on
// FileObjectStorage.Create and timed out the 5m CLI floor.
func EnterHotPathNoPersist() {
	atomic.AddInt32(&hotPathNoPersistRef, 1)
}

// LeaveHotPathNoPersist ends one EnterHotPathNoPersist scope.
func LeaveHotPathNoPersist() {
	decRef(&hotPathNoPersistRef)
}

func decRef(p *int32) {
	for {
		v := atomic.LoadInt32(p)
		if v <= 0 {
			return
		}
		if atomic.CompareAndSwapInt32(p, v, v-1) {
			return
		}
	}
}

var isTesting = testing.Testing

// Enabled returns true if metrics recording should run (storage counters, pipeline Sample,
// MetricFactory creates, etc.).
//
// In non-test binaries, this is always true unless EnterHotPathNoPersist is active
// (system check). In test binaries, recording is off unless:
//   - ZQK_TEST_METRICS_RECORDING is 1 or true (whole suite / CI), or
//   - at least one active EnterAllowRecording scope (e.g. SetupCompleteTestEnvironment with
//     NoopStorageMetrics: false), or
//   - tests call EnterAllowRecording directly.
func Enabled() bool {
	if atomic.LoadInt32(&hotPathNoPersistRef) > 0 {
		return false
	}
	if !isTesting() {
		return true
	}
	if isTruthy(zqkenv.TestMetricsRecording().Get()) || config.TestingMetricsRecording().OrDefault(false) {
		return true
	}
	return atomic.LoadInt32(&allowRecordingRef) > 0
}

func isTruthy(value string) bool {
	value = strings.TrimSpace(value)
	return value == envEnabledNumeric || strings.EqualFold(value, envEnabledLiteral)
}

// CollectAndReset executes collection if metrics recording is enabled, then executes reset.
func CollectAndReset(collect func() (string, error), reset func()) (string, error) {
	if !Enabled() || collect == nil {
		return "", nil
	}
	metricID, err := collect()
	if err != nil {
		return "", err
	}
	if reset != nil {
		reset()
	}
	return metricID, nil
}
