//go:build linux

package hostload

import (
	"math"
	"testing"
)

func TestLinuxProcParsers_FaultAndValidBoundaries(t *testing.T) {
	t.Parallel()

	if _, ok := parseLinuxLoadAvg([]byte("   \n")); ok {
		t.Fatal("expected blank loadavg to fail")
	}
	if _, ok := parseLinuxLoadAvg([]byte("not-a-float 0.1 0.2")); ok {
		t.Fatal("expected non-numeric loadavg to fail")
	}
	got, ok := parseLinuxLoadAvg([]byte("1.25 0.90 0.75 1/200 1234\n"))
	if !ok || math.Abs(got-1.25) > 1e-9 {
		t.Fatalf("parseLinuxLoadAvg valid: got (%v, %v)", got, ok)
	}

	if _, _, ok := parseLinuxCPUTicks([]byte("intr 1 2 3 4\n")); ok {
		t.Fatal("expected non-cpu header to fail")
	}
	if _, _, ok := parseLinuxCPUTicks([]byte("cpu 1 2 3\n")); ok {
		t.Fatal("expected short cpu line to fail")
	}
	if _, _, ok := parseLinuxCPUTicks([]byte("cpu 10 bad 20 30 40\n")); ok {
		t.Fatal("expected non-uint cpu field to fail")
	}
	if _, _, ok := parseLinuxCPUTicks([]byte("cpu 0 0 0 0 0\n")); ok {
		t.Fatal("expected zero sum cpu line to fail")
	}
	idle, total, ok := parseLinuxCPUTicks([]byte("cpu 10 20 30 40 5 0 0 0\ncpu0 5 10 15 20\n"))
	if !ok || idle != 45 || total != 105 {
		t.Fatalf("parseLinuxCPUTicks valid: got (%d, %d, %v), want (45, 105, true)", idle, total, ok)
	}
}
