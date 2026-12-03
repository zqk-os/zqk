package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// assertSingleJSONObjectPerLine verifies that every non-empty line in rawOut
// contains strictly ONE valid JSON object with zero trailing bytes
// (json.NewDecoder reads one value and immediately hits io.EOF on that line).
func assertSingleJSONObjectPerLine(t *testing.T, rawOut string, expectedLines int) []map[string]any {
	t.Helper()

	if !strings.HasSuffix(rawOut, "\n") && len(rawOut) > 0 {
		t.Fatalf("stdout output missing trailing newline: %q", rawOut)
	}

	rawLines := strings.Split(strings.TrimSuffix(rawOut, "\n"), "\n")
	if len(rawLines) != expectedLines {
		t.Fatalf("expected %d JSON-RPC lines, got %d; raw output:\n%s", expectedLines, len(rawLines), rawOut)
	}

	parsed := make([]map[string]any, 0, len(rawLines))
	for i, line := range rawLines {
		if line == "" {
			t.Fatalf("line %d is empty; raw output:\n%s", i, rawOut)
		}

		dec := json.NewDecoder(strings.NewReader(line))
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			t.Fatalf("line %d is not valid JSON (%v): %q", i, err, line)
		}
		if obj == nil {
			t.Fatalf("line %d decoded to nil JSON object: %q", i, line)
		}

		var trailing any
		if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
			t.Fatalf("line %d has trailing data after first JSON object (second value=%v, err=%v): %q", i, trailing, err, line)
		}
		if rem, _ := io.ReadAll(dec.Buffered()); len(bytes.TrimSpace(rem)) > 0 {
			t.Fatalf("line %d has unconsumed trailing bytes %q: %q", i, string(rem), line)
		}

		parsed = append(parsed, obj)
	}
	return parsed
}

