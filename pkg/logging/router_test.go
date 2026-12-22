package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestLogRouter_MultipleDestinations tests routing to multiple destinations
func TestLogRouter_MultipleDestinations(t *testing.T) {
	t.Parallel()
	var stdoutBuf, stderrBuf bytes.Buffer

	router := NewLogRouter()
	router.AddDestination("stdout", &stdoutBuf, InfoLevel, NewTextFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("stderr", &stderrBuf, ErrorLevel, NewTextFormatter(pkgctx.NewSystemContext()))

	logger := router.GetLogger()

	logger.Info("info message")
	logger.Error("error message", nil)

	// Info should go to stdout
	if !strings.Contains(stdoutBuf.String(), "info message") {
		t.Error("Expected info message in stdout")
	}

	// Error should go to both stdout and stderr
	if !strings.Contains(stdoutBuf.String(), "error message") {
		t.Error("Expected error message in stdout")
	}
	if !strings.Contains(stderrBuf.String(), "error message") {
		t.Error("Expected error message in stderr")
	}
}

// TestLogRouter_LevelFiltering tests that destinations respect log levels
func TestLogRouter_LevelFiltering(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer

	router := NewLogRouter()
	router.AddDestination("output", &buf, WarnLevel, NewTextFormatter(pkgctx.NewSystemContext())) // Only WARN and above

	logger := router.GetLogger()

	logger.Debug("debug message")
	logger.Info("info message")
	logger.Warn("warn message")
	logger.Error("error message", nil)

	output := buf.String()

	// Debug and Info should not appear
	if strings.Contains(output, "debug message") {
		t.Error("Debug message should not appear at WarnLevel")
	}
	if strings.Contains(output, "info message") {
		t.Error("Info message should not appear at WarnLevel")
	}

	// Warn and Error should appear
	if !strings.Contains(output, "warn message") {
		t.Error("Warn message should appear")
	}
	if !strings.Contains(output, "error message") {
		t.Error("Error message should appear")
	}
}

// TestLogRouter_DifferentFormatters tests different formatters per destination
func TestLogRouter_DifferentFormatters(t *testing.T) {
	t.Parallel()
	var jsonBuf, textBuf bytes.Buffer

	router := NewLogRouter()
	router.AddDestination("json", &jsonBuf, InfoLevel, NewJSONFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("text", &textBuf, InfoLevel, NewTextFormatter(pkgctx.NewSystemContext()))

	logger := router.GetLogger()
	logger.Info("test message", String("key", "value"))

	// JSON destination should have JSON output
	jsonOutput := jsonBuf.String()
	if !strings.Contains(jsonOutput, "\"message\":\"test message\"") {
		t.Error("Expected JSON format in json destination")
	}

	// Text destination should have text output
	textOutput := textBuf.String()
	if !strings.Contains(textOutput, "[info]") || !strings.Contains(textOutput, "test message") {
		t.Error("Expected text format in text destination")
	}
}

// TestLogRouter_FileDestination tests file destination
func TestLogRouter_FileDestination(t *testing.T) {
	t.Parallel()
	tmpFile, err := fileutil.CreateTemp("", "test-log-*.log")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	defer func() { _ = fileutil.Remove(tmpFile.Name()) }()
	_ = tmpFile.Close()

	router := NewLogRouter()
	err = router.AddFileDestination("file", tmpFile.Name(), InfoLevel, NewTextFormatter(pkgctx.NewSystemContext()))
	if err != nil {
		t.Fatalf("Failed to add file destination: %v", err)
	}

	logger := router.GetLogger()
	logger.Info("file message")

	// Close router to flush file
	_ = router.Close()

	// Read file and verify
	data, err := fileutil.ReadFile(tmpFile.Name())
	if err != nil {
		t.Fatalf("Failed to read log file: %v", err)
	}

	if !strings.Contains(string(data), "file message") {
		t.Error("Expected message in log file")
	}
}

// TestLogRouter_StdoutStderr tests standard output destinations
func TestLogRouter_StdoutStderr(t *testing.T) {
	t.Parallel()
	router := NewLogRouter()
	router.AddStdoutDestination(InfoLevel, NewTextFormatter(pkgctx.NewSystemContext()))
	router.AddStderrDestination(ErrorLevel, NewTextFormatter(pkgctx.NewSystemContext()))

	logger := router.GetLogger()

	// Info should go to stdout
	logger.Info("stdout message")

	// Error should go to stderr
	logger.Error("stderr message", nil)

	// Router should work (we can't easily test stdout/stderr in unit tests,
	// but we can verify the router doesn't crash)
	_ = router.Close()
}

// TestLogRouter_RemoveDestination tests removing destinations
func TestLogRouter_RemoveDestination(t *testing.T) {
	t.Parallel()
	var buf1, buf2 bytes.Buffer

	router := NewLogRouter()
	router.AddDestination("dest1", &buf1, InfoLevel, NewTextFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("dest2", &buf2, InfoLevel, NewTextFormatter(pkgctx.NewSystemContext()))

	logger := router.GetLogger()
	logger.Info("message 1")

	// Remove dest1
	router.RemoveDestination("dest1")

	logger.Info("message 2")

	// dest1 should have message 1 but not message 2
	if !strings.Contains(buf1.String(), "message 1") {
		t.Error("Expected message 1 in dest1")
	}
	if strings.Contains(buf1.String(), "message 2") {
		t.Error("Expected message 2 NOT in dest1 after removal")
	}

	// dest2 should have both messages
	if !strings.Contains(buf2.String(), "message 1") {
		t.Error("Expected message 1 in dest2")
	}
	if !strings.Contains(buf2.String(), "message 2") {
		t.Error("Expected message 2 in dest2")
	}
}

type contextCaptureFormatter struct {
	captured []*LogEntry
}

func (f *contextCaptureFormatter) Format(entry *LogEntry) ([]byte, error) {
	f.captured = append(f.captured, entry)
	return []byte(entry.Message + "\n"), nil
}

func TestRouterLogger_CloneIsolationContextAndObjectRef(t *testing.T) {
	t.Parallel()

	type ctxValKey struct{}
	var jsonBuf, textBuf, compactBuf bytes.Buffer
	captureFmt := &contextCaptureFormatter{}

	router := NewLogRouter()
	router.AddDestination("json", &jsonBuf, DebugLevel, NewJSONFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("text", &textBuf, DebugLevel, NewTextFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("compact", &compactBuf, DebugLevel, NewCompactFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("capture", &bytes.Buffer{}, DebugLevel, captureFmt)

	base := router.GetLogger().WithFields(String("base", "root"))
	ctxA := context.WithValue(pkgctx.NewSystemContext(), ctxValKey{}, "trace-A")
	ctxB := context.WithValue(pkgctx.NewSystemContext(), ctxValKey{}, "trace-B")

	childA := base.WithContext(ctxA).WithFields(String("branch", "A")).WithObjectRef("backlog_item", "BLI-A")
	childB := base.WithContext(ctxB).WithFields(String("branch", "B")).WithObjectRef("priority_plan", "PRI-B")

	base.Info("base_msg")
	childA.Info("child_a_msg")
	childB.Info("child_b_msg")

	if len(captureFmt.captured) != 3 {
		t.Fatalf("expected 3 captured entries, got %d", len(captureFmt.captured))
	}
	if captureFmt.captured[0].Fields["base"] != "root" {
		t.Fatalf("expected base field on base entry, got %+v", captureFmt.captured[0].Fields)
	}
	if _, leaked := captureFmt.captured[0].Fields["branch"]; leaked {
		t.Fatalf("child field leaked into base logger: %+v", captureFmt.captured[0].Fields)
	}
	if _, leaked := captureFmt.captured[0].Fields[objectFieldKeyObjectRef]; leaked {
		t.Fatalf("child object_ref leaked into base logger: %+v", captureFmt.captured[0].Fields)
	}

	if got := captureFmt.captured[1].Context.Value(ctxValKey{}); got != "trace-A" {
		t.Fatalf("expected childA context trace-A, got %v", got)
	}
	if got := captureFmt.captured[2].Context.Value(ctxValKey{}); got != "trace-B" {
		t.Fatalf("expected childB context trace-B, got %v", got)
	}
	if captureFmt.captured[1].Fields["branch"] != "A" || captureFmt.captured[2].Fields["branch"] != "B" {
		t.Fatalf("clone branch isolation failed: A=%+v B=%+v", captureFmt.captured[1].Fields, captureFmt.captured[2].Fields)
	}

	jsonLines := strings.Split(strings.TrimSpace(jsonBuf.String()), "\n")
	if len(jsonLines) != 3 {
		t.Fatalf("expected 3 json lines, got %d: %s", len(jsonLines), jsonBuf.String())
	}
	var entryA map[string]any
	if err := json.Unmarshal([]byte(jsonLines[1]), &entryA); err != nil {
		t.Fatalf("unmarshal childA json: %v", err)
	}
	if entryA["base"] != "root" || entryA["branch"] != "A" {
		t.Fatalf("expected base and branch fields in childA json: %+v", entryA)
	}
	objRefA, ok := entryA[objectFieldKeyObjectRef].(map[string]any)
	if !ok || objRefA[objectFieldKeyKind] != "backlog_item" || objRefA[objectFieldKeyID] != "BLI-A" {
		t.Fatalf("unexpected object_ref in childA json: %+v", entryA[objectFieldKeyObjectRef])
	}

	if !strings.Contains(textBuf.String(), "branch=A") || !strings.Contains(compactBuf.String(), "branch=B") {
		t.Fatalf("expected bound fields in text and compact output; text=%q compact=%q", textBuf.String(), compactBuf.String())
	}
}

func TestRouterAndFormatters_SecretAndCRLFRedaction(t *testing.T) {
	t.Parallel()

	var jsonBuf, textBuf, compactBuf bytes.Buffer
	router := NewLogRouter()
	router.AddDestination("json", &jsonBuf, DebugLevel, NewJSONFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("text", &textBuf, DebugLevel, NewTextFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("compact", &compactBuf, DebugLevel, NewCompactFormatter(pkgctx.NewSystemContext()))

	secretToken := "synthetic-secret-token-xyz"
	secretPass := "synthetic-pass-987"
	secretAPI := "synthetic-apikey-654"
	injected := "ok\r\nFAKE [info] forged=true\ninjected"

	l := router.GetLogger().
		WithFields(
			String("api_key", secretAPI),
			String("note", "Authorization: Bearer "+secretToken+"\r\nline2"),
			Field{Key: "nested", Value: map[string]any{
				"password": secretPass,
				"url":      "https://alice:" + secretPass + "@example.com/hook?token=" + secretToken,
			}},
		).
		WithObjectRef("task\r\nforged", "ID-1\nBearer "+secretToken)

	l.Error("msg "+injected, errors.New("boom api_key="+secretAPI+"\r\nforged"))

	for name, out := range map[string]string{
		"json":    jsonBuf.String(),
		"text":    textBuf.String(),
		"compact": compactBuf.String(),
	} {
		for _, leak := range []string{secretToken, secretPass, secretAPI} {
			if strings.Contains(out, leak) {
				t.Fatalf("%s output leaked secret %q: %s", name, leak, out)
			}
		}
		trimmed := strings.TrimSuffix(out, "\n")
		if strings.ContainsAny(trimmed, "\r\n") {
			t.Fatalf("%s output contains unsanitized CR/LF: %q", name, out)
		}
	}

	// Direct formatter invocation must also sanitize CR/LF and secrets even if caller bypassed Logger.
	directEntry := &LogEntry{
		Timestamp: getCurrentTime(),
		Level:     ErrorLevel,
		Message:   "direct\r\nforged Bearer " + secretToken,
		Error:     errors.New("err password=" + secretPass + "\nnext"),
		Fields: map[string]any{
			"bad\r\nkey": "val\r\nline",
			"secret":     secretAPI,
		},
	}
	for name, f := range map[string]Formatter{
		"json":    NewJSONFormatter(pkgctx.NewSystemContext()),
		"text":    NewTextFormatter(pkgctx.NewSystemContext()),
		"compact": NewCompactFormatter(pkgctx.NewSystemContext()),
	} {
		formatted, err := f.Format(directEntry)
		if err != nil {
			t.Fatalf("%s Format error: %v", name, err)
		}
		out := string(formatted)
		for _, leak := range []string{secretToken, secretPass, secretAPI} {
			if strings.Contains(out, leak) {
				t.Fatalf("direct %s leaked secret %q: %s", name, leak, out)
			}
		}
		trimmed := strings.TrimSuffix(out, "\n")
		if strings.ContainsAny(trimmed, "\r\n") {
			t.Fatalf("direct %s contains CR/LF: %q", name, out)
		}
	}
}
