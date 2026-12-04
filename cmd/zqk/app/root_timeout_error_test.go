package app

import (
	"errors"
	"testing"
)

func TestIsTimeoutHookSyntheticError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "timeout hook deadline", err: errors.New("command timed out after 5s: zqk agent execute"), want: true},
		{name: "timeout hook cancelled", err: errors.New("command context cancelled: zqk agent execute"), want: true},
		{name: "timeout hook interrupted", err: errors.New("command interrupted"), want: true},
		{name: "regular cobra command error", err: errors.New("failed to read task ATK-123"), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isTimeoutHookSyntheticError(tc.err); got != tc.want {
				t.Fatalf("isTimeoutHookSyntheticError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
