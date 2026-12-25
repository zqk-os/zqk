package logging

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type errSyncCloseWriter struct {
	writeErr error
	syncErr  error
	closeErr error
	writes   int
	synced   bool
	closed   bool
	buf      bytes.Buffer
}

func (w *errSyncCloseWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return w.buf.Write(p)
}

func (w *errSyncCloseWriter) Sync() error {
	w.synced = true
	return w.syncErr
}

func (w *errSyncCloseWriter) Close() error {
	w.closed = true
	return w.closeErr
}

type valueOnlyWriter struct{}

func (valueOnlyWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

type failingFormatter struct {
	err error
}

func (f failingFormatter) Format(_ *LogEntry) ([]byte, error) {
	return nil, f.err
}

type sampleCLIContext struct {
	Profile string
}

type rawKeyContext struct {
	context.Context
	key string
	val any
}

func (c rawKeyContext) Value(key any) any {
	if s, ok := key.(string); ok && s == c.key {
		return c.val
	}
	return c.Context.Value(key)
}

type sampleValidationObj struct {
	Field       string
	MissingItem string
	CriteriaRef string
	Message     string
}

func cleanupCloser(t *testing.T, c io.Closer) {
	t.Helper()
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Logf("cleanup close returned expected/diagnostic error: %v", err)
		}
	})
}

func saveMCPServingContext(t *testing.T) *pkgctx.MCPServerContext {
	t.Helper()
	mcpCtx := pkgctx.GetMCPServerContext()
	origServing := mcpCtx.IsServing()
	t.Cleanup(func() { mcpCtx.SetServing(origServing) })
	return mcpCtx
}

func newTestBufferedWriter(t *testing.T, sink io.Writer, bufSize int) *BufferedWriter {
	t.Helper()
	cfg := BufferedWriterConfig{
		BufferSize:    bufSize,
		FlushInterval: time.Second,
		FlushOnError:  true,
		FlushOnFatal:  true,
	}
	bw := NewBufferedWriter(sink, cfg)
	cleanupCloser(t, bw)
	return bw
}

func TestBufferedWriter_ErrorAndSyncBoundaries(t *testing.T) {
	t.Run("write error propagates when payload exceeds buffer", func(t *testing.T) {
		bw := newTestBufferedWriter(t, &errSyncCloseWriter{writeErr: errors.New("disk full")}, 16)
		if _, err := bw.Write([]byte("payload-exceeding-16-byte-buffer")); err == nil {
			t.Fatalf("expected write error when underlying writer fails")
		}
	})

	t.Run("force flush and sync propagate flush error", func(t *testing.T) {
		bw := newTestBufferedWriter(t, &errSyncCloseWriter{writeErr: errors.New("flush fail")}, 16)
		if _, err := bw.WriteWithLevel([]byte("err-log"), ErrorLevel); err == nil {
			t.Fatalf("expected force flush error on error level")
		}
		if err := bw.Sync(); err == nil {
			t.Fatalf("expected Sync to propagate flush error")
		}
	})

	t.Run("sync delegates to underlying syncer", func(t *testing.T) {
		sink := &errSyncCloseWriter{syncErr: errors.New("sync failed")}
		bw := newTestBufferedWriter(t, sink, 64)
		if _, err := bw.Write([]byte("hello")); err != nil {
			t.Fatalf("unexpected write error: %v", err)
		}
		if err := bw.Sync(); err == nil || !sink.synced {
			t.Fatalf("expected Sync to call underlying Sync and return error, got synced=%v err=%v", sink.synced, err)
		}
	})
}

