package observer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func parseObserverSourceFile(t *testing.T, filename string) *ast.File {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok, "runtime.Caller failed")
	path := filepath.Join(filepath.Dir(thisFile), filename)
	src, err := fileutil.ReadFile(path)
	require.NoError(t, err)
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	require.NoError(t, err)
	return file
}

func findStructType(file *ast.File, name string) *ast.StructType {
	for _, decl := range file.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.TYPE {
			continue
		}
		for _, spec := range genDecl.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name.Name != name {
				continue
			}
			if st, ok := ts.Type.(*ast.StructType); ok {
				return st
			}
		}
	}
	return nil
}

func TestStreamSchema_StaticFloor_EmbeddedCommonAndPathDelegation(t *testing.T) {
	t.Parallel()

	schemaFile := parseObserverSourceFile(t, "stream_schema.go")
	teeFile := parseObserverSourceFile(t, "stream_tee.go")
	interpFile := parseObserverSourceFile(t, "stream_interpreter.go")

	// 1. StreamEventCommon must define all 8 canonical shared fields in stream_schema.go.
	commonStruct := findStructType(schemaFile, "StreamEventCommon")
	require.NotNil(t, commonStruct, "StreamEventCommon must be declared in stream_schema.go")

	expectedSharedFields := map[string]string{
		"Hook":        "`json:\"hook,omitempty\"`",
		"Vendor":      "`json:\"vendor,omitempty\"`",
		"ToolName":    "`json:\"tool_name,omitempty\"`",
		"Decision":    "`json:\"decision,omitempty\"`",
		"Reason":      "`json:\"reason,omitempty\"`",
		"CommandLine": "`json:\"command_line,omitempty\"`",
		"TargetPath":  "`json:\"target_path,omitempty\"`",
		"Metadata":    "`json:\"metadata,omitempty\"`",
	}
	actualShared := make(map[string]string, len(commonStruct.Fields.List))
	for _, f := range commonStruct.Fields.List {
		require.Len(t, f.Names, 1)
		require.NotNil(t, f.Tag)
		actualShared[f.Names[0].Name] = f.Tag.Value
	}
	assert.Equal(t, expectedSharedFields, actualShared)

	// 2. Both StreamEvent and StreamEventRecord must embed StreamEventCommon and not redeclare shared fields.
	for _, tc := range []struct {
		name string
		file *ast.File
	}{
		{name: "StreamEvent", file: teeFile},
		{name: "StreamEventRecord", file: interpFile},
	} {
		st := findStructType(tc.file, tc.name)
		require.NotNil(t, st, "%s must be declared", tc.name)

		embeddedCommon := false
		for _, field := range st.Fields.List {
			if len(field.Names) == 0 {
				if ident, ok := field.Type.(*ast.Ident); ok && ident.Name == "StreamEventCommon" {
					embeddedCommon = true
				}
				continue
			}
			for _, ident := range field.Names {
				_, duplicated := expectedSharedFields[ident.Name]
				assert.False(t, duplicated, "%s must not duplicate shared field %s", tc.name, ident.Name)
			}
		}
		assert.True(t, embeddedCommon, "%s must embed StreamEventCommon", tc.name)
	}

	// 3. Dead duplicate path constants must be removed from stream_interpreter.go.
	for _, decl := range interpFile.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.CONST {
			continue
		}
		for _, spec := range genDecl.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, name := range vs.Names {
				assert.NotEqual(t, "streamObserverSubdir", name.Name)
				assert.NotEqual(t, "streamObserverEventsFile", name.Name)
			}
		}
	}

	// 4. StreamObserverEventsPath must remain exported and delegate to paths.ObserverStreamEventsPath.
	delegatesToPaths := false
	for _, decl := range interpFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "StreamObserverEventsPath" || fn.Body == nil {
			continue
		}
		require.Len(t, fn.Body.List, 1)
		ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
		require.True(t, ok)
		require.Len(t, ret.Results, 1)
		call, ok := ret.Results[0].(*ast.CallExpr)
		require.True(t, ok)
		sel, ok := call.Fun.(*ast.SelectorExpr)
		require.True(t, ok)
		pkgIdent, ok := sel.X.(*ast.Ident)
		require.True(t, ok)
		if pkgIdent.Name == "paths" && sel.Sel.Name == "ObserverStreamEventsPath" {
			delegatesToPaths = true
		}
	}
	assert.True(t, delegatesToPaths, "StreamObserverEventsPath must delegate directly to paths.ObserverStreamEventsPath")

	root := t.TempDir()
	assert.Equal(t, paths.ObserverStreamEventsPath(root), StreamObserverEventsPath(root))
}

