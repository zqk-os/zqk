package clusterstatus

import (
	"math"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBus_NilAndZeroValueGuards(t *testing.T) {
	var nilBus *Bus
	if err := nilBus.Emit(Event{RootID: "r", Phase: PhaseRunning}); err == nil {
		t.Fatal("expected error from Emit on nil Bus")
	}
	if _, phase, err := nilBus.Latest(Watch{RootID: "r"}); err != nil || phase != PhaseStale {
		t.Fatalf("expected (PhaseStale, nil) on nil Bus.Latest, got (%q, %v)", phase, err)
	}
	if dec := nilBus.Decide(Watch{RootID: "r"}); dec.AllowForward || dec.Phase != PhaseStale {
		t.Fatalf("expected fail-closed stale decision on nil Bus.Decide, got %+v", dec)
	}

	var zeroBus Bus
	if err := zeroBus.Emit(Event{RootID: "r", Phase: PhaseRunning}); err == nil {
		t.Fatal("expected error from Emit on zero-value Bus with empty path")
	}
	if _, phase, err := zeroBus.Latest(Watch{RootID: "r"}); err != nil || phase != PhaseStale {
		t.Fatalf("expected PhaseStale on zero-value Bus.Latest, got (%q, %v)", phase, err)
	}
}

func TestBus_RejectsNonFiniteProgressAndDelimiterCollision(t *testing.T) {
	root := t.TempDir()
	b := NewBus(root, time.Minute)

	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := b.Emit(Event{RootID: "r", JobID: "j", Phase: PhaseRunning, Progress: bad}); err == nil {
			t.Fatalf("expected error for non-finite progress %v", bad)
		}
	}
	if _, phase, _ := b.Latest(Watch{RootID: "r", JobID: "j"}); phase != PhaseStale {
		t.Fatalf("rejected non-finite event must not poison latest map, got phase %q", phase)
	}

	// Verify delimiter-containing IDs do not collide
	if err := b.Emit(Event{RootID: "a|b", JobID: "c", TaskID: "t", Phase: PhaseSucceeded}); err != nil {
		t.Fatalf("emit 1 failed: %v", err)
	}
	if err := b.Emit(Event{RootID: "a", JobID: "b|c", TaskID: "t", Phase: PhaseFailed, Error: "boom"}); err != nil {
		t.Fatalf("emit 2 failed: %v", err)
	}
	if _, phase, _ := b.Latest(Watch{RootID: "a|b", JobID: "c", TaskID: "t"}); phase != PhaseSucceeded {
		t.Fatalf("expected PhaseSucceeded for (a|b, c, t), got %q", phase)
	}
	if _, phase, _ := b.Latest(Watch{RootID: "a", JobID: "b|c", TaskID: "t"}); phase != PhaseFailed {
		t.Fatalf("expected PhaseFailed for (a, b|c, t), got %q", phase)
	}

	if runtime.GOOS != "windows" {
		logPath := filepath.Join(root, paths.ProjectDataDir, logRelPath)
		fi, err := fileutil.Stat(logPath)
		if err != nil {
			t.Fatalf("stat log file failed: %v", err)
		}
		if perm := fi.Mode().Perm(); perm != paths.FilePerm600 {
			t.Fatalf("expected 0600 permissions on cluster status log, got %04o", perm)
		}
	}
}

func TestBus_ConcurrentEmitAndLatestRaceSafety(t *testing.T) {
	b := NewBus(t.TempDir(), time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("clusterstatus", "concurrent-emit-test").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_ = b.Emit(Event{RootID: "r", JobID: "j", TaskID: "t", Phase: PhaseRunning, Progress: 0.5})
				_ = b.Decide(Watch{RootID: "r", JobID: "j", TaskID: "t"})
			}
		})
	}
	wg.Wait()
}
