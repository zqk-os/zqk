package metricsrecording

import (
	"os"
	"testing"
)

func TestAsyncAuditMetricsEvents_DefaultDisabledInTests(t *testing.T) {
	if value, set := os.LookupEnv(AsyncAuditMetricsEventsEnv()); !set || value != "0" {
		t.Fatalf("test binary switch = %q, set=%v; initialization should set it to 0", value, set)
	}
	if AsyncAuditMetricsEventsEnabled() {
		t.Fatal("asynchronous audit and metrics writes should be disabled by default in tests")
	}
	t.Setenv(AsyncAuditMetricsEventsEnv(), "0")
	if AsyncAuditMetricsEventsEnabled() {
		t.Fatal("asynchronous audit and metrics writes should be disabled when the switch is 0")
	}
	ran := false
	DispatchAsyncAuditMetricsEvent(func(work func()) { work() }, func() { ran = true })
	if ran {
		t.Fatal("disabled dispatch ran the write")
	}

	if AsyncAuditMetricsEventsEnv() == "" {
		t.Fatal("switch environment variable name is empty")
	}
	if !AsyncAuditMetricsEventsRunInline() {
		t.Fatal("test processes should run enabled audit and metrics writes inline")
	}
}

func TestAsyncAuditMetricsEvents_EnvironmentValues(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"0", false},
		{"false", false},
		{" FALSE ", false},
		{"1", true},
		{"true", true},
		{" TRUE ", true},
		{"unexpected", false},
	}
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv(AsyncAuditMetricsEventsEnv(), tc.value)
			if got := AsyncAuditMetricsEventsEnabled(); got != tc.want {
				t.Errorf("AsyncAuditMetricsEventsEnabled() with %q = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}

func TestAsyncAuditMetricsEvents_ScopedOptIn(t *testing.T) {
	t.Setenv(AsyncAuditMetricsEventsEnv(), "0")
	if AsyncAuditMetricsEventsEnabled() {
		t.Fatal("expected disabled before opt-in")
	}

	EnterAllowAsyncAuditMetricsEvents()
	EnterAllowAsyncAuditMetricsEvents()
	if !AsyncAuditMetricsEventsEnabled() {
		t.Fatal("scoped opt-in should enable writes")
	}
	LeaveAllowAsyncAuditMetricsEvents()
	if !AsyncAuditMetricsEventsEnabled() {
		t.Fatal("one remaining scope should keep writes enabled")
	}
	LeaveAllowAsyncAuditMetricsEvents()
	if AsyncAuditMetricsEventsEnabled() {
		t.Fatal("writes should be disabled after all scopes end")
	}
	LeaveAllowAsyncAuditMetricsEvents()
	if AsyncAuditMetricsEventsEnabled() {
		t.Fatal("extra leave must not enable writes")
	}
	LeaveAllowRecording()
	LeaveHotPathNoPersist()
}

func TestAsyncAuditMetricsEvents_DispatchEnabledRunsInlineAndWaits(t *testing.T) {
	t.Setenv(AsyncAuditMetricsEventsEnv(), "1")
	DispatchAsyncAuditMetricsEvent(nil, nil)

	calls := 0
	startedAsync := false
	DispatchAsyncAuditMetricsEvent(func(work func()) {
		startedAsync = true
		work()
	}, func() { calls++ })
	if calls != 1 {
		t.Fatalf("enabled write ran %d times, want 1", calls)
	}
	if startedAsync {
		t.Fatal("enabled write in a test used the asynchronous starter")
	}
	WaitForAsyncAuditMetricsEvents()
}