func TestGetCommandOutputWriter_AllBranches(t *testing.T) {
	mcpCtx := saveMCPServingContext(t)

	var custom bytes.Buffer
	ctxWithOverride := pkgctx.WithCommandOutputWriter(context.Background(), &custom)
	if got := GetCommandOutputWriter(ctxWithOverride); got != &custom {
		t.Fatalf("expected context override writer")
	}

	mcpCtx.SetServing(true)
	if got := GetCommandOutputWriter(context.Background()); got != io.Discard {
		t.Fatalf("expected io.Discard while MCP server is serving")
	}

	mcpCtx.SetServing(false)
	t.Setenv(zqkenv.MCPAccountID().Name(), "mcp-acct-boundary")
	if got := GetCommandOutputWriter(context.Background()); got != os.Stdout {
		t.Fatalf("expected os.Stdout in MCP subprocess mode")
	}

	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	if got := GetCommandOutputWriter(context.Background()); got != os.Stdout {
		t.Fatalf("expected os.Stdout for standard CLI mode")
	}
}

func TestContextLogger_ProfilesAndLevelOverrides(t *testing.T) {
	ctx := pkgctx.NewSystemContext()
	warnVal := int(WarnLevel)

	cases := []struct {
		name       string
		mcpEnv     string
		loggingCtx *pkgctx.LoggingContext
	}{
		{name: "nil logging context", loggingCtx: nil},
		{name: "ai-agent suppressed", loggingCtx: pkgctx.NewLoggingContext(pkgctx.ProfileAIAgent).WithSuppressDebugToStdout(true)},
		{name: "debug suppressed", loggingCtx: pkgctx.NewLoggingContext(pkgctx.ProfileDebug).WithSuppressDebugToStdout(true)},
		{name: "custom profile normal", loggingCtx: &pkgctx.LoggingContext{Profile: pkgctx.LoggingProfile("custom-boundary"), Level: &warnVal}},
		{name: "custom profile mcp", mcpEnv: "acct-mcp", loggingCtx: &pkgctx.LoggingContext{Profile: pkgctx.LoggingProfile("custom-boundary-mcp")}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(zqkenv.MCPAccountID().Name(), tc.mcpEnv)
			l := GetLoggerFromLoggingContext(ctx, tc.loggingCtx)
			if l == nil {
				t.Fatalf("expected non-nil logger for %s", tc.name)
			}
		})
	}

	t.Setenv(zqkenv.MCPAccountID().Name(), "acct-mcp-default")
	lc := createLoggingContextFromProfile("unknown-profile-name")
	if lc == nil || lc.Profile != pkgctx.ProfileMCP {
		t.Fatalf("expected MCP fallback for unknown profile in MCP mode, got %+v", lc)
	}
}

func TestDecisionContextLogger_NilAndRoutingBoundaries(t *testing.T) {
	var nilDCL *decisionContextLogger
	if nilDCL.rootLogger() != nil || nilDCL.WithFields(String("k", "v")) != nil ||
		nilDCL.WithContext(context.Background()) != nil || nilDCL.WithObjectRef("goal", "G-1") != nil {
		t.Fatalf("expected nil receiver helpers to return nil")
	}
	if err := nilDCL.Close(); err != nil {
		t.Fatalf("expected nil receiver Close to return nil, got %v", err)
	}
	nilDCL.log(InfoLevel, "ignored", nil)

	dc := pkgctx.NewLoggingDecisionContext()
	dc.OperationCtx = pkgctx.NewSystemContext()
	dc.LoggingCtx = pkgctx.NewSystemLoggingContext()
	dc.Component = "dc-comp"
	dc.Operation = "dc-op"

	comp, op := extractDecisionRoutingKeys(
		map[string]any{DecisionLogFieldKeyComponent: "bound-comp", DecisionLogFieldKeyOperation: "bound-op"},
		[]Field{String(DecisionLogFieldKeyComponent, "field-comp"), String(DecisionLogFieldKeyOperation, "field-op")},
		dc,
	)
	if comp != "field-comp" || op != "field-op" {
		t.Fatalf("expected field override keys, got comp=%q op=%q", comp, op)
	}
	comp, op = extractDecisionRoutingKeys(nil, nil, dc)
	if comp != "dc-comp" || op != "dc-op" {
		t.Fatalf("expected decision context fallback keys, got comp=%q op=%q", comp, op)
	}

	ctx := pkgctx.NewSystemContext()
	for _, tc := range []struct {
		format      string
		defaultJSON bool
	}{
		{"json", false},
		{"text", true},
		{"compact", false},
		{"other", true},
		{"other", false},
	} {
		if selectDecisionFormatter(ctx, tc.format, tc.defaultJSON) == nil {
			t.Fatalf("expected non-nil formatter for format=%q defaultJSON=%v", tc.format, tc.defaultJSON)
		}
	}
}

