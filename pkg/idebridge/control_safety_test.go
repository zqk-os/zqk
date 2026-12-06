package idebridge

import (
	"testing"
)

func TestAppendRequest_RejectsBlankProjectRootAndControlCharCommand(t *testing.T) {
	if _, err := AppendRequest("   ", "zqk.wake.attn", "r1", nil); err == nil {
		t.Fatal("expected error for whitespace-only projectRoot")
	}
	if _, err := AppendRequest(t.TempDir(), "zqk.wake.attn\ninjected", "r2", nil); err == nil {
		t.Fatal("expected error for command containing newline")
	}
	if _, err := AppendRequest(t.TempDir(), "zqk.wake.attn\x00bad", "r3", nil); err == nil {
		t.Fatal("expected error for command containing NUL byte")
	}
}
