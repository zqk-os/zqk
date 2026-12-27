package strutil

import "testing"

func TestShortHash(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{"long digest cut to prefix", "0123456789abcdef", 10, "0123456789"},
		{"short digest kept", "abc123", 10, "abc123"},
		{"exact length kept", "abcd", 4, "abcd"},
		{"empty digest", "", 8, ""},
		{"zero length returns empty", "abcd", 0, ""},
		{"negative length returns empty", "abcd", -1, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShortHash(tt.in, tt.n); got != tt.want {
				t.Errorf("ShortHash(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
			}
		})
	}
}
