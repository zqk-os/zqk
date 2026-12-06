package packrecord

import (
	"testing"
)

func TestValidName_RejectsNonASCIIAndBucketEmptySafe(t *testing.T) {
	if err := validName("äpack"); err == nil {
		t.Fatal("expected non-ASCII pack name to be rejected")
	}
	if err := validName("pack-é"); err == nil {
		t.Fatal("expected non-ASCII character in pack name to be rejected")
	}
	if err := validName("valid-pack-1"); err != nil {
		t.Fatalf("expected valid ASCII name, got %v", err)
	}
	if got := bucket(""); got != "" {
		t.Fatalf("expected empty bucket for empty name, got %q", got)
	}
}

func TestInstall_RejectsWhitespaceProjectRoot(t *testing.T) {
	src := writePack(t, "ascii-pack", "ascii-kind")
	if _, err := Install(src, "   \t\n"); err == nil {
		t.Fatal("expected whitespace projectRoot to fail")
	}
}
