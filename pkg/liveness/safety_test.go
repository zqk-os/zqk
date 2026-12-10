package liveness

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPulseListener_StopBeforeStartAndDoubleStart(t *testing.T) {
	sock := paths.LivenessSocketPath(t.TempDir())
	pl := NewPulseListener(sock, nil)

	// Stop before Start must return immediately without deadlocking.
	if err := pl.Stop(); err != nil {
		t.Fatalf("Stop before Start returned error: %v", err)
	}
	// Start after Stop must fail closed.
	if err := pl.Start(context.Background()); err == nil {
		t.Fatal("expected error starting already-stopped listener")
	}

	pl2 := NewPulseListener(paths.LivenessSocketPath(t.TempDir()), nil)
	// Nil context must not panic.
	if err := pl2.Start(nil); err != nil { //nolint:staticcheck // intentional nil-context safety test
		t.Fatalf("Start with nil context failed: %v", err)
	}
	defer func() { _ = pl2.Stop() }()

	if err := pl2.Start(context.Background()); err == nil {
		t.Fatal("expected error on double Start")
	}
	if err := pl2.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if err := pl2.Stop(); err != nil {
		t.Fatalf("second Stop failed: %v", err)
	}
}

func TestPulseListener_RefusesRemovingNonSocketFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "important.txt")
	if err := fileutil.WriteFile(target, []byte("keep-me"), paths.FilePerm644); err != nil {
		t.Fatalf("write sentinel file: %v", err)
	}

	pl := NewPulseListener(target, nil)
	if err := pl.Start(context.Background()); err == nil {
		_ = pl.Stop()
		t.Fatal("expected Start to fail closed on regular file")
	}

	data, err := fileutil.ReadFile(target)
	if err != nil {
		t.Fatalf("sentinel file was unexpectedly removed: %v", err)
	}
	if string(data) != "keep-me" {
		t.Fatalf("sentinel file modified: got %q", string(data))
	}
}

func TestPulseTicker_ConcurrentStopAndNilGuards(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "ticker.sock")
	pt := StartPulseTicker(nil, sock, "holon-1", "boot", 20) //nolint:staticcheck // intentional nil-context safety test
	pt.UpdatePhase("running")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test", "concurrent pulse ticker stop").StartSimple(func() {
			defer wg.Done()
			pt.Stop()
		})
	}
	wg.Wait()

	// Nil receiver guards must not panic.
	var nilEmitter *Emitter
	if err := nilEmitter.Emit(NewPulsePacket("h", 1, 100, "p")); err == nil {
		t.Fatal("expected error from nil Emitter.Emit")
	}
	if err := NewEmitter("   ").Emit(NewPulsePacket("h", 1, 100, "p")); err == nil {
		t.Fatal("expected error from blank socketPath Emitter.Emit")
	}
	var nilTicker *PulseTicker
	nilTicker.UpdatePhase("x")
	nilTicker.Stop()

	var nilTracker *DecayTracker
	nilTracker.RecordPulse(NewPulsePacket("h", 1, 100, "p"))
	if got := nilTracker.Sweep(time.Now()); got != nil {
		t.Fatalf("expected nil Sweep from nil tracker, got %v", got)
	}
	if got := nilTracker.VitalitySnapshot(); got != nil {
		t.Fatalf("expected nil VitalitySnapshot from nil tracker, got %v", got)
	}
	nilTracker.Remove("h")

	var nilListener *PulseListener
	if err := nilListener.Start(context.Background()); err == nil {
		t.Fatal("expected error from nil PulseListener.Start")
	}
	if err := NewPulseListener("  ", nil).Start(context.Background()); err == nil {
		t.Fatal("expected error from blank socketPath PulseListener.Start")
	}
	if err := nilListener.Stop(); err != nil {
		t.Fatalf("expected nil from nil PulseListener.Stop, got %v", err)
	}
	if nilListener.Tracker() != nil {
		t.Fatal("expected nil Tracker from nil PulseListener")
	}
}

func TestDecayTracker_ClonesMetadataAndSortsDeterministically(t *testing.T) {
	ischCh := make(chan *HolonRecord, 2)
	repCh := make(chan *HolonRecord, 2)
	dt := NewDecayTracker(
		func(r *HolonRecord) {
			r.LastPacket.Metadata["mutated"] = "ischemia"
			ischCh <- r
		},
		func(r *HolonRecord) {
			r.LastPacket.Metadata["mutated"] = "reperfusion"
			repCh <- r
		},
	)

	pktB := NewPulsePacket("holon-b", 10, 50, "run")
	pktB.Metadata = map[string]string{"env": "prod"}
	pktA := NewPulsePacket("holon-a", 11, 50, "run")
	pktA.Metadata = map[string]string{"env": "stage"}

	dt.RecordPulse(pktB)
	dt.RecordPulse(pktA)
	// Mutating caller map after RecordPulse must not affect stored state.
	pktA.Metadata["env"] = "tampered"

	snap := dt.VitalitySnapshot()
	if len(snap) != 2 || snap[0].HolonID != "holon-a" || snap[1].HolonID != "holon-b" {
		t.Fatalf("expected sorted snapshot [holon-a, holon-b], got %+v", snap)
	}
	if snap[0].Metadata["env"] != "stage" {
		t.Fatalf("caller mutation leaked into tracker: %v", snap[0].Metadata)
	}
	// Mutating snapshot map must not affect internal state.
	snap[0].Metadata["env"] = "mutated-snap"
	if got := dt.VitalitySnapshot()[0].Metadata["env"]; got != "stage" {
		t.Fatalf("snapshot mutation leaked into tracker: %q", got)
	}

	ids := dt.Sweep(time.Now().Add(10 * time.Second))
	if len(ids) != 2 || ids[0] != "holon-a" || ids[1] != "holon-b" {
		t.Fatalf("expected sorted ischemic IDs [holon-a, holon-b], got %v", ids)
	}
	<-ischCh
	<-ischCh

	// Reperfusion pulse must clone and not race with ischemia callback.
	repPkt := NewPulsePacket("holon-a", 11, 50, "recovered")
	repPkt.Metadata = map[string]string{"env": "recovered"}
	dt.RecordPulse(repPkt)
	<-repCh
}
