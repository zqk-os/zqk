//go:build darwin && cgo

package hostload

import (
	"testing"

	"github.com/shirou/gopsutil/v3/cpu"
)

func TestDarwinCGOCPUTicksFromTimes_Boundaries(t *testing.T) {
	t.Parallel()

	if _, _, ok := cpuTicksFromTimes(nil); ok {
		t.Fatal("expected empty times slice to fail")
	}

	if _, _, ok := cpuTicksFromTimes([]cpu.TimesStat{{}}); ok {
		t.Fatal("expected zero-total TimesStat to fail")
	}

	idle, total, ok := cpuTicksFromTimes([]cpu.TimesStat{{
		User:   1.5,
		System: 0.5,
		Idle:   2.0,
	}})
	if !ok {
		t.Fatal("expected valid TimesStat to succeed")
	}
	if idle != 2000 || total != 4000 {
		t.Fatalf("got idle=%d total=%d, want 2000/4000", idle, total)
	}
}
