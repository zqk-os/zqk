package storage

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestFileObjectStorage_WriteBufferShutdownRace(t *testing.T) {
	const (
		iterations = 50
		numReaders = 8
		testKind   = "backlog_item"
		testID     = "BLI-SHUTDOWN-RACE-001"
	)

	for i := range iterations {
		buf := NewObjectWriteBuffer()
		buf.Enqueue("create", testKind, testID, int64(i+1), []byte("id: "+testID+"\n"))

		st := &FileObjectStorage{}
		st.storeWriteBuffer(buf)
		st.storeWriteBehindWorker(&ObjectWriteBehindWorker{})

		start := make(chan struct{})
		var done atomic.Bool
		var wg sync.WaitGroup

		for range numReaders {
			wg.Add(1)
			goroutinelabels.NewGoroutine("test-writebuf-reader", "concurrent writeBuf reader during shutdown").StartSimple(func() {
				defer wg.Done()
				<-start
				for !done.Load() {
					_ = st.HasWriteBufferContent()
					_, _, _ = st.GetWriteBufferObjectPending(testKind, testID)
					_ = st.ownsWriteBehind()
					_ = st.TryCompactWAL()
				}
			})
		}

		wg.Add(1)
		goroutinelabels.NewGoroutine("test-writebuf-shutdown", "concurrent storage shutdown").StartSimple(func() {
			defer wg.Done()
			<-start
			if err := st.Shutdown(context.Background()); err != nil {
				t.Errorf("iteration %d: Shutdown error: %v", i, err)
			}
			done.Store(true)
		})

		close(start)
		wg.Wait()

		if st.HasWriteBufferContent() {
			t.Fatalf("iteration %d: expected HasWriteBufferContent() == false after Shutdown", i)
		}
		if _, _, ok := st.GetWriteBufferObjectPending(testKind, testID); ok {
			t.Fatalf("iteration %d: expected GetWriteBufferObjectPending() == false after Shutdown", i)
		}
		if st.loadWriteBuffer() != nil {
			t.Fatalf("iteration %d: expected writeBuf == nil after Shutdown", i)
		}
		if st.loadWriteBehindWorker() != nil {
			t.Fatalf("iteration %d: expected writeBehindWorker == nil after Shutdown", i)
		}
	}
}