func TestStreamSchema_OperationalDynamic_JSONRoundTripAndToRecordParity(t *testing.T) {
	t.Parallel()

	nonUTC := time.FixedZone("UTC+2", 2*3600)
	ts := time.Date(2026, 12, 22, 8, 15, 30, 123456789, nonUTC)

	ev := StreamEvent{
		Seq:       42,
		Timestamp: ts,
		StreamEventCommon: StreamEventCommon{
			Hook:        StreamHookPreCommand,
			Vendor:      "antigravity",
			ToolName:    "run_command",
			Decision:    "deny",
			Reason:      "lifecycle precondition guard rejected transition",
			CommandLine: "zqk object promote BLI-42",
			TargetPath:  "pkg/observer/stream_schema.go",
			Metadata: map[string]any{
				"agent": "observer-craftsman",
				"nested": map[string]any{
					"attempt": float64(2),
				},
				"tags": []any{"schema", "f-arch-009"},
			},
		},
		SessionID:   "sess-42",
		Cwd:         "/workspace",
		ProjectRoot: "/workspace",
		DurationMs:  17,
	}

	raw, err := json.Marshal(ev)
	require.NoError(t, err)

	// Wire format must stay flat (no nested StreamEventCommon wrapper).
	var wire map[string]any
	require.NoError(t, json.Unmarshal(raw, &wire))
	assert.NotContains(t, wire, "StreamEventCommon")
	assert.Equal(t, float64(42), wire["seq"])
	assert.Equal(t, StreamHookPreCommand, wire["hook"])
	assert.Equal(t, "antigravity", wire["vendor"])
	assert.Equal(t, "run_command", wire["tool_name"])
	assert.Equal(t, "deny", wire["decision"])
	assert.Equal(t, "lifecycle precondition guard rejected transition", wire["reason"])
	assert.Equal(t, "zqk object promote BLI-42", wire["command_line"])
	assert.Equal(t, "pkg/observer/stream_schema.go", wire["target_path"])
	assert.Equal(t, "sess-42", wire["session_id"])

	// Decoding producer JSON into consumer StreamEventRecord must match ev.ToRecord() exactly.
	var decoded StreamEventRecord
	require.NoError(t, json.Unmarshal(raw, &decoded))

	converted := ev.ToRecord()
	assert.Equal(t, decoded.Seq, converted.Seq)
	assert.Equal(t, ts.UTC().Format(time.RFC3339Nano), converted.Timestamp)
	assert.Equal(t, decoded.StreamEventCommon, converted.StreamEventCommon)

	// Re-encoding decoded timestamp parsed back matches the exact instant.
	parsedDecodedTS, err := time.Parse(time.RFC3339Nano, decoded.Timestamp)
	require.NoError(t, err)
	parsedConvertedTS, err := time.Parse(time.RFC3339Nano, converted.Timestamp)
	require.NoError(t, err)
	assert.True(t, parsedDecodedTS.Equal(parsedConvertedTS))

	// Mutating source metadata must not mutate the converted record.
	ev.Metadata["agent"] = "mutated"
	ev.Metadata["nested"].(map[string]any)["attempt"] = float64(99)
	ev.Metadata["tags"].([]any)[0] = "mutated"
	assert.Equal(t, "observer-craftsman", converted.Metadata["agent"])
	assert.Equal(t, float64(2), converted.Metadata["nested"].(map[string]any)["attempt"])
	assert.Equal(t, "schema", converted.Metadata["tags"].([]any)[0])

	// Zero timestamp converts cleanly to empty string.
	zeroRec := (StreamEvent{Seq: 7}).ToRecord()
	assert.Equal(t, int64(7), zeroRec.Seq)
	assert.Empty(t, zeroRec.Timestamp)
}

