package flagutil

import (
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func TestFlagUtil_CompleteBranchCoverage(t *testing.T) {
	// Nil command guards for all helpers.
	if got := StringTrimmedOrDefault(nil, "s", "def"); got != "def" {
		t.Fatalf("nil StringTrimmedOrDefault=%q", got)
	}
	if got := Int(nil, "i"); got != 0 {
		t.Fatalf("nil Int=%d", got)
	}
	if got := DurationOrDefault(nil, "d", 5*time.Second); got != 5*time.Second {
		t.Fatalf("nil DurationOrDefault=%v", got)
	}
	if got := StringSlice(nil, "sl"); got != nil {
		t.Fatalf("nil StringSlice=%v", got)
	}
	if got := StringSliceTrimmed(nil, "sl"); got != nil {
		t.Fatalf("nil StringSliceTrimmed=%v", got)
	}
	if got := Float64(nil, "f"); got != 0 {
		t.Fatalf("nil Float64=%v", got)
	}
	if IsChanged(nil, "s") {
		t.Fatalf("nil IsChanged should be false")
	}
	if IsTrue(nil) {
		t.Fatalf("nil IsTrue should be false")
	}

	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("s", "  hello  ", "")
	cmd.Flags().Int("i", 42, "")
	cmd.Flags().Duration("d", 3*time.Second, "")
	cmd.Flags().StringSlice("sl", []string{" a ", "  ", "b"}, "")
	cmd.Flags().Float64("f", 2.5, "")
	cmd.Flags().Bool("b", false, "")

	// Happy paths.
	if got := StringTrimmedOrDefault(cmd, "s", "def"); got != "hello" {
		t.Fatalf("StringTrimmedOrDefault=%q", got)
	}
	if got := Int(cmd, "i"); got != 42 {
		t.Fatalf("Int=%d", got)
	}
	if got := DurationOrDefault(cmd, "d", 9*time.Second); got != 3*time.Second {
		t.Fatalf("DurationOrDefault=%v", got)
	}
	if got := StringSlice(cmd, "sl"); len(got) != 3 {
		t.Fatalf("StringSlice=%v", got)
	}
	if got := StringSliceTrimmed(cmd, "sl"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("StringSliceTrimmed=%v", got)
	}
	if got := Float64(cmd, "f"); got != 2.5 {
		t.Fatalf("Float64=%v", got)
	}

	// Wrong-type / absent flag error paths.
	if got := Int(cmd, "s"); got != 0 {
		t.Fatalf("wrong type Int=%d", got)
	}
	if got := StringSlice(cmd, "i"); got != nil {
		t.Fatalf("wrong type StringSlice=%v", got)
	}
	if got := Float64(cmd, "s"); got != 0 {
		t.Fatalf("wrong type Float64=%v", got)
	}
	if IsChanged(cmd, "missing") {
		t.Fatalf("missing flag IsChanged should be false")
	}
	if IsChanged(cmd, "s") {
		t.Fatalf("unchanged flag IsChanged should be false")
	}
	if err := cmd.Flags().Set("s", "updated"); err != nil {
		t.Fatalf("set s: %v", err)
	}
	if !IsChanged(cmd, "s") {
		t.Fatalf("changed flag IsChanged should be true")
	}

	// IsTrue for false, true, and non-bool string values.
	if IsTrue(cmd.Flags().Lookup("b")) {
		t.Fatalf("false flag IsTrue should be false")
	}
	if err := cmd.Flags().Set("b", "true"); err != nil {
		t.Fatalf("set b: %v", err)
	}
	if !IsTrue(cmd.Flags().Lookup("b")) {
		t.Fatalf("true flag IsTrue should be true")
	}
	if IsTrue(cmd.Flags().Lookup("s")) {
		t.Fatalf("non-bool flag IsTrue should be false")
	}
}
