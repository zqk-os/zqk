package validation

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newTestAsyncValidatorForG13(t *testing.T, workers int) *AsyncValidator {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	av := NewAsyncValidator(ctx, t.TempDir(), workers, time.Minute)
	t.Cleanup(cancel)
	return av
}

func fillValidationSemaphore(t *testing.T, av *AsyncValidator) {
	t.Helper()
	for i := 0; i < cap(av.validationSemaphore); i++ {
		av.validationSemaphore <- struct{}{}
	}
}

func TestPlan372G13_AsyncValidatorCallbacks(t *testing.T) {
	t.Parallel()
	av := newTestAsyncValidatorForG13(t, 4)

	var valCalled, resCalled, evCalled, emptyCalled atomic.Bool
	av.SetValidationFunc(func(context.Context, string, string, string, []byte) (*ValidationState, error) {
		valCalled.Store(true)
		return &ValidationState{}, nil
	})
	av.SetResultCallback(func(*ValidationState, error) { resCalled.Store(true) })
	av.SetEventCallback(func(string, string, string, map[string]any, string) { evCalled.Store(true) })
	av.SetQueueEmptyCallback(func() { emptyCalled.Store(true) })

	if _, err := av.validationFunc(context.Background(), "ID", "goal", "f.yaml", nil); err != nil {
		t.Fatalf("validationFunc returned error: %v", err)
	}
	av.resultCallback(&ValidationState{}, nil)
	av.eventCallback("ev", "ID", "msg", nil, "info")
	av.queueEmptyCallback()

	if !valCalled.Load() || !resCalled.Load() || !evCalled.Load() || !emptyCalled.Load() {
		t.Fatalf("callbacks not invoked: val=%v res=%v ev=%v empty=%v",
			valCalled.Load(), resCalled.Load(), evCalled.Load(), emptyCalled.Load())
	}
}

type holdSlotCase struct {
	name         string
	fillSem      bool
	timeout      time.Duration
	yield        time.Duration
	triggerDelay time.Duration
	overBudgetFn func() func(int, int) bool
	trigger      func(av *AsyncValidator, cancel context.CancelFunc)
	wantHeld     bool
	wantTimedOut bool
}

func runHoldSlotCases(t *testing.T, cases []holdSlotCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			av := newTestAsyncValidatorForG13(t, 4)
			if tc.fillSem {
				fillValidationSemaphore(t, av)
			}
			if tc.trigger != nil {
				delay := tc.triggerDelay
				if delay == 0 {
					delay = 5 * time.Millisecond
				}
				time.AfterFunc(delay, func() { tc.trigger(av, av.cancel) })
			}
			overBudget := func(int, int) bool { return false }
			if tc.overBudgetFn != nil {
				overBudget = tc.overBudgetFn()
			}
			yield := tc.yield
			if yield == 0 {
				yield = time.Millisecond
			}
			held, timedOut := av.holdHostAwareValidationSlotWith("OBJ-1", tc.timeout, yield, overBudget)
			if held != tc.wantHeld || timedOut != tc.wantTimedOut {
				t.Fatalf("got (%v, %v), want (%v, %v)", held, timedOut, tc.wantHeld, tc.wantTimedOut)
			}
		})
	}
}

func TestPlan372G13_HoldHostAwareSlot_Outcomes(t *testing.T) {
	t.Parallel()
	runHoldSlotCases(t, []holdSlotCase{
		{
			name:         "already_expired_deadline",
			timeout:      -time.Millisecond,
			wantTimedOut: true,
		},
		{
			name:    "over_budget_yields_then_acquires",
			timeout: time.Second,
			yield:   5 * time.Millisecond,
			overBudgetFn: func() func(int, int) bool {
				var n atomic.Int32
				return func(int, int) bool { return n.Add(1) == 1 }
			},
			wantHeld: true,
		},
		{
			name:         "over_budget_ctx_done",
			timeout:      time.Second,
			yield:        time.Second,
			overBudgetFn: func() func(int, int) bool { return func(int, int) bool { return true } },
			trigger:      func(_ *AsyncValidator, cancel context.CancelFunc) { cancel() },
		},
		{
			name:         "over_budget_shutdown",
			timeout:      time.Second,
			yield:        time.Second,
			overBudgetFn: func() func(int, int) bool { return func(int, int) bool { return true } },
			trigger:      func(av *AsyncValidator, _ context.CancelFunc) { close(av.shutdown) },
		},
	})
}

func TestPlan372G13_HoldHostAwareSlot_SemaphoreWait(t *testing.T) {
	t.Parallel()
	runHoldSlotCases(t, []holdSlotCase{
		{
			name:         "semaphore_timeout",
			fillSem:      true,
			timeout:      5 * time.Millisecond,
			wantTimedOut: true,
		},
		{
			name:    "semaphore_ctx_done",
			fillSem: true,
			timeout: time.Second,
			trigger: func(_ *AsyncValidator, cancel context.CancelFunc) { cancel() },
		},
		{
			name:    "semaphore_shutdown",
			fillSem: true,
			timeout: time.Second,
			trigger: func(av *AsyncValidator, _ context.CancelFunc) { close(av.shutdown) },
		},
		{
			name:         "semaphore_delayed_acquire_logs",
			fillSem:      true,
			timeout:      time.Second,
			triggerDelay: 115 * time.Millisecond,
			trigger:      func(av *AsyncValidator, _ context.CancelFunc) { <-av.validationSemaphore },
			wantHeld:     true,
		},
	})
}