func TestDecisionContextLogger_DestinationsAndFiltering(t *testing.T) {
	tmp := t.TempDir()
	blockerFile := filepath.Join(tmp, "not-a-dir")
	if err := fileutil.WriteStandardFile(blockerFile, []byte("x")); err != nil {
		t.Fatalf("failed to create blocker file: %v", err)
	}

	router := NewLogRouter()
	var sinkBuf bytes.Buffer
	router.AddDestination("buf_info", &sinkBuf, InfoLevel, NewTextFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("stdout_dbg", os.Stdout, DebugLevel, NewTextFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("stderr_dbg", os.Stderr, DebugLevel, NewTextFormatter(pkgctx.NewSystemContext()))

	dc := pkgctx.NewLoggingDecisionContext()
	dc.OperationCtx = pkgctx.NewSystemContext()
	dc.LoggingCtx = pkgctx.NewLoggingContext(pkgctx.ProfileAIAgent).WithSuppressDebugToStdout(true)
	dc.MCPCtx = saveMCPServingContext(t)

	dcl := &decisionContextLogger{
		router:      router,
		decisionCtx: dc,
		loggingCtx:  dc.LoggingCtx,
		projectRoot: tmp,
	}

	if dcl.buildDestination("nil-cfg", nil) != nil ||
		dcl.buildDestination("empty", &pkgctx.LogDestination{}) != nil ||
		dcl.buildDestination("bad-stdio", &pkgctx.LogDestination{Writer: "invalid"}) != nil ||
		dcl.buildDestination("bad-file", &pkgctx.LogDestination{FilePath: filepath.Join(blockerFile, "sub.log")}) != nil {
		t.Fatalf("expected nil destination for invalid/empty configs")
	}
	if dcl.buildDestination("out", &pkgctx.LogDestination{Writer: "stdout", Formatter: "compact"}) == nil ||
		dcl.buildDestination("err", &pkgctx.LogDestination{Writer: "stderr", Formatter: "text"}) == nil {
		t.Fatalf("expected stdout and stderr destinations")
	}

	logFile := filepath.Join(tmp, "decision.log")
	fileCfg := &pkgctx.LogDestination{FilePath: logFile, Formatter: "json", Level: int(InfoLevel)}
	d1 := dcl.getOrCreateDestination("primary", fileCfg)
	d2 := dcl.getOrCreateDestination("alias", fileCfg)
	if d1 == nil || d1 != d2 {
		t.Fatalf("expected deduplicated cached file destination")
	}
	if dcl.getOrCreateDestination("none", &pkgctx.LogDestination{}) != nil {
		t.Fatalf("expected nil for unconfigured destination")
	}

	dc.MCPCtx.SetServing(false)
	dcl.Debug("suppressed-stdout-debug")
	dc.MCPCtx.SetServing(true)
	dcl.Info("mcp-serving-skips-stdio")
	dc.MCPCtx.SetServing(false)

	child := dcl.WithContext(context.Background()).WithObjectRef("requirement", "REQ-1").(*decisionContextLogger)
	if child.rootLogger() != dcl {
		t.Fatalf("expected child rootLogger to point to root owner")
	}
	if (&decisionContextLogger{router: router}).WithContext(context.Background()) == nil {
		t.Fatalf("expected WithContext to work with nil decisionCtx")
	}

	failCloser := &errSyncCloseWriter{closeErr: errors.New("close failed")}
	dcl.cacheDestination("failing-closer", &destination{name: "failing-closer", closer: failCloser})
	if err := dcl.Close(); err == nil || !strings.Contains(err.Error(), "close failed") {
		t.Fatalf("expected Close to aggregate closer error, got %v", err)
	}
}

func TestEventLogger_NilContextLevelsAndHelpers(t *testing.T) {
	var nilEL *EventLogger
	if nilEL.Logger() != nil || nilEL.WithObjectRef("goal", "G-1") != nil ||
		nilEL.WithFields(String("k", "v")) != nil || nilEL.WithContext(context.Background()) != nil {
		t.Fatalf("expected nil EventLogger methods to return nil")
	}

	var buf bytes.Buffer
	base := NewLogger(&buf, DebugLevel, NewJSONFormatter(pkgctx.NewSystemContext()))
	el := &EventLogger{logger: base, ctx: pkgctx.NewSystemContext()}
	if el.Logger() != base {
		t.Fatalf("expected EventLogger.Logger() to return wrapped logger")
	}

	cloned := el.WithContext(context.Background()).WithFields(String("scope", "boundary")).WithObjectRef("plan", "PRI-1")
	if cloned == nil || cloned.Logger() == nil {
		t.Fatalf("expected non-nil cloned EventLogger")
	}

	el.log(DebugLevel, "dbg", nil)
	el.log(InfoLevel, "inf", nil)
	el.log(WarnLevel, "wrn", nil)
	el.log(ErrorLevel, "err", errors.New("boom"))

	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		el.log(FatalLevel, "fatal-msg", errors.New("fatal-err"))
	}()
	if !panicked {
		t.Fatalf("expected FatalLevel log to panic")
	}

	if minInt(2, 5) != 2 || minInt(9, 4) != 4 {
		t.Fatalf("unexpected minInt boundary results")
	}

	if got := extractProfileFromContext(rawKeyContext{Context: context.Background(), key: "profile", val: "debug"}); got != "debug" {
		t.Fatalf("expected direct profile, got %q", got)
	}
	if got := extractProfileFromContext(rawKeyContext{Context: context.Background(), key: "cli_context", val: &sampleCLIContext{Profile: "system"}}); got != "system" {
		t.Fatalf("expected pointer struct profile, got %q", got)
	}
	if got := extractProfileFromContext(context.Background()); got != "human" {
		t.Fatalf("expected default human profile, got %q", got)
	}

	ptrVE := FromObjectsValidationError(&sampleValidationObj{Field: "f", MissingItem: "m", CriteriaRef: "c", Message: "msg"})
	if ptrVE.Field != "f" || ptrVE.CriteriaRef != "c" {
		t.Fatalf("unexpected pointer validation conversion: %+v", ptrVE)
	}
	fallbackVE := FromObjectsValidationError("raw-error-string")
	if fallbackVE.Message != "raw-error-string" {
		t.Fatalf("unexpected fallback validation conversion: %+v", fallbackVE)
	}
}

func TestFluentInt64AndSanitizeFieldValueBoundaries(t *testing.T) {
	var buf bytes.Buffer
	l := NewLogger(&buf, DebugLevel, NewJSONFormatter(pkgctx.NewSystemContext()))
	Fluent(l).Info("int64-boundary").Int64("bytes_written", 1024).Log()
	if !strings.Contains(buf.String(), "1024") {
		t.Fatalf("expected Int64 field in log output: %s", buf.String())
	}

	if sanitizeLogFieldValue("token", "secret-val") != maskedSecretValue {
		t.Fatalf("expected sensitive key masking")
	}
	if sanitizeLogFieldValue("nil_val", nil) != nil {
		t.Fatalf("expected nil value passthrough")
	}
	if got := sanitizeLogFieldValue("err_val", errors.New("line1\nline2")); strings.Contains(got.(string), "\n") {
		t.Fatalf("expected CR/LF sanitization on error value")
	}
	emptyStrMap := sanitizeLogFieldValue("m1", map[string]string{}).(map[string]string)
	if len(emptyStrMap) != 0 {
		t.Fatalf("expected empty map[string]string")
	}
	strMap := sanitizeLogFieldValue("m2", map[string]string{"password": "abc", "safe": "ok\n"}).(map[string]string)
	if strMap["password"] != maskedSecretValue || strings.Contains(strMap["safe"], "\n") {
		t.Fatalf("unexpected sanitized map[string]string: %+v", strMap)
	}
	emptyAnyMap := sanitizeLogFieldValue("m3", map[string]any{}).(map[string]any)
	if len(emptyAnyMap) != 0 {
		t.Fatalf("expected empty map[string]any")
	}
	anyMap := sanitizeLogFieldValue("m4", map[string]any{"nested": []any{"a\nb"}, "empty_slice": []any{}, "str_slice": []string{"x\ny"}, "empty_str_slice": []string{}}).(map[string]any)
	if len(anyMap) != 4 {
		t.Fatalf("expected 4 sanitized entries in map[string]any")
	}
	if sanitizeLogFieldValue("count", 7) != 7 {
		t.Fatalf("expected default scalar passthrough")
	}
}

func TestLogger_InternalErrorAndReflectionBoundaries(t *testing.T) {
	before := internalLoggingErrorCount.Load()
	recordInternalLoggingError(errors.New("internal-io-err"))
	if internalLoggingErrorCount.Load() != before+1 {
		t.Fatalf("expected internalLoggingErrorCount increment")
	}

	writeBestEffort(nil, []byte("ignored"))
	writeBestEffort(&errSyncCloseWriter{writeErr: errors.New("write-err")}, []byte("data"))

	writeBufferedBestEffort(nil, []byte("ignored"), InfoLevel)
	failBW := newTestBufferedWriter(t, &errSyncCloseWriter{writeErr: errors.New("bw-err")}, 16)
	writeBufferedBestEffort(failBW, []byte("boom"), ErrorLevel)

	if f := Error(nil); f.Value != emptyValue {
		t.Fatalf("expected empty string value for Error(nil), got %+v", f)
	}
	if err := TryCloseLoggerDestinations(nil); err != nil {
		t.Fatalf("expected nil error for nil logger close, got %v", err)
	}
	if err := TryCloseLoggerDestinations(NewLogger(io.Discard, InfoLevel, NewTextFormatter(pkgctx.NewSystemContext()))); err != nil {
		t.Fatalf("expected nil error for non-closer logger, got %v", err)
	}

	if isStdout(nil) || isStderr(nil) {
		t.Fatalf("nil writer must not be stdout or stderr")
	}
	if isStdout(valueOnlyWriter{}) || isStderr(valueOnlyWriter{}) {
		t.Fatalf("non-addressable struct writer must not be stdout or stderr")
	}
	if !isStdout(os.Stdout) || !isStderr(os.Stderr) {
		t.Fatalf("expected os.Stdout and os.Stderr detection")
	}

	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	mcpCtx := saveMCPServingContext(t)
	mcpCtx.SetServing(false)
	if got := selectWriterForLogLevel(ErrorLevel, os.Stdout); got != os.Stderr {
		t.Fatalf("expected ErrorLevel on stdout to redirect to stderr")
	}
	mcpCtx.SetServing(true)
	if got := selectWriterForLogLevel(InfoLevel, os.Stdout); got != nil {
		t.Fatalf("expected MCP serving to suppress stdout")
	}
}

func TestRollingWriter_RotationIntervalAndFactoryErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		policy  RollingPolicy
		wantErr bool
		wantDur time.Duration
	}{
		{name: "default empty", policy: RollingPolicy{}, wantDur: 24 * time.Hour},
		{name: "max age days", policy: RollingPolicy{MaxAge: "2d"}, wantDur: 48 * time.Hour},
		{name: "rotate every duration", policy: RollingPolicy{RotateEvery: "30m"}, wantDur: 30 * time.Minute},
		{name: "invalid days zero", policy: RollingPolicy{RotateEvery: "0d"}, wantErr: true},
		{name: "invalid days alpha", policy: RollingPolicy{RotateEvery: "xd"}, wantErr: true},
		{name: "invalid negative duration", policy: RollingPolicy{RotateEvery: "-5m"}, wantErr: true},
		{name: "invalid unparseable", policy: RollingPolicy{RotateEvery: "bad"}, wantErr: true},
	} {
		got, err := rotationInterval(tc.policy)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: wantErr=%v got err=%v", tc.name, tc.wantErr, err)
		}
		if !tc.wantErr && got != tc.wantDur {
			t.Fatalf("%s: expected %v, got %v", tc.name, tc.wantDur, got)
		}
	}

	tmp := t.TempDir()
	factory := NewRollingWriterFactory()
	blocker := filepath.Join(tmp, "file-as-dir")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("setup blocker: %v", err)
	}

	if _, err := factory.CreateWriter(filepath.Join(blocker, "a.log"), RollingPolicy{Strategy: "none"}); err == nil {
		t.Fatalf("expected simple writer error when parent is a file")
	}
	if _, err := factory.CreateWriter(filepath.Join(tmp, "t.log"), RollingPolicy{Strategy: "time", RotateEvery: "bad"}); err == nil {
		t.Fatalf("expected time writer error on invalid interval")
	}
	if _, err := factory.CreateWriter(filepath.Join(tmp, "st.log"), RollingPolicy{Strategy: "size_and_time", RotateEvery: "bad"}); err == nil {
		t.Fatalf("expected size_and_time writer error on invalid interval")
	}
}

