//go:build darwin || linux

package cli

import (
	"os"
	"testing"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCheckOverrideFrictionPreconditions_TTYPassesWithoutPrompt(t *testing.T) {
	t.Setenv(zqkenv.EnvCI().Name(), "")
	t.Setenv(zqkenv.ExecSource().Name(), "")
	master, slave := openOverridePTY(t)
	origIn := os.Stdin
	os.Stdin = slave
	t.Cleanup(func() {
		os.Stdin = origIn
		closeOverrideFile(t, slave)
		closeOverrideFile(t, master)
	})

	if err := CheckOverrideFrictionPreconditions(preconditionLongReason); err != nil {
		t.Fatalf("valid reason on a TTY must pass preconditions without prompting: %v", err)
	}
}
