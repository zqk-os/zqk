package liveness

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubTimeoutErr struct{}

func (stubTimeoutErr) Error() string   { return "read timeout" }
func (stubTimeoutErr) Timeout() bool   { return true }
func (stubTimeoutErr) Temporary() bool { return true }

type stubReadStep struct {
	payload   []byte
	err       error
	closeStop bool
}

type stubPacketConn struct {
	mu          sync.Mutex
	deadlineErr error
	steps       []stubReadStep
	index       int
	stopCh      chan struct{}
	stopOnce    sync.Once
}

func (c *stubPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.index >= len(c.steps) {
		if c.stopCh != nil {
			c.stopOnce.Do(func() { close(c.stopCh) })
		}
		return 0, nil, errors.New("eof")
	}
	step := c.steps[c.index]
	c.index++
	if step.closeStop && c.stopCh != nil {
		c.stopOnce.Do(func() { close(c.stopCh) })
	}
	if step.err != nil {
		return 0, nil, step.err
	}
	n := copy(p, step.payload)
	return n, &net.UnixAddr{Name: "stub", Net: "unixgram"}, nil
}

func (c *stubPacketConn) WriteTo(_ []byte, _ net.Addr) (int, error) { return 0, nil }
func (c *stubPacketConn) Close() error                              { return nil }
func (c *stubPacketConn) LocalAddr() net.Addr                       { return &net.UnixAddr{Name: "stub", Net: "unixgram"} }
func (c *stubPacketConn) SetDeadline(_ time.Time) error             { return c.deadlineErr }
func (c *stubPacketConn) SetReadDeadline(_ time.Time) error         { return c.deadlineErr }
func (c *stubPacketConn) SetWriteDeadline(_ time.Time) error        { return c.deadlineErr }

func TestEmitter_NilAndInvalidPacketBoundaries(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "pulse.sock")
	emitter := NewEmitter(sockPath)

	if err := emitter.Emit(nil); err == nil || !strings.Contains(err.Error(), "nil pulse packet") {
		t.Fatalf("expected nil pulse packet error, got %v", err)
	}

	invalid := NewPulsePacket("", 0, 10, "invalid")
	if err := emitter.Emit(invalid); err == nil || !strings.Contains(err.Error(), "holon_id") {
		t.Fatalf("expected packet validation error from Emit, got %v", err)
	}
}

func TestDecayTracker_CloneNilZeroValueAndInvalidRecordGuards(t *testing.T) {
	if got := clonePulsePacket(nil); got != nil {
		t.Fatalf("expected nil from clonePulsePacket(nil), got %+v", got)
	}
	if got := cloneHolonRecord(nil); got != nil {
		t.Fatalf("expected nil from cloneHolonRecord(nil), got %+v", got)
	}

	// Zero-value DecayTracker must lazily initialize records map and default non-positive cadence.
	dt := &DecayTracker{}
	raw := &PulsePacket{
		HolonID:   "holon-zero-init",
		PID:       os.Getpid(),
		CadenceMS: 0,
		Phase:     "boot",
		Timestamp: time.Now().UnixNano(),
	}
	dt.RecordPulse(raw)

	// Inject nil record and nil LastPacket entries to verify VitalitySnapshot skips them safely.
	dt.mu.Lock()
	dt.records["nil-record"] = nil
	dt.records["nil-packet"] = &HolonRecord{}
	dt.mu.Unlock()

	snap := dt.VitalitySnapshot()
	if len(snap) != 1 || snap[0].HolonID != "holon-zero-init" {
		t.Fatalf("expected single valid holon snapshot, got %+v", snap)
	}
	if snap[0].PulseCount != 1 {
		t.Fatalf("expected pulse count 1, got %d", snap[0].PulseCount)
	}
}

func TestPulseListener_StartStaleSocketStatAndBindBoundaries(t *testing.T) {
	ctx := context.Background()

	t.Run("removes_stale_unix_socket_and_binds", func(t *testing.T) {
		shortDir, err := fileutil.MkdirTemp("/tmp", "zqk_liv_stale_*")
		if err != nil {
			t.Fatalf("create temp dir: %v", err)
		}
		t.Cleanup(func() {
			if rmErr := fileutil.RemoveAll(shortDir); rmErr != nil {
				t.Errorf("cleanup temp dir: %v", rmErr)
			}
		})
		sockPath := filepath.Join(shortDir, "stale.sock")
		ul, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
		if err != nil {
			t.Fatalf("create stale unix socket: %v", err)
		}
		ul.SetUnlinkOnClose(false)
		if err := ul.Close(); err != nil {
			t.Fatalf("close stale unix listener: %v", err)
		}

		info, err := fileutil.Lstat(sockPath)
		if err != nil || info.Mode()&os.ModeSocket == 0 {
			t.Fatalf("expected stale socket file before Start, err=%v", err)
		}

		pl := NewPulseListener(sockPath, nil)
		if err := pl.Start(ctx); err != nil {
			t.Fatalf("Start should remove stale socket and succeed, got %v", err)
		}
		if err := pl.Stop(); err != nil {
			t.Fatalf("Stop failed: %v", err)
		}
	})

	t.Run("lstat_name_too_long_returns_stat_error", func(t *testing.T) {
		longName := strings.Repeat("a", 300)
		sockPath := filepath.Join(t.TempDir(), longName)
		pl := NewPulseListener(sockPath, nil)
		err := pl.Start(ctx)
		if err == nil || !strings.Contains(err.Error(), "stat socket path") {
			t.Fatalf("expected stat socket path error, got %v", err)
		}
	})

	t.Run("sun_path_overflow_returns_bind_error", func(t *testing.T) {
		// Component length <= 255 passes Lstat with ENOENT, while full path > 108 bytes fails unixgram bind on Darwin and Linux.
		longSock := filepath.Join(t.TempDir(), strings.Repeat("s", 120)+".sock")
		pl := NewPulseListener(longSock, nil)
		err := pl.Start(ctx)
		if err == nil {
			if stopErr := pl.Stop(); stopErr != nil {
				t.Errorf("unexpected stop error: %v", stopErr)
			}
			t.Fatal("expected unixgram bind error for overlong socket path")
		}
	})
}