func TestStreamSchema_OperationalDynamic_LiveTeeWriteAndInterpreterReplayUnderRace(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	tee := NewStreamTee(StreamTeeConfig{
		ProjectRoot: root,
		Enabled:     true,
		BufferSize:  64,
		MaxEvents:   200,
	})

	// Concurrently write stream events from multiple goroutines while running interpreter passes.
	var wg sync.WaitGroup
	for w := 0; w < 3; w++ {
		workerID := w
		goroutinelabels.NewGoroutine("stream-schema-race-writer", "concurrent observer stream schema write test").
			AsControlPlane().
			WithWaitGroup(&wg).
			StartSimple(func() {
				for i := 0; i < 6; i++ {
					tee.Tee(StreamEvent{
						StreamEventCommon: StreamEventCommon{
							Hook:        StreamHookPreCommand,
							Vendor:      "antigravity",
							ToolName:    "run_command",
							Decision:    "allow",
							CommandLine: fmt.Sprintf("zqk object promote BLI-10%d", workerID),
							TargetPath:  fmt.Sprintf("pkg/observer/file_%d_%d.go", workerID, i),
							Metadata: map[string]any{
								"worker": workerID,
								"iter":   i,
							},
						},
						SessionID: fmt.Sprintf("sess-%d", workerID),
					})
				}
			})
	}

	// Concurrent interpreter pass while writers are active to validate race-free locking.
	goroutinelabels.NewGoroutine("stream-schema-race-reader", "concurrent observer stream interpreter replay test").
		AsControlPlane().
		WithWaitGroup(&wg).
		StartSimple(func() {
			for i := 0; i < 3; i++ {
				_, _ = InterpretStream(context.Background(), root, StreamInterpreterOptions{
					MaxEventsPerRun: 50,
				})
			}
		})

	wg.Wait()
	flushCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, tee.Flush(flushCtx))
	require.NoError(t, tee.Close())

	// Final replay catches all remaining persisted events with zero loss.
	res, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{
		MaxEventsPerRun: 200,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(18), res.Cursor.TotalProcessed)
	assert.Equal(t, int64(18), res.Cursor.LastSeq)

	// Verify every persisted JSONL line decodes losslessly into both StreamEvent and StreamEventRecord.
	raw, err := fileutil.ReadFile(StreamObserverEventsPath(root))
	require.NoError(t, err)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	count := 0
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var producer StreamEvent
		var consumer StreamEventRecord
		require.NoError(t, json.Unmarshal(line, &producer))
		require.NoError(t, json.Unmarshal(line, &consumer))
		assert.Equal(t, producer.ToRecord().StreamEventCommon, consumer.StreamEventCommon)
		assert.Equal(t, StreamHookPreCommand, consumer.Hook)
		assert.Equal(t, "antigravity", consumer.Vendor)
		assert.Equal(t, "run_command", consumer.ToolName)
		assert.NotEmpty(t, consumer.CommandLine)
		assert.NotEmpty(t, consumer.TargetPath)
		assert.NotNil(t, consumer.Metadata)
		count++
	}
	require.NoError(t, scanner.Err())
	assert.Equal(t, 18, count)
	require.NotEmpty(t, res.ActiveRecommendations)
	assert.Equal(t, PatternBarePromoteLoop, res.ActiveRecommendations[0].PatternID)
}

