//go:build darwin || linux

package cli

import (
	"testing"
)

func TestCheckOverrideFrictionPreconditions_TTYPassesWithoutPrompt(t *testing.T) {
	useOverridePTYStdin(t)

	if err := CheckOverrideFrictionPreconditions(preconditionLongReason); err != nil {
		t.Fatalf("valid reason on a TTY must pass preconditions without prompting: %v", err)
	}
}
