package mcp

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/zqk-os/zqk/pkg/telemetry"
)

type mcpRequestIDKey struct{}

const (
	envTraceparent = "ZQK_TRACEPARENT"
	envRequestID   = "ZQK_REQUEST_ID"
)

// appendTraceEnvironment propagates the W3C traceparent and JSON-RPC request ID
// to CLI subprocesses started by MCP.
func appendTraceEnvironment(ctx context.Context, env []string) []string {
	traceparent := strings.TrimSpace(os.Getenv(envTraceparent))
	if ctx != nil {
		if tc, ok := ctx.Value(traceContextEnvKey{}).(telemetry.TraceContext); ok {
			traceparent = tc.FormatTraceparent()
		}
	}
	if traceparent == "" {
		traceparent = telemetry.NewTraceContext().FormatTraceparent()
	}
	if _, err := telemetry.ParseTraceparent(traceparent); err != nil {
		traceparent = telemetry.NewTraceContext().FormatTraceparent()
	}
	env = replaceEnv(env, envTraceparent, traceparent)

	if ctx != nil {
		if id := ctx.Value(mcpRequestIDKey{}); id != nil {
			env = replaceEnv(env, envRequestID, fmt.Sprintf("%v", id))
		}
	}
	return env
}

type traceContextEnvKey struct{}

func replaceEnv(env []string, key, value string) []string {
	prefix := key + "="
	var out []string
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, prefix+value)
}
