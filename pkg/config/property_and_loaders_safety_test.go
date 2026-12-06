package config

import (
	"testing"
)

func TestProperty_OrDefault_InvalidEnvFallsBack(t *testing.T) {
	intCfg := 42
	pInt := Property[int]{Name: "Test.InvalidIntEnv", Value: &intCfg}
	t.Setenv(envKey(pInt.Name), "not-an-int")
	if got := pInt.OrDefault(7); got != 42 {
		t.Fatalf("malformed int env returned %d, want config value 42", got)
	}
	t.Setenv(envKey(pInt.Name), " 99 ")
	if got := pInt.OrDefault(7); got != 99 {
		t.Fatalf("valid trimmed int env returned %d, want 99", got)
	}

	floatCfg := 3.5
	pFloat := Property[float64]{Name: "Test.InvalidFloatEnv", Value: &floatCfg}
	for _, bad := range []string{"not-a-float", "NaN", "Inf", "-Inf"} {
		t.Setenv(envKey(pFloat.Name), bad)
		if got := pFloat.OrDefault(1.5); got != 3.5 {
			t.Fatalf("malformed float env %q returned %v, want config value 3.5", bad, got)
		}
	}
	t.Setenv(envKey(pFloat.Name), "2.25")
	if got := pFloat.OrDefault(1.5); got != 2.25 {
		t.Fatalf("valid float env returned %v, want 2.25", got)
	}

	boolCfg := true
	pBool := Property[bool]{Name: "Test.InvalidBoolEnv", Value: &boolCfg}
	t.Setenv(envKey(pBool.Name), "maybe")
	if got := pBool.OrDefault(false); !got {
		t.Fatal("malformed bool env overwrote true config with false")
	}
	t.Setenv(envKey(pBool.Name), "FALSE")
	if got := pBool.OrDefault(true); got {
		t.Fatal("case-insensitive FALSE env should return false")
	}
	t.Setenv(envKey(pBool.Name), "TRUE")
	if got := pBool.OrDefault(false); !got {
		t.Fatal("case-insensitive TRUE env should return true")
	}
}

func TestEnvKey_UTF8Safe(t *testing.T) {
	got := envKey("caféName.subKey")
	if got == "" {
		t.Fatal("envKey returned empty string for UTF-8 name")
	}
}

func TestSchedulerLoaders_NilReceiverSafe(t *testing.T) {
	var logsLoader *SchedulerLogsLoader
	cfg, err := logsLoader.Load()
	if err != nil {
		t.Fatalf("nil SchedulerLogsLoader.Load() unexpected error: %v", err)
	}
	if cfg == nil || cfg.JobLogs.MaxLines != defaultMaxJobLogLines {
		t.Fatalf("nil SchedulerLogsLoader.Load() = %+v, want default max_lines %d", cfg, defaultMaxJobLogLines)
	}

	var maintLoader *SchedulerMaintenanceLoader
	if _, err := maintLoader.Load(); err == nil {
		t.Fatal("nil SchedulerMaintenanceLoader.Load() expected error, got nil")
	}
}
