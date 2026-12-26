//go:build darwin

package hostload

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestDarwinParseLoadAvgRaw_AllLayoutAndFaultBoundaries(t *testing.T) {
	t.Parallel()

	// Too short (< 16 bytes) fails closed.
	if _, ok := parseLoadAvgRaw(make([]byte, 12)); ok {
		t.Fatal("expected short raw buffer to fail")
	}

	// 24-byte layout (standard 64-bit Darwin struct loadavg: 3x uint32 + pad + uint64 fscale).
	buf24 := make([]byte, 24)
	binary.LittleEndian.PutUint32(buf24[0:4], 4096)
	binary.LittleEndian.PutUint64(buf24[16:24], 2048)
	got24, ok := parseLoadAvgRaw(buf24)
	if !ok || math.Abs(got24-2.0) > 1e-9 {
		t.Fatalf("24-byte layout: got (%v, %v), want (2.0, true)", got24, ok)
	}

	// 20-byte layout (3x uint32 + uint64 fscale at [12:20]).
	buf20 := make([]byte, 20)
	binary.LittleEndian.PutUint32(buf20[0:4], 3072)
	binary.LittleEndian.PutUint64(buf20[12:20], 2048)
	got20, ok := parseLoadAvgRaw(buf20)
	if !ok || math.Abs(got20-1.5) > 1e-9 {
		t.Fatalf("20-byte layout: got (%v, %v), want (1.5, true)", got20, ok)
	}

	// 16-byte layout (3x uint32 + uint32 fscale at [12:16]).
	buf16 := make([]byte, 16)
	binary.LittleEndian.PutUint32(buf16[0:4], 1024)
	binary.LittleEndian.PutUint32(buf16[12:16], 2048)
	got16, ok := parseLoadAvgRaw(buf16)
	if !ok || math.Abs(got16-0.5) > 1e-9 {
		t.Fatalf("16-byte layout: got (%v, %v), want (0.5, true)", got16, ok)
	}

	// Zero fscale fails closed instead of dividing by zero.
	bufZero := make([]byte, 24)
	binary.LittleEndian.PutUint32(bufZero[0:4], 1024)
	if _, ok := parseLoadAvgRaw(bufZero); ok {
		t.Fatal("expected zero fscale to fail")
	}
}