func TestStreamSchema_NegativeBoundary_LegacyAliasesMalformedLinesPrunedCursorAndMaxUint64Seq(t *testing.T) {
	t.Parallel()

	t.Run("overflow-safe ToRecord on max uint64 seq", func(t *testing.T) {
		t.Parallel()

		maxU64 := StreamEvent{
			Seq: math.MaxUint64,
			StreamEventCommon: StreamEventCommon{
				Hook:   StreamHookPreCommand,
				Vendor: "generic",
			},
		}.ToRecord()
		assert.Equal(t, int64(math.MaxInt64), maxU64.Seq)
		assert.Positive(t, maxU64.Seq)

		justAbove := StreamEvent{
			Seq: uint64(math.MaxInt64) + 1,
		}.ToRecord()
		assert.Equal(t, int64(math.MaxInt64), justAbove.Seq)

		atBoundary := StreamEvent{
			Seq: math.MaxInt64,
		}.ToRecord()
		assert.Equal(t, int64(math.MaxInt64), atBoundary.Seq)
	})

	t.Run("legacy JSONL aliases and malformed lines skipped safely", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		eventsPath := StreamObserverEventsPath(root)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(eventsPath)))

		lines := strings.Join([]string{
			`{"broken_json":`,
			`not-json-at-all`,
			``,
			// Legacy alias-only schema (hook_phase, command, args, error, status, exit_code, object_id, target_id).
			`{"seq":1,"timestamp":"2026-12-22T01:00:00Z","vendor":"claude_code","hook_phase":"pre_command","command":"zqk object promote","args":"BLI-501","status":"error","exit_code":1,"error":"lifecycle guard rejected","object_id":"BLI-501","target_id":"BLI-501"}`,
			`{"seq":2,"timestamp":"2026-12-22T01:00:01Z","vendor":"claude_code","hook_phase":"pre_command","command":"zqk object promote","args":"BLI-501","status":"error","exit_code":1,"error":"precondition failed","object_id":"BLI-501","target_id":"BLI-501"}`,
			// Malformed JSON between valid records.
			`{"seq":bad}`,
			// Modern unified schema fields emitted by StreamTee.
			`{"seq":3,"timestamp":"2026-12-22T01:00:02Z","vendor":"antigravity","hook":"pre_command","tool_name":"run_command","command_line":"zqk test run TST-9","decision":"deny","reason":"command timed out"}`,
			`{"seq":4,"timestamp":"2026-12-22T01:00:03Z","vendor":"antigravity","hook":"pre_command","tool_name":"run_command","command_line":"zqk test run TST-9","decision":"deny","reason":"deadline exceeded"}`,
		}, "\n") + "\n"
		require.NoError(t, fileutil.WriteFile(eventsPath, []byte(lines), paths.FilePerm600))

		res, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{})
		require.NoError(t, err)
		assert.Equal(t, 4, res.EventsScanned)
		assert.Equal(t, int64(4), res.Cursor.LastSeq)

		patterns := make(map[string]StreamRecommendation, len(res.ActiveRecommendations))
		for _, rec := range res.ActiveRecommendations {
			patterns[rec.PatternID] = rec
		}
		assert.Contains(t, patterns, PatternBarePromoteLoop)
		assert.Contains(t, patterns, PatternLifecycleGuardBlindLoop)
		assert.Contains(t, patterns, PatternRepeatedTimeoutRetry)
		assert.Equal(t, "BLI-501", patterns[PatternBarePromoteLoop].TargetID)
	})

	t.Run("pruned cursor offset restarts cleanly after tee compaction", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		baseTime := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
		tee := NewStreamTee(StreamTeeConfig{
			ProjectRoot: root,
			Enabled:     true,
			BufferSize:  32,
			MaxEvents:   4,
			MaxAge:      time.Hour,
			Now:         func() time.Time { return baseTime },
		})

		// Write 3 events and advance interpreter cursor.
		for i := 1; i <= 3; i++ {
			require.True(t, tee.Tee(StreamEvent{
				Timestamp: baseTime.Add(time.Duration(i) * time.Second),
				StreamEventCommon: StreamEventCommon{
					Hook:        StreamHookPreCommand,
					CommandLine: fmt.Sprintf("zqk object get BLI-%d", i),
					Decision:    "allow",
				},
			}))
		}
		flushCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		require.NoError(t, tee.Flush(flushCtx))

		pass1, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{})
		require.NoError(t, err)
		assert.Equal(t, 3, pass1.EventsScanned)
		assert.Equal(t, int64(3), pass1.Cursor.LastSeq)
		assert.Positive(t, pass1.Cursor.LastOffset)

		// Write 5 more events to exceed MaxEvents (4) + 20% slack, triggering pruneEventsFile compaction.
		for i := 4; i <= 8; i++ {
			require.True(t, tee.Tee(StreamEvent{
				Timestamp: baseTime.Add(time.Duration(i) * time.Second),
				StreamEventCommon: StreamEventCommon{
					Hook:        StreamHookPreCommand,
					CommandLine: "zqk object promote BLI-88",
					Decision:    "allow",
				},
			}))
		}
		require.NoError(t, tee.Flush(flushCtx))
		require.NoError(t, tee.Close())
		assert.Positive(t, tee.Snapshot().PrunedEvents, "compaction should have pruned older events")

		// Interpreter must detect stale/compacted offset, restart cleanly, skip already-seen seqs,
		// and scan every retained post-compaction event.
		pass2, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{})
		require.NoError(t, err)
		assert.Equal(t, int64(8), pass2.Cursor.LastSeq)
		assert.Equal(t, 4, pass2.EventsScanned, "all 4 retained post-compaction events (seqs 5..8) should be scanned")
		require.Len(t, pass2.ActiveRecommendations, 1)
		assert.Equal(t, PatternBarePromoteLoop, pass2.ActiveRecommendations[0].PatternID)
	})
}
