package stringutil

import "testing"

func TestStringUtilForwarding_TruncationAndTraversal(t *testing.T) {
	if got := TruncateRunes("hello world", 8); got != "hello..." {
		t.Errorf("TruncateRunes = %q, want %q", got, "hello...")
	}
	if got := TruncateRunes("short", 8); got != "short" {
		t.Errorf("TruncateRunes kept = %q", got)
	}
	if got := TruncateRunes("héllo wörld", 6); len([]rune(got)) != 6 {
		t.Errorf("TruncateRunes rune length = %d for %q, want 6", len([]rune(got)), got)
	}
	if got := TruncateRunesWithSuffix("hello world", 5); got != "hello..." {
		t.Errorf("TruncateRunesWithSuffix = %q, want %q", got, "hello...")
	}
	if got := TruncateRunesWithSuffix("hello", 5); got != "hello" {
		t.Errorf("TruncateRunesWithSuffix unchanged = %q", got)
	}

	for _, raw := range []string{"../secret", "safe/../secret", `safe\..\secret`} {
		if !ContainsTraversalSegment(raw) {
			t.Errorf("ContainsTraversalSegment(%q) = false, want true", raw)
		}
	}
	for _, raw := range []string{"safe/path", "file..name", "..hidden", ""} {
		if ContainsTraversalSegment(raw) {
			t.Errorf("ContainsTraversalSegment(%q) = true, want false", raw)
		}
	}
}