func TestRollingWriter_TimeSizeAndSimpleBoundaries(t *testing.T) {
	tmp := t.TempDir()
	factory := NewRollingWriterFactory()

	timeLog := filepath.Join(tmp, "time-rot.log")
	tw, err := factory.CreateWriter(timeLog, RollingPolicy{Strategy: "time", RotateEvery: "1h", MaxFiles: 2})
	if err != nil {
		t.Fatalf("create time writer: %v", err)
	}
	cleanupCloser(t, tw)
	if _, err := tw.Write([]byte("line-1\n")); err != nil {
		t.Fatalf("first time write: %v", err)
	}
	tw.(*timeBasedRollingWriter).openedAt = time.Now().Add(-2 * time.Hour)
	if _, err := tw.Write([]byte("line-2\n")); err != nil {
		t.Fatalf("second time write triggering rotation: %v", err)
	}

	sizeLog := filepath.Join(tmp, "size-rot.log")
	sw, err := NewSizeBasedRollingWriter(sizeLog, SizeBasedRollingConfig{MaxSize: 12, MaxFiles: 1})
	if err != nil {
		t.Fatalf("create size writer: %v", err)
	}
	if _, err := sw.Write([]byte("123456")); err != nil {
		t.Fatalf("initial write: %v", err)
	}
	if err := fileutil.Remove(sizeLog); err != nil {
		t.Fatalf("remove log file: %v", err)
	}
	if _, err := sw.Write([]byte("reopened-payload-exceeds-max-size")); err != nil {
		t.Fatalf("reopen and rotate write: %v", err)
	}
	if _, err := sw.Write([]byte("trigger-cleanup-second-rotation")); err != nil {
		t.Fatalf("second rotation write: %v", err)
	}
	if err := sw.Sync(); err != nil {
		t.Fatalf("sync open writer: %v", err)
	}
	if err := sw.Close(); err != nil {
		t.Fatalf("close size writer: %v", err)
	}
	if err := sw.Sync(); err != nil {
		t.Fatalf("sync closed writer should be nil: %v", err)
	}
	if _, err := sw.Write([]byte("after-close")); err == nil {
		t.Fatalf("expected error writing to closed rolling writer")
	}

	simpleLog := filepath.Join(tmp, "simple.log")
	simpleW, err := factory.CreateWriter(simpleLog, RollingPolicy{Strategy: "none"})
	if err != nil {
		t.Fatalf("create simple writer: %v", err)
	}
	if _, err := simpleW.Write([]byte("ok\n")); err != nil {
		t.Fatalf("simple write: %v", err)
	}
	if err := simpleW.Sync(); err != nil {
		t.Fatalf("simple sync: %v", err)
	}
	if err := simpleW.Close(); err != nil {
		t.Fatalf("simple close: %v", err)
	}
	if err := simpleW.Sync(); err != nil {
		t.Fatalf("simple sync after close: %v", err)
	}
}

