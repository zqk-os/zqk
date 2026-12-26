package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errCoordinator struct {
	err   error
	count atomic.Int64
}

func (c *errCoordinator) Emit(_ context.Context, _ any) error {
	c.count.Add(1)
	return c.err
}

type failingWriteCloser struct {
	err error
}

func (w failingWriteCloser) Write([]byte) (int, error) { return 0, w.err }
func (w failingWriteCloser) Close() error              { return w.err }

type seqErrReader struct {
	chunks [][]byte
	err    error
	idx    int
}

func (r *seqErrReader) Read(p []byte) (int, error) {
	if r.idx < len(r.chunks) {
		n := copy(p, r.chunks[r.idx])
		r.idx++
		return n, nil
	}
	return 0, r.err
}

func TestMCPServerAdapter_CoordinatorAndMapToStructBoundaries(t *testing.T) {
	srv := NewServer()
	coord := &errCoordinator{err: errors.New("emit boom")}
	adapter := NewMCPServerAdapterWithCoordinator(srv, coord)

	adapter.emitCoordinatorEvent(context.Background(), "ev")
	if coord.count.Load() != 1 {
		t.Fatalf("expected 1 coordinator emit, got %d", coord.count.Load())
	}

	nilCoordAdapter := NewMCPServerAdapter(srv)
	nilCoordAdapter.emitCoordinatorEvent(context.Background(), "ev")
	nilCoordAdapter.emitInitializeEvent(context.Background(), "op", "complete", time.Millisecond, nil)
	nilCoordAdapter.emitToolCallEvent(context.Background(), "op", "t", time.Millisecond, nil)

	exec := NewParallelExecutor()
	exec.Execute(func() error { return errors.New("parallel boom") })
	adapter.waitParallelBatch("unit_test", exec)

	if _, err := mapToStruct[InitializeResult](map[string]any{"bad": make(chan int)}); err == nil {
		t.Fatal("expected marshal error in mapToStruct")
	}
	if _, err := mapToStruct[InitializeResult](map[string]any{"protocolVersion": 12345}); err == nil {
		t.Fatal("expected unmarshal type mismatch error in mapToStruct")
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := adapter.SendLogMessage(canceledCtx, LogLevelInfo, "msg", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if err := adapter.NotifyCancelled(context.Background(), &CancelledParams{RequestID: "1"}); err != nil {
		t.Fatalf("NotifyCancelled: %v", err)
	}
	if err := adapter.SendEvent(context.Background(), &Event{Type: EventTypeToolStarted}); err != nil {
		t.Fatalf("SendEvent: %v", err)
	}
}

func TestMCPServerAdapter_CallAndBatchBoundaries(t *testing.T) {
	srv := NewServer()
	coord := &errCoordinator{err: errors.New("coord fail")}
	adapter := NewMCPServerAdapterWithCoordinator(srv, coord)
	srv.RegisterTool("ok_tool", "ok", map[string]any{"type": "object"}, func(_ context.Context, _ map[string]any) (any, error) {
		return "ok", nil
	})
	srv.RegisterTool("err_tool", "err", map[string]any{"type": "object"}, func(_ context.Context, _ map[string]any) (any, error) {
		return nil, errors.New("tool boom")
	})

	// Unmarshalable arguments hit json.Marshal error in CallTool.
	if _, err := adapter.CallTool(context.Background(), &ToolCallParams{
		Name:      "ok_tool",
		Arguments: map[string]any{"bad": make(chan int)},
	}); err == nil {
		t.Fatal("expected marshal error on CallTool")
	}

	// Non-existent tool triggers error path + coordinator error event.
	if _, err := adapter.CallTool(context.Background(), &ToolCallParams{Name: "missing_tool"}); err == nil {
		t.Fatal("expected error for missing_tool")
	}

	// CallToolsBatch with coordinator set exercises telemetry cleanup fanout + error counting.
	batchCh := adapter.CallToolsBatch(context.Background(), []*ToolCallParams{
		{Name: "ok_tool", Arguments: map[string]any{}},
		{Name: "err_tool", Arguments: map[string]any{}},
	})
	var gotBatch int
	for range batchCh {
		gotBatch++
	}
	if gotBatch != 2 {
		t.Fatalf("expected 2 batch results, got %d", gotBatch)
	}

	// GetResourcesBatch exercises error path for missing resource.
	resCh := adapter.GetResourcesBatch(context.Background(), []*ResourceGetParams{
		{URI: "zqk://does-not-exist"},
	})
	var gotRes int
	for range resCh {
		gotRes++
	}
	if gotRes != 1 {
		t.Fatalf("expected 1 resource batch result, got %d", gotRes)
	}

	// ListResources with non-nil params and GetPrompt missing prompt.
	if _, err := adapter.ListResources(context.Background(), &ResourcesListParams{}); err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	if _, err := adapter.GetPrompt(context.Background(), &PromptGetParams{Name: "no-such-prompt"}); err == nil {
		t.Fatal("expected missing prompt error")
	}
}

func TestClientMetricsStore_LoadAndSaveErrorBoundaries(t *testing.T) {
	var nilStore *ClientMetricsStore
	ev, seq := nilStore.GetClientMetricsStats()
	if ev != 0 || seq != 0 {
		t.Fatalf("expected zero stats on nil store, got %d %d", ev, seq)
	}
	if cloneClientSequenceMetrics(nil) != nil {
		t.Fatal("expected nil clone for nil metrics")
	}

	dir := t.TempDir()
	// ENOTDIR stat error in Load.
	parentFile := filepath.Join(dir, "not-a-dir")
	if err := fileutil.WriteStandardFile(parentFile, []byte("x")); err != nil {
		t.Fatalf("write parent file: %v", err)
	}
	badStatPath := filepath.Join(parentFile, "metrics.json")
	if _, err := NewClientMetricsStore(badStatPath, context.Background()); err == nil {
		t.Fatal("expected Load stat error for ENOTDIR path")
	}

	// Directory path hits ReadFile error in Load.
	dirPath := filepath.Join(dir, "as-dir.json")
	if err := fileutil.EnsureDir(dirPath); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := NewClientMetricsStore(dirPath, context.Background()); err == nil {
		t.Fatal("expected Load ReadFile error for directory")
	}

	// Empty file resets metrics cleanly.
	emptyPath := filepath.Join(dir, "empty.json")
	if err := fileutil.WriteStandardFile(emptyPath, nil); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	if _, err := NewClientMetricsStore(emptyPath, context.Background()); err != nil {
		t.Fatalf("expected empty file load success, got %v", err)
	}

	// Corrupt JSON returns unmarshal error.
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := fileutil.WriteStandardFile(corruptPath, []byte("{bad")); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if _, err := NewClientMetricsStore(corruptPath, context.Background()); err == nil {
		t.Fatal("expected corrupt JSON error")
	}

	// Null metrics map initializes empty map cleanly.
	nullPath := filepath.Join(dir, "null.json")
	if err := fileutil.WriteStandardFile(nullPath, []byte(`{"metrics":null}`)); err != nil {
		t.Fatalf("write null: %v", err)
	}
	st, err := NewClientMetricsStore(nullPath, context.Background())
	if err != nil {
		t.Fatalf("null metrics load: %v", err)
	}
	// Overflow saveQueue (>100) hits non-blocking default branch.
	for range 105 {
		_ = st.Save()
	}
}

func TestClientMetricsStore_SaveAndCompressErrorBoundaries(t *testing.T) {
	dir := t.TempDir()
	metricsPath := filepath.Join(dir, "metrics.json")
	st, err := NewClientMetricsStore(metricsPath, context.Background())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	// Unmarshalable event fields hit json.MarshalIndent error in saveMetrics.
	badMetrics := map[string]*ClientSequenceMetrics{
		"s1": {
			SequenceID: "s1",
			Events:     []ClientSequenceEvent{{Fields: map[string]any{"bad": make(chan int)}}},
		},
	}
	if err := st.saveMetrics(badMetrics); err == nil {
		t.Fatal("expected marshal error in saveMetrics")
	}

	// EnsureDir error when parent dir is a regular file.
	blocker := filepath.Join(dir, "file-parent")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	stBadDir := &ClientMetricsStore{filePath: filepath.Join(blocker, "m.json"), metrics: map[string]*ClientSequenceMetrics{}}
	if err := stBadDir.saveMetrics(stBadDir.metrics); err == nil {
		t.Fatal("expected EnsureDir error in saveMetrics")
	}

	// WriteSecureFile error when tmpPath is a directory.
	tmpDirPath := filepath.Join(dir, "tmp-fail.json")
	if err := fileutil.EnsureDir(tmpDirPath + ".tmp"); err != nil {
		t.Fatalf("mkdir tmp: %v", err)
	}
	stTmpFail := &ClientMetricsStore{filePath: tmpDirPath, metrics: map[string]*ClientSequenceMetrics{}}
	if err := stTmpFail.saveMetrics(stTmpFail.metrics); err == nil {
		t.Fatal("expected WriteSecureFile error when .tmp is dir")
	}

	// Rename error when target filePath is a non-empty directory.
	renDirPath := filepath.Join(dir, "rename-fail.json")
	if err := fileutil.EnsureDir(filepath.Join(renDirPath, "child")); err != nil {
		t.Fatalf("mkdir rename dir: %v", err)
	}
	stRenFail := &ClientMetricsStore{filePath: renDirPath, metrics: map[string]*ClientSequenceMetrics{}, saveQueue: make(chan struct{}, 2)}
	if err := stRenFail.saveMetrics(stRenFail.metrics); err == nil {
		t.Fatal("expected Rename error when target is non-empty dir")
	}

	// runSaveWorker handles ctx.Done when saveNow returns an error.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	stRenFail.runSaveWorker(canceledCtx)
}

func TestClientMetricsStore_EventsAnomaliesAndArchiveBoundaries(t *testing.T) {
	dir := t.TempDir()
	metricsPath := filepath.Join(dir, "metrics.json")
	st, err := NewClientMetricsStore(metricsPath, context.Background())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	// Empty clientID buffers events; UpdateClientID with empty ID is a no-op.
	if err := st.UpdateClientID("seq-1", ""); err != nil {
		t.Fatalf("empty UpdateClientID: %v", err)
	}
	if err := st.RecordEvent("seq-1", "", "tools_list", map[string]any{"tools_count": float64(5)}); err != nil {
		t.Fatalf("buffer event: %v", err)
	}
	// Record with clientID flushes buffered event + records initialize with float64 tools_count.
	if err := st.RecordEvent("seq-1", "client-a", "initialize", map[string]any{"tools_count": float64(7)}); err != nil {
		t.Fatalf("flush event: %v", err)
	}
	// Long gap anomaly (>5m) + duplicate gap check on same event type.
	oldTime := time.Now().Add(-2 * time.Hour)
	st.mu.Lock()
	_ = st.recordEventWithClientID("seq-gap", "client-a", "connect", nil, oldTime)
	_ = st.recordEventWithClientID("seq-gap", "client-a", "ping", nil, oldTime.Add(10*time.Minute))
	_ = st.recordEventWithClientID("seq-gap", "client-a", "ping", nil, oldTime.Add(20*time.Minute))
	// Existing sequence with empty clientID gets updated by UpdateClientID.
	st.metrics["seq-empty-cid"] = &ClientSequenceMetrics{
		SequenceID: "seq-empty-cid",
		FirstEvent: oldTime,
		LastEvent:  oldTime,
		Events:     []ClientSequenceEvent{{EventType: "connect", Timestamp: oldTime}},
		EventTypes: map[string]int{"connect": 1},
	}
	st.mu.Unlock()
	if err := st.UpdateClientID("seq-empty-cid", "client-b"); err != nil {
		t.Fatalf("UpdateClientID existing empty: %v", err)
	}

	// Archive error when archived dir is a file.
	archFile := filepath.Join(dir, "archived")
	if err := fileutil.WriteStandardFile(archFile, []byte("blocker")); err != nil {
		t.Fatalf("write arch blocker: %v", err)
	}
	if err := st.CompressMetrics(time.Minute); err == nil {
		t.Fatal("expected CompressMetrics EnsureDir error")
	}
	if err := fileutil.Remove(archFile); err != nil {
		t.Fatalf("remove blocker: %v", err)
	}

	// archiveMonthlySequences marshal/write/rename errors.
	archDir := filepath.Join(dir, "arch-err")
	if err := fileutil.EnsureDir(archDir); err != nil {
		t.Fatalf("mkdir archDir: %v", err)
	}
	if err := archiveMonthlySequences(archDir, "2026-01", map[string]*ClientSequenceMetrics{
		"bad": {Events: []ClientSequenceEvent{{Fields: map[string]any{"c": make(chan int)}}}},
	}); err == nil {
		t.Fatal("expected archiveMonthlySequences marshal error")
	}
	if err := fileutil.EnsureDir(filepath.Join(archDir, "client-metrics-2026-02.json.tmp")); err != nil {
		t.Fatalf("mkdir tmp: %v", err)
	}
	if err := archiveMonthlySequences(archDir, "2026-02", map[string]*ClientSequenceMetrics{"ok": {SequenceID: "ok"}}); err == nil {
		t.Fatal("expected archiveMonthlySequences write error")
	}
	if err := fileutil.EnsureDir(filepath.Join(archDir, "client-metrics-2026-03.json", "sub")); err != nil {
		t.Fatalf("mkdir rename dir: %v", err)
	}
	if err := archiveMonthlySequences(archDir, "2026-03", map[string]*ClientSequenceMetrics{"ok": {SequenceID: "ok"}}); err == nil {
		t.Fatal("expected archiveMonthlySequences rename error")
	}
}

func TestUtilsCommandOutputAndTransport_BoundaryPaths(t *testing.T) {
	srv := NewServer()
	cfg := &ServerConfig{}
	cfg.MCPServer.CLI.PositionalArgumentNames = []string{"custom_pos", "ids"}
	srv.SetConfig(cfg)

	pos := ExtractPositionalArguments(map[string]any{
		"_internal":  "skip",
		"custom_pos": "val1",
		"ids":        []any{"id1", "", 42, "id2"},
		"flag_a":     "v",
	}, srv)
	if len(pos) != 3 {
		t.Fatalf("expected 3 positional args, got %v", pos)
	}

	flags := ExtractFlags(map[string]any{
		"_command_path": "object list",
		"meta":          map[string]any{"k": "v"},
		"unmarshalable": map[string]any{"ch": make(chan int)},
	}, srv)
	joined := strings.Join(flags, " ")
	if !strings.Contains(joined, "--meta") || !strings.Contains(joined, "--unmarshalable") {
		t.Fatalf("expected map flags, got %v", flags)
	}

	if got := ExtractFirstCompleteJSONObject("   "); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
	if got := ExtractFirstCompleteJSONObject("not-json"); got != "not-json" {
		t.Fatalf("expected raw passthrough, got %q", got)
	}
	debugJSON := `{"event":"debug","level":"debug","msg":"hi"}`
	if got := ExtractFirstCompleteJSONObject(debugJSON); got != debugJSON {
		t.Fatalf("expected debug passthrough, got %q", got)
	}
	if got := FilterDebugLogObjectsFromOutput("  "); got != "" {
		t.Fatalf("expected empty filter, got %q", got)
	}
	if got := FilterDebugLogObjectsFromOutput(`{"event":"info","level":"info"}`); got == "" {
		t.Fatal("expected original output when only info/info log present")
	}
	if IsValidNonDebugJSON("not-json") {
		t.Fatal("expected false for invalid JSON")
	}

	tr := NewDefaultTransport()
	if err := tr.WriteMessage(nil, []byte(`{}`), nil); err == nil {
		t.Fatal("expected nil writer error")
	}
	var okBuf bytes.Buffer
	if err := tr.WriteMessage(bufio.NewWriter(&okBuf), []byte(`{"ok":true}`), nil); err != nil {
		t.Fatalf("default format WriteMessage: %v", err)
	}
	if err := tr.WriteMessage(bufio.NewWriterSize(failingWriteCloser{err: errors.New("write boom")}, 4), []byte(`{"payload":"exceeds-buffer"}`), &MessageFormat{IsRawJSON: true}); err == nil {
		t.Fatal("expected writeAll error on failing writer")
	}
	if _, _, err := tr.ReadMessage(bufio.NewReader(&seqErrReader{chunks: [][]byte{[]byte(" ")}, err: errors.New("peek boom")})); err == nil {
		t.Fatal("expected read error after whitespace")
	}
	if _, _, err := tr.ReadMessage(bufio.NewReader(&seqErrReader{chunks: [][]byte{[]byte("{"), []byte("")}, err: errors.New("mid-line boom")})); err == nil {
		t.Fatal("expected mid-line read error")
	}
	if _, err := readContentLengthMessage(bufio.NewReader(&seqErrReader{err: errors.New("hdr boom")})); err == nil {
		t.Fatal("expected header read error")
	}
	if _, err := readContentLengthMessage(bufio.NewReader(strings.NewReader("Content-Length: 2\r\n"))); err == nil {
		t.Fatal("expected EOF error before header terminator")
	}
	if _, err := readContentLengthMessage(bufio.NewReader(strings.NewReader("\n"))); err == nil && !errors.Is(err, io.EOF) {
		t.Fatal("expected missing Content-Length error")
	}
}
