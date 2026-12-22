package storage

import "testing"

func TestCalculateChecksumNilSnapshot(t *testing.T) {
	sum, err := CalculateChecksum(nil)
	if err == nil {
		t.Fatal("expected an error for a nil compressed snapshot")
	}
	if sum != "" {
		t.Fatalf("checksum = %q, want empty", sum)
	}
}