func TestPlan372G13_HoldHostAwareSlot_Wrapper(t *testing.T) {
	t.Parallel()
	av := newTestAsyncValidatorForG13(t, 4)
	held, timedOut := av.holdHostAwareValidationSlot("OBJ-WRAP")
	if !held || timedOut {
		t.Fatalf("expected immediate acquire, got (%v, %v)", held, timedOut)
	}
}

func TestPlan372G13_IDValidatorConstants_Pattern(t *testing.T) {
	t.Parallel()
	specDir := t.TempDir()
	baseSpec := "kind: base_object\nfields:\n  namespace_id:\n    type: string\n    validation:\n      pattern: \"^custom:[a-z]+$\"\n"
	if err := fileutil.WriteFile(filepath.Join(specDir, "base_object.yaml"), []byte(baseSpec), 0o644); err != nil {
		t.Fatalf("write base_object.yaml: %v", err)
	}
	loader := objects.NewSpecLoader(specDir)

	if got := namespaceValidationPatternFrom(&NamespacesConfig{NamespaceValidationPattern: "^abc$"}, nil); got != "^abc$" {
		t.Fatalf("config pattern = %q, want ^abc$", got)
	}
	if got := namespaceValidationPatternFrom(nil, loader); got != "^custom:[a-z]+$" {
		t.Fatalf("spec pattern = %q, want ^custom:[a-z]+$", got)
	}
	if got := namespaceValidationPatternFrom(nil, nil); got != `^(zqk|domain|integration):[a-z0-9_]+(:[a-z0-9_]+)*$` {
		t.Fatalf("fallback pattern = %q", got)
	}
}

func TestPlan372G13_IDValidatorConstants_LayersAndOrigins(t *testing.T) {
	t.Parallel()
	custom := &NamespacesConfig{
		NamespaceLayers: []string{"core", "ext"},
		SystemOrigin:    "sys_orig",
		ProjectOrigin:   "proj_orig",
	}
	if got := validNamespaceLayersFrom(custom); !reflect.DeepEqual(got, []string{"core", "ext"}) {
		t.Fatalf("validNamespaceLayersFrom(custom) = %v", got)
	}
	if got := validNamespaceLayersFrom(nil); !reflect.DeepEqual(got, []string{"zqk", "domain", "integration"}) {
		t.Fatalf("validNamespaceLayersFrom(nil) = %v", got)
	}
	if got := defaultNamespaceLayerRef(custom, 0, ":kernel", "fallback"); got != "core:kernel" {
		t.Fatalf("defaultNamespaceLayerRef(custom) = %q", got)
	}
	if got := defaultNamespaceLayerRef(nil, 1, ":organizational", "domain:organizational"); got != "domain:organizational" {
		t.Fatalf("defaultNamespaceLayerRef(nil) = %q", got)
	}
	if got := defaultOriginFrom(custom, true); got != "sys_orig" {
		t.Fatalf("defaultOriginFrom(custom, true) = %q", got)
	}
	if got := defaultOriginFrom(custom, false); got != "proj_orig" {
		t.Fatalf("defaultOriginFrom(custom, false) = %q", got)
	}
	if got := defaultOriginFrom(nil, true); got != "zqk" {
		t.Fatalf("defaultOriginFrom(nil, true) = %q", got)
	}
}

func TestPlan372G13_PathDiscovery(t *testing.T) {
	resetDiscoveredPaths()
	t.Cleanup(resetDiscoveredPaths)

	if got := rememberDiscoveredPathWith("rel", true, func() (string, error) {
		return "", errors.New("getwd failed")
	}, func() (string, error) {
		return "/unused", nil
	}, func() string { return "/fallback-getwd" }); got != "/fallback-getwd" {
		t.Fatalf("getwd error path = %q", got)
	}

	if got := rememberDiscoveredPathWith("rel-err", false, func() (string, error) {
		return t.TempDir(), nil
	}, func() (string, error) {
		return "", errors.New("load failed")
	}, func() string { return "/fallback-load" }); got != "/fallback-load" {
		t.Fatalf("load error path = %q", got)
	}

	var calls int
	got1 := rememberDiscoveredPath("rel-ok", true, func() string {
		calls++
		return "/cached/path"
	})
	got2 := rememberDiscoveredPath("rel-ok", true, func() string {
		calls++
		return "/should-not-run"
	})
	if got1 != "/cached/path" || got2 != "/cached/path" || calls != 1 {
		t.Fatalf("cache behavior: got1=%q got2=%q calls=%d", got1, got2, calls)
	}
}

func TestPlan372G13_SetupTestEnvironment(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	absRoot, err := setupTestEnvironment(dir)
	if err != nil {
		t.Fatalf("setupTestEnvironment(dir) failed: %v", err)
	}
	if absRoot == "" {
		t.Fatal("expected non-empty absRoot")
	}

	blockingFile := filepath.Join(dir, "not_a_dir")
	if err := fileutil.WriteFile(blockingFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if _, err := setupTestEnvironment(blockingFile); err == nil {
		t.Fatal("expected error when testRoot is an existing file")
	}
	if _, err := setupTestEnvironmentWith(dir, func(string) (string, error) {
		return "", errors.New("abs failed")
	}); err == nil {
		t.Fatal("expected error when absFn fails")
	}
}