func TestRouter_SuppressionFallbackAndNilBoundaries(t *testing.T) {
	var nilRouter *LogRouter
	if got := nilRouter.snapshotDestinations("nil-check"); got != nil {
		t.Fatalf("expected nil snapshot for nil router")
	}

	var nilRL *routerLogger
	nilRL.log(InfoLevel, "ignored", nil)
	if nilRL.WithFields(String("k", "v")) != nil || nilRL.WithContext(context.Background()) != nil || nilRL.WithObjectRef("g", "1") != nil {
		t.Fatalf("expected nil routerLogger helpers to return nil")
	}

	router := NewLogRouter()
	router.GetLogger().Info("no-destinations")

	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "blocker")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("setup blocker: %v", err)
	}
	if err := router.AddFileDestinationWithPolicy("bad", filepath.Join(blocker, "f.log"), InfoLevel, NewJSONFormatter(pkgctx.NewSystemContext()), nil); err == nil {
		t.Fatalf("expected error for invalid file destination path")
	}
	goodPath := filepath.Join(tmp, "router.log")
	if err := router.AddFileDestination("f1", goodPath, InfoLevel, NewJSONFormatter(pkgctx.NewSystemContext())); err != nil {
		t.Fatalf("add file destination: %v", err)
	}
	if err := router.AddFileDestination("f1", goodPath, InfoLevel, NewJSONFormatter(pkgctx.NewSystemContext())); err != nil {
		t.Fatalf("duplicate add file destination should be no-op: %v", err)
	}

	rlNilCtx := &routerLogger{router: router}
	if !rlNilCtx.shouldSuppressStdioDestination(InfoLevel, "stdio_system") ||
		rlNilCtx.shouldSuppressStdioDestination(InfoLevel, "custom_out") ||
		rlNilCtx.shouldSuppressStdioDestination(DebugLevel, "stdio_debug") ||
		!rlNilCtx.shouldSuppressStdioDestination(DebugLevel, "custom_out") {
		t.Fatalf("unexpected nil-context stdio suppression behavior")
	}

	rlHuman := &routerLogger{router: router, loggingCtx: pkgctx.NewHumanLoggingContext()}
	if !rlHuman.shouldSuppressStdioDestination(DebugLevel, "stdout") || rlHuman.shouldSuppressStdioDestination(InfoLevel, "stdout") {
		t.Fatalf("unexpected human-context stdio suppression behavior")
	}

	mcpCtx := saveMCPServingContext(t)
	t.Setenv(zqkenv.MCPAccountID().Name(), "")

	mcpCtx.SetServing(false)
	if got := rlHuman.selectRouterWriter(DebugLevel, os.Stdout); got != os.Stderr {
		t.Fatalf("expected debug stdout with human context to route to stderr")
	}
	mcpCtx.SetServing(true)
	if got := rlHuman.selectRouterWriter(InfoLevel, os.Stdout); got != nil {
		t.Fatalf("expected MCP serving to suppress router writer")
	}
	rlHuman.writeRouterFormatFallback(ErrorLevel, os.Stderr, "suppressed", errors.New("fmt err"))
	mcpCtx.SetServing(false)

	var fallbackBuf bytes.Buffer
	router.AddDestination("fmt_fail", &fallbackBuf, DebugLevel, failingFormatter{err: errors.New("format boom")})
	rlHuman.Info("trigger-fallback")
	if !strings.Contains(fallbackBuf.String(), "format boom") {
		t.Fatalf("expected format fallback output in buffer, got %q", fallbackBuf.String())
	}

	failCloser := &errSyncCloseWriter{closeErr: errors.New("router-close-err")}
	router.destinations["err_closer"] = &destination{name: "err_closer", closer: failCloser}
	if err := router.Close(); err == nil || !strings.Contains(err.Error(), "router-close-err") {
		t.Fatalf("expected router.Close to return closer error, got %v", err)
	}
}
