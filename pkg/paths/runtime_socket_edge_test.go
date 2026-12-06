package paths

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeTelemetryAndLedgerPaths(t *testing.T) {
	root := t.TempDir()

	ledger := LLMUsageLedgerPath(root)
	if !strings.HasPrefix(ledger, root) || !strings.HasSuffix(ledger, LLMUsageLedgerFile) {
		t.Fatalf("unexpected LLMUsageLedgerPath: %q", ledger)
	}

	latest := AmbientTelemetryLatestPath(root)
	if latest != filepath.Join(root, AmbientTelemetryLatestRelFile) {
		t.Fatalf("unexpected AmbientTelemetryLatestPath: %q", latest)
	}

	report := AmbientTelemetryPath(root)
	if !strings.HasPrefix(report, root) || !strings.HasSuffix(report, filepath.Join("ambient", "telemetry.json")) {
		t.Fatalf("unexpected AmbientTelemetryPath: %q", report)
	}
}

func TestShortRuntimeSocketDirAndBindError(t *testing.T) {
	if got := ShortRuntimeSocketDir(""); got != "" {
		t.Fatalf("expected empty dir for empty root, got %q", got)
	}

	root := t.TempDir()
	dir := ShortRuntimeSocketDir(root)
	if dir == "" {
		t.Fatal("expected non-empty ShortRuntimeSocketDir")
	}
	sockPath := filepath.Join(dir, "overseer.sock")
	if !IsShortRuntimeSocketPath(sockPath) {
		t.Fatalf("expected IsShortRuntimeSocketPath(%q) = true", sockPath)
	}

	// Negative cases for IsShortRuntimeSocketPath
	if IsShortRuntimeSocketPath("") {
		t.Fatal("expected false for empty socket path")
	}
	if IsShortRuntimeSocketPath("/tmp/zqk-1000/not-hex-zzzzzzzz/a.sock") {
		t.Fatal("expected false for non-hex hash dir")
	}
	if IsShortRuntimeSocketPath("/tmp/zqk-1000/short/a.sock") {
		t.Fatal("expected false for short hash dir")
	}
	if IsShortRuntimeSocketPath("/tmp/other-1000/0123456789abcdef/a.sock") {
		t.Fatal("expected false for non-zqk user dir")
	}

	// WrapUnixSocketBindError
	if err := WrapUnixSocketBindError(sockPath, nil); err != nil {
		t.Fatalf("expected nil error when err is nil, got %v", err)
	}
	baseErr := errors.New("address already in use")
	shortErr := WrapUnixSocketBindError("/tmp/a.sock", baseErr)
	if shortErr == nil || !strings.Contains(shortErr.Error(), "listen on unix socket /tmp/a.sock") {
		t.Fatalf("unexpected short WrapUnixSocketBindError: %v", shortErr)
	}
	longPath := "/" + strings.Repeat("a", MaxUnixSocketPathBytes+10) + ".sock"
	longErr := WrapUnixSocketBindError(longPath, baseErr)
	if longErr == nil || !strings.Contains(longErr.Error(), "exceeds safe sun_path limit") {
		t.Fatalf("unexpected long WrapUnixSocketBindError: %v", longErr)
	}
}
