package validation

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// TestOutputWriter_ConcurrentRegisterEnqueueAndStop exercises concurrent
// RegisterHandler, Enqueue (with FlushHint), and idempotent Stop calls under -race.
func TestOutputWriter_ConcurrentRegisterEnqueueAndStop(t *testing.T) {
	t.Parallel()

	queue := NewOutputQueue(0)
	writer := NewOutputWriter(context.Background(), queue, nil)

	var buf bytes.Buffer
	writer.RegisterHandler("stderr", NewWriterOutputHandler(&buf, false))
	writer.Start()

	const (
		producers   = 8
		perProducer = 50
	)

	var wg sync.WaitGroup
	wg.Add(producers + 1)

	// Concurrently register/re-register handlers while run() processes batches.
	goroutinelabels.StartTestGoroutine("test_register_handlers", "concurrently registering output handlers", func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			var extra bytes.Buffer
			writer.RegisterHandler(fmt.Sprintf("chan-%d", i%4), NewWriterOutputHandler(&extra, i%2 == 0))
		}
	})

	// Concurrently enqueue packets across multiple channels.
	for p := 0; p < producers; p++ {
		id := p
		goroutinelabels.StartTestGoroutine("test_enqueue_packets", "concurrently enqueuing output packets", func() {
			defer wg.Done()
			for i := 0; i < perProducer; i++ {
				_ = queue.Enqueue(OutputPacket{
					Data:      fmt.Sprintf("p%d-%d\n", id, i),
					ChannelID: "stderr",
					FlushHint: i%5 == 0,
				})
				_ = queue.Enqueue(OutputPacket{
					Data:      fmt.Sprintf("extra-%d-%d\n", id, i),
					ChannelID: fmt.Sprintf("chan-%d", i%4),
					FlushHint: true,
				})
			}
		})
	}

	wg.Wait()

	// Enqueue final trailer packets immediately before Stop, then invoke Stop
	// concurrently from multiple goroutines to verify idempotency and full drain.
	const trailer = "FINAL_TRAILER_SENTINEL\n"
	if err := queue.EnqueueStderr(trailer, true); err != nil {
		t.Fatalf("EnqueueStderr failed: %v", err)
	}

	var stopWG sync.WaitGroup
	for i := 0; i < 4; i++ {
		stopWG.Add(1)
		goroutinelabels.StartTestGoroutine("test_stop_writer", "concurrently stopping output writer", func() {
			defer stopWG.Done()
			if err := writer.Stop(); err != nil {
				t.Errorf("Stop returned unexpected error: %v", err)
			}
		})
	}
	stopWG.Wait()

	// After Stop() returns, direct writes to the underlying bytes.Buffer must
	// not race with the background writer goroutine.
	buf.WriteString("DIRECT_POST_STOP_WRITE\n")

	got := buf.String()
	if !strings.Contains(got, trailer) {
		t.Fatalf("expected drained output to contain %q, got %d bytes", trailer, len(got))
	}
	if !strings.Contains(got, "DIRECT_POST_STOP_WRITE\n") {
		t.Fatalf("expected direct post-stop write in buffer")
	}
	if queue.Size() != 0 {
		t.Fatalf("expected empty queue after Stop, got size %d", queue.Size())
	}
}

// TestWriterOutputHandler_ConcurrentWriteFlushClose verifies that both
// unbuffered and buffered WriterOutputHandlers serialize writes/flushes/close
// safely onto an unsynchronized bytes.Buffer under -race.
func TestWriterOutputHandler_ConcurrentWriteFlushClose(t *testing.T) {
	t.Parallel()

	for _, buffered := range []bool{false, true} {
		buffered := buffered
		name := "unbuffered"
		if buffered {
			name = "buffered"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			handler := NewWriterOutputHandler(&buf, buffered)

			const (
				writers    = 8
				iterations = 50
			)

			var wg sync.WaitGroup
			wg.Add(writers * 2)

			for w := 0; w < writers; w++ {
				id := w
				goroutinelabels.StartTestGoroutine("test_handler_write", "concurrently writing to output handler", func() {
					defer wg.Done()
					for i := 0; i < iterations; i++ {
						if err := handler.Write(fmt.Sprintf("w%d-i%d\n", id, i)); err != nil {
							t.Errorf("Write failed: %v", err)
						}
					}
				})

				goroutinelabels.StartTestGoroutine("test_handler_flush", "concurrently flushing output handler", func() {
					defer wg.Done()
					for i := 0; i < iterations; i++ {
						if err := handler.Flush(); err != nil {
							t.Errorf("Flush failed: %v", err)
						}
					}
				})
			}

			wg.Wait()
			if err := handler.Close(); err != nil {
				t.Fatalf("Close failed: %v", err)
			}

			lines := strings.Count(buf.String(), "\n")
			expected := writers * iterations
			if lines != expected {
				t.Fatalf("expected %d lines written, got %d", expected, lines)
			}
		})
	}
}