// TestDefaultTransport_ConcurrentWriteMessageAtomicFraming verifies that
// concurrent DefaultTransport.WriteMessage calls on a shared *bufio.Writer
// never interleave bytes, never produce two JSON values on one line, and
// strip any trailing CR/LF before appending a single '\n'.
func TestDefaultTransport_ConcurrentWriteMessageAtomicFraming(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		prev := runtime.GOMAXPROCS(2)
		defer runtime.GOMAXPROCS(prev)
	}

	const (
		goroutines     = 16
		msgsPerRoutine = 100
		totalMessages  = goroutines * msgsPerRoutine
	)

	transport := NewDefaultTransport()
	var buf bytes.Buffer
	writer := bufio.NewWriterSize(&buf, 256) // small buffer to force frequent flushes

	var wg sync.WaitGroup
	var errCount atomic.Int64
	var firstErr atomic.Value

	for g := 0; g < goroutines; g++ {
		workerID := g
		goroutinelabels.NewGoroutine("test.mcp.concurrent_write_message", "concurrent atomic WriteMessage framing test").
			WithWaitGroup(&wg).
			StartSimple(func() {
				for m := 0; m < msgsPerRoutine; m++ {
					payload := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"worker":%d,"seq":%d,"pad":"%s"}}`,
						workerID*msgsPerRoutine+m, workerID, m, strings.Repeat("x", 64))
					if m%3 == 0 {
						payload += "\n"
					} else if m%5 == 0 {
						payload += "\r\n"
					}
					if err := transport.WriteMessage(writer, []byte(payload), &MessageFormat{IsRawJSON: true}); err != nil {
						if errCount.Add(1) == 1 {
							firstErr.Store(err)
						}
						return
					}
				}
			})
	}
	wg.Wait()

	if n := errCount.Load(); n > 0 {
		t.Fatalf("WriteMessage returned %d errors; first: %v", n, firstErr.Load())
	}

	objs := assertSingleJSONObjectPerLine(t, buf.String(), totalMessages)
	seen := make(map[int]bool, totalMessages)
	for i, obj := range objs {
		idFloat, ok := obj["id"].(float64)
		if !ok {
			t.Fatalf("line %d missing numeric id: %v", i, obj)
		}
		seen[int(idFloat)] = true
	}
	if len(seen) != totalMessages {
		t.Fatalf("expected %d unique message IDs, got %d", totalMessages, len(seen))
	}
}

// TestStdioPipelinedHandshakeFramingStress500 reproduces GitHub issue #1376:
// 500 pipelined initialize -> notifications/initialized -> tools/list handshakes
// over stdio newline-delimited JSON-RPC under -race with GOMAXPROCS > 1.
// Every stdout line must be a single valid JSON object (one Decode -> io.EOF)
// in strict FIFO order (id=1 then id=2).
func TestStdioPipelinedHandshakeFramingStress500(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		prev := runtime.GOMAXPROCS(2)
		defer runtime.GOMAXPROCS(prev)
	}

	const (
		totalHandshakes = 500
		workerCount     = 16
	)

	pipelinedInput := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"IDE","version":"1.0.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
	}, "\n") + "\n"

	jobs := make(chan int, totalHandshakes)
	for i := 0; i < totalHandshakes; i++ {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	var failCount atomic.Int64
	var firstFailure atomic.Value

	recordFail := func(iter int, msg string) {
		if failCount.Add(1) == 1 {
			firstFailure.Store(fmt.Sprintf("iteration %d: %s", iter, msg))
		}
	}

	for w := 0; w < workerCount; w++ {
		goroutinelabels.NewGoroutine("test.mcp.stdio_handshake_stress", "pipelined stdio handshake stress worker").
			WithWaitGroup(&wg).
			StartSimple(func() {
				for iter := range jobs {
					server := NewServer()
					server.SetTraceWriter(io.Discard)
					RegisterEchoTool(server)

					var out bytes.Buffer
					lifecycle := NewServerLifecycleBuilder(server).
						WithReaderAndWriter(strings.NewReader(pipelinedInput), &out).
						SetupTransport().
						SetupHandlers().
						Build()

					if err := server.RunServeLoop(lifecycle); err != nil {
						recordFail(iter, fmt.Sprintf("RunServeLoop failed: %v", err))
						continue
					}

					rawOut := out.String()
					if !strings.HasSuffix(rawOut, "\n") {
						recordFail(iter, fmt.Sprintf("stdout missing trailing newline: %q", rawOut))
						continue
					}
					lines := strings.Split(strings.TrimSuffix(rawOut, "\n"), "\n")
					if len(lines) != 2 {
						recordFail(iter, fmt.Sprintf("expected 2 JSON-RPC response lines, got %d; raw=%q", len(lines), rawOut))
						continue
					}

					var ids [2]int
					for idx, line := range lines {
						dec := json.NewDecoder(strings.NewReader(line))
						var resp map[string]any
						if err := dec.Decode(&resp); err != nil {
							recordFail(iter, fmt.Sprintf("line %d invalid JSON (%v): %q", idx, err, line))
							break
						}
						var extra any
						if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
							recordFail(iter, fmt.Sprintf("line %d has trailing JSON/bytes (extra=%v, err=%v): %q", idx, extra, err, line))
							break
						}
						if rem, _ := io.ReadAll(dec.Buffered()); len(bytes.TrimSpace(rem)) > 0 {
							recordFail(iter, fmt.Sprintf("line %d has unconsumed trailing bytes %q: %q", idx, string(rem), line))
							break
						}
						if resp["error"] != nil {
							recordFail(iter, fmt.Sprintf("line %d unexpected JSON-RPC error: %v", idx, resp["error"]))
							break
						}
						idVal, ok := resp["id"].(float64)
						if !ok {
							recordFail(iter, fmt.Sprintf("line %d missing numeric id: %v", idx, resp))
							break
						}
						ids[idx] = int(idVal)
					}

					if ids[0] != 1 || ids[1] != 2 {
						recordFail(iter, fmt.Sprintf("expected FIFO response order [1, 2], got %v; raw=%q", ids, rawOut))
						continue
					}
				}
			})
	}
	wg.Wait()

	if n := failCount.Load(); n > 0 {
		t.Fatalf("%d/%d pipelined handshakes failed; first failure: %v", n, totalHandshakes, firstFailure.Load())
	}
}
