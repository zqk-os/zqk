package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/telemetry"
)

func envValue(env []string, key string) (string, int) {
	prefix := key + "="
	value := ""
	count := 0
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			value = strings.TrimPrefix(entry, prefix)
			count++
		}
	}
	return value, count
}

func TestAppendTraceEnvironment_PropagatesContextTraceAndRequestID(t *testing.T) {
	tc := telemetry.NewTraceContext()
	ctx := context.WithValue(context.Background(), traceContextEnvKey{}, tc)
	ctx = context.WithValue(ctx, mcpRequestIDKey{}, 42)

	env := appendTraceEnvironment(ctx, []string{
		"PATH=/usr/bin",
		envTraceparent + "=00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01",
		envRequestID + "=old",
	})

	traceparent, count := envValue(env, envTraceparent)
	if count != 1 {
		t.Fatalf("traceparent appears %d times, want 1: %v", count, env)
	}
	if traceparent != tc.FormatTraceparent() {
		t.Errorf("traceparent = %q, want context value %q", traceparent, tc.FormatTraceparent())
	}
	if _, err := telemetry.ParseTraceparent(traceparent); err != nil {
		t.Errorf("propagated traceparent is invalid: %v", err)
	}

	requestID, count := envValue(env, envRequestID)
	if count != 1 || requestID != "42" {
		t.Errorf("request id = %q count=%d, want 42 once", requestID, count)
	}
	if path, _ := envValue(env, "PATH"); path != "/usr/bin" {
		t.Errorf("unrelated environment entry changed: %q", path)
	}
}

func TestAppendTraceEnvironment_UsesOrReplacesEnvironmentTraceparent(t *testing.T) {
	valid := telemetry.NewTraceContext().FormatTraceparent()
	t.Setenv(envTraceparent, valid)
	var nilCtx context.Context
	env := appendTraceEnvironment(nilCtx, nil)
	if got, count := envValue(env, envTraceparent); count != 1 || got != valid {
		t.Errorf("environment traceparent = %q count=%d, want %q", got, count, valid)
	}
	if _, count := envValue(env, envRequestID); count != 0 {
		t.Errorf("request id should be absent without a context request id")
	}

	t.Setenv(envTraceparent, "not-a-traceparent")
	env = appendTraceEnvironment(context.Background(), []string{"A=1"})
	got, count := envValue(env, envTraceparent)
	if count != 1 {
		t.Fatalf("traceparent appears %d times", count)
	}
	if got == "not-a-traceparent" {
		t.Fatal("invalid traceparent was propagated")
	}
	if _, err := telemetry.ParseTraceparent(got); err != nil {
		t.Errorf("replacement traceparent is invalid: %v", err)
	}

	t.Setenv(envTraceparent, "")
	env = appendTraceEnvironment(context.Background(), nil)
	got, _ = envValue(env, envTraceparent)
	if _, err := telemetry.ParseTraceparent(got); err != nil {
		t.Errorf("generated traceparent is invalid: %v", err)
	}
}
