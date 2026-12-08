package liveness

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPulseTicker_DefaultCadenceIdempotentStopAndCtxCancel(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "unused.sock")

	t.Run("default_cadence_and_double_stop", func(t *testing.T) {
		ctx := context.Background()
		pt := StartPulseTicker(ctx, sockPath, "HOLON-DEFAULT", "boot", 0)
		if pt.cadenceMS != DefaultCadenceMS {
			t.Fatalf("expected DefaultCadenceMS (%d), got %d", DefaultCadenceMS, pt.cadenceMS)
		}
		pt.Stop()
		// Second Stop must be idempotent and return immediately.
		pt.Stop()
	})

	t.Run("context_cancellation_terminates_loop", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		pt := StartPulseTicker(ctx, sockPath, "HOLON-CANCEL", "work", 500)
		cancel()
		select {
		case <-pt.doneCh:
		case <-time.After(2 * time.Second):
			t.Fatal("pulse ticker did not exit on context cancellation")
		}
	})
}

func TestPulseListener_StartErrorsAndIdempotentStop(t *testing.T) {
	ctx := context.Background()

	t.Run("parent_path_is_regular_file", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "file-blocker")
		if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
			t.Fatalf("write blocker: %v", err)
		}
		pl := NewPulseListener(filepath.Join(blocker, "pulse.sock"), nil)
		err := pl.Start(ctx)
		if err == nil || !strings.Contains(err.Error(), "create socket directory") {
			t.Fatalf("expected create socket directory error, got %v", err)
		}
	})

	t.Run("socket_path_is_directory", func(t *testing.T) {
		dir := t.TempDir()
		// Keep directory non-empty so os.Remove(dir) fails with ENOTEMPTY on Linux and macOS.
		if err := fileutil.WriteFile(filepath.Join(dir, "keep"), []byte("x"), paths.FilePerm600); err != nil {
			t.Fatalf("write keep file: %v", err)
		}
		pl := NewPulseListener(dir, nil)
		err := pl.Start(ctx)
		if err == nil {
			_ = pl.Stop()
			t.Fatal("expected error binding unixgram socket on existing directory")
		}
	})

	t.Run("malformed_datagram_discarded_and_double_stop_and_ctx_cancel", func(t *testing.T) {
		sockPath := paths.LivenessSocketPath(t.TempDir())
		runCtx, cancel := context.WithCancel(ctx)
		pl := NewPulseListener(sockPath, nil)
		if err := pl.Start(runCtx); err != nil {
			t.Fatalf("Start failed: %v", err)
		}

		// Send a malformed datagram directly to exercise DecodePulsePacket discard branch.
		raddr := &net.UnixAddr{Name: sockPath, Net: "unixgram"}
		conn, err := net.DialUnix("unixgram", nil, raddr)
		if err != nil {
			_ = pl.Stop()
			t.Fatalf("dial unixgram: %v", err)
		}
		_, _ = conn.Write([]byte("{not valid json"))
		_ = conn.Close()

		// Now emit a valid pulse and verify the listener is still alive and records it.
		if err := EmitQuick(sockPath, "HOLON-AFTER-BAD", "healthy", 1000); err != nil {
			_ = pl.Stop()
			t.Fatalf("EmitQuick failed: %v", err)
		}

		// Also exercise nil/empty RecordPulse guard cleanly.
		pl.Tracker().RecordPulse(nil)

		found := false
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && !found {
			for _, v := range pl.Tracker().VitalitySnapshot() {
				if v.HolonID == "HOLON-AFTER-BAD" {
					found = true
					break
				}
			}
			if !found {
				time.Sleep(10 * time.Millisecond)
			}
		}
		if !found {
			_ = pl.Stop()
			t.Fatal("listener failed to record valid pulse after malformed datagram")
		}

		// Cancel context so sweepLoop exits via ctx.Done(), then Stop twice.
		cancel()
		if err := pl.Stop(); err != nil {
			t.Fatalf("first Stop failed: %v", err)
		}
		if err := pl.Stop(); err != nil {
			t.Fatalf("second Stop failed: %v", err)
		}
	})
}