func runReadLoopOnce(t *testing.T, conn net.PacketConn, preclose bool) *DecayTracker {
	t.Helper()
	tracker := NewDecayTracker(nil, nil)
	pl := NewPulseListener(filepath.Join(t.TempDir(), "unused.sock"), tracker)
	if preclose {
		close(pl.stopCh)
	}
	if stub, ok := conn.(*stubPacketConn); ok && stub != nil && stub.stopCh == nil && len(stub.steps) > 0 {
		stub.stopCh = pl.stopCh
	}
	pl.wg.Add(1)
	pl.readLoop(conn)
	pl.wg.Wait()
	return tracker
}

func TestPulseListener_ReadLoopAndSweepLoopBranches(t *testing.T) {
	t.Run("readLoop_nil_conn_returns_immediately", func(t *testing.T) {
		tracker := runReadLoopOnce(t, nil, false)
		if got := tracker.VitalitySnapshot(); len(got) != 0 {
			t.Fatalf("expected empty snapshot, got %+v", got)
		}
	})

	t.Run("readLoop_preclosed_stopCh_exits", func(t *testing.T) {
		tracker := runReadLoopOnce(t, &stubPacketConn{}, true)
		if got := tracker.VitalitySnapshot(); len(got) != 0 {
			t.Fatalf("expected empty snapshot, got %+v", got)
		}
	})

	t.Run("readLoop_deadline_error_exits", func(t *testing.T) {
		tracker := runReadLoopOnce(t, &stubPacketConn{deadlineErr: errors.New("deadline unsupported")}, false)
		if got := tracker.VitalitySnapshot(); len(got) != 0 {
			t.Fatalf("expected empty snapshot, got %+v", got)
		}
	})

	t.Run("readLoop_exercises_timeout_transient_empty_malformed_valid_and_stop", func(t *testing.T) {
		validPkt := NewPulsePacket("holon-readloop", os.Getpid(), 100, "active")
		encoded, err := validPkt.Encode()
		if err != nil {
			t.Fatalf("encode valid packet: %v", err)
		}

		conn := &stubPacketConn{
			steps: []stubReadStep{
				{err: stubTimeoutErr{}},
				{err: errors.New("transient read failure")},
				{payload: nil},
				{payload: []byte("{bad-json")},
				{payload: encoded},
				{err: errors.New("closed"), closeStop: true},
			},
		}

		tracker := runReadLoopOnce(t, conn, false)
		snap := tracker.VitalitySnapshot()
		if len(snap) != 1 || snap[0].HolonID != "holon-readloop" {
			t.Fatalf("expected recorded holon-readloop, got %+v", snap)
		}
	})

	t.Run("sweepLoop_ticker_detects_ischemia_and_exits_on_stopCh", func(t *testing.T) {
		ischemicCh := make(chan string, 1)
		tracker := NewDecayTracker(func(rec *HolonRecord) {
			if rec != nil && rec.LastPacket != nil {
				ischemicCh <- rec.LastPacket.HolonID
			}
		}, nil)

		pkt := NewPulsePacket("holon-sweep-tick", os.Getpid(), MinCadenceMS, "stalled")
		tracker.RecordPulse(pkt)
		tracker.mu.Lock()
		tracker.records["holon-sweep-tick"].Deadline = time.Now().Add(-time.Second)
		tracker.mu.Unlock()

		pl := NewPulseListener(filepath.Join(t.TempDir(), "unused.sock"), tracker)
		pl.wg.Add(1)
		goroutinelabels.NewGoroutine("test_sweep_loop", "test sweep loop ticker").StartSimple(func() {
			pl.sweepLoop(context.Background())
		})

		select {
		case got := <-ischemicCh:
			if got != "holon-sweep-tick" {
				t.Fatalf("expected holon-sweep-tick, got %q", got)
			}
		case <-time.After(2 * time.Second):
			close(pl.stopCh)
			pl.wg.Wait()
			t.Fatal("timed out waiting for sweepLoop ticker ischemia detection")
		}

		close(pl.stopCh)
		pl.wg.Wait()
	})
}
