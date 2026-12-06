package cli

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestCommandBuilderNilAndTypeAssertionSafety(t *testing.T) {
	var nilBuilder *CommandBuilder
	if cmd := nilBuilder.Build(); cmd == nil {
		t.Fatalf("expected non-nil command from nil CommandBuilder.Build()")
	}

	b := NewCommandBuilder("demo")
	b.customFlags = append(b.customFlags,
		FlagConfig{Name: "str-bad", Type: FlagTypeString, Default: 123},
		FlagConfig{Name: "bool-bad", Type: FlagTypeBool, Default: "true"},
		FlagConfig{Name: "int-bad", Type: FlagTypeInt, Default: "42"},
		FlagConfig{Name: "int64-ok", Type: FlagTypeInt, Default: int64(7)},
	)
	b.subcommands = append(b.subcommands, nil, &cobra.Command{Use: "sub"})

	cmd := b.Build()
	if cmd == nil {
		t.Fatalf("expected non-nil built command")
	}
	if v, err := cmd.Flags().GetString("str-bad"); err != nil || v != "" {
		t.Fatalf("expected empty string fallback, got %q, err=%v", v, err)
	}
	if v, err := cmd.Flags().GetBool("bool-bad"); err != nil || v {
		t.Fatalf("expected false fallback, got %v, err=%v", v, err)
	}
	if v, err := cmd.Flags().GetInt("int-bad"); err != nil || v != 0 {
		t.Fatalf("expected 0 fallback, got %d, err=%v", v, err)
	}
	if v, err := cmd.Flags().GetInt("int64-ok"); err != nil || v != 7 {
		t.Fatalf("expected 7 from int64 default, got %d, err=%v", v, err)
	}
	if len(cmd.Commands()) != 1 || cmd.Commands()[0].Use != "sub" {
		t.Fatalf("expected nil subcommand skipped and 'sub' added, got %d subcommands", len(cmd.Commands()))
	}
}

func TestApplyBuilderNilGuards(t *testing.T) {
	base := &cobra.Command{Use: "base"}
	ov := &cobra.Command{Use: "override"}

	if got := ApplyBuilder(nil, ov); got != ov {
		t.Fatalf("expected overrides when builder is nil")
	}
	if got := ApplyBuilder(base, nil); got != base {
		t.Fatalf("expected builder when overrides is nil")
	}
	if got := ApplyBuilder(nil, nil); got != nil {
		t.Fatalf("expected nil when both builder and overrides are nil")
	}
}
