package scheduler

import (
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func TestFlagDuration_StringAndDuration(t *testing.T) {
	t.Parallel()

	cmd := &cobra.Command{Use: "t"}
	cmd.Flags().String("watch", "0", "")
	if got := flagDuration(cmd, "watch", time.Minute); got != 0 {
		t.Fatalf("string default 0: got %v", got)
	}
	if err := cmd.Flags().Set("watch", "10s"); err != nil {
		t.Fatalf("set watch flag: %v", err)
	}
	if got := flagDuration(cmd, "watch", 0); got != 10*time.Second {
		t.Fatalf("string 10s: got %v", got)
	}

	cmd2 := &cobra.Command{Use: "t2"}
	cmd2.Flags().Duration("stuck", 2*time.Minute, "")
	if got := flagDuration(cmd2, "stuck", 0); got != 2*time.Minute {
		t.Fatalf("duration default: got %v", got)
	}
	if err := cmd2.Flags().Set("stuck", "5m"); err != nil {
		t.Fatalf("set stuck flag: %v", err)
	}
	if got := flagDuration(cmd2, "stuck", 0); got != 5*time.Minute {
		t.Fatalf("duration set: got %v", got)
	}
	if got := flagDuration(nil, "stuck", 3*time.Second); got != 3*time.Second {
		t.Fatalf("nil cmd fallback: got %v", got)
	}
}

func TestOptionalFlagBag_UnregisteredAndRegistered(t *testing.T) {
	t.Parallel()

	// Nil command returns defaults cleanly without error.
	var nilFlags optionalFlagBag
	if got := nilFlags.Int(nil, "limit"); got != 0 {
		t.Fatalf("nil cmd Int: got %d", got)
	}
	if got := nilFlags.IntOrDefault(nil, "limit", 500); got != 500 {
		t.Fatalf("nil cmd IntOrDefault: got %d", got)
	}
	if err := nilFlags.Err(); err != nil {
		t.Fatalf("expected nil error on nil cmd, got %v", err)
	}

	// Minimal command with unregistered flags returns defaults cleanly.
	bare := &cobra.Command{Use: "bare"}
	bare.Flags().Bool("bypass-cache", true, "")
	var bareFlags optionalFlagBag
	if got := bareFlags.Int(bare, "limit"); got != 0 {
		t.Fatalf("unregistered Int: got %d", got)
	}
	if got := bareFlags.String(bare, "job-id"); got != "" {
		t.Fatalf("unregistered String: got %q", got)
	}
	if got := bareFlags.StringTrimmed(bare, "since"); got != "" {
		t.Fatalf("unregistered StringTrimmed: got %q", got)
	}
	if got := bareFlags.Bool(bare, "bypass-cache"); !got {
		t.Fatalf("registered Bool: expected true")
	}
	if got := bareFlags.Bool(bare, "compact"); got {
		t.Fatalf("unregistered Bool: expected false")
	}
	if got := bareFlags.Duration(bare, "stale-after"); got != 0 {
		t.Fatalf("unregistered Duration: got %v", got)
	}
	if got := bareFlags.StringSlice(bare, "job-type"); got != nil {
		t.Fatalf("unregistered StringSlice: got %v", got)
	}
	if err := bareFlags.Err(); err != nil {
		t.Fatalf("expected nil error on unregistered flags, got %v", err)
	}

	// Registered flag with type mismatch surfaces explicit error.
	bad := &cobra.Command{Use: "bad"}
	bad.Flags().String("limit", "not-an-int", "")
	var badFlags optionalFlagBag
	if got := badFlags.Int(bad, "limit"); got != 0 {
		t.Fatalf("expected zero value on type mismatch, got %d", got)
	}
	if badFlags.Err() == nil {
		t.Fatal("expected error when reading string flag as int")
	}
}
