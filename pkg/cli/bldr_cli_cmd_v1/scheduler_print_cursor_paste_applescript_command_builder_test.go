package bldr_cli_cmd_v1

import (
	"slices"
	"testing"
)

func TestNewSchedulerPrintIdePasteApplescriptCommandBuilder(t *testing.T) {
	t.Parallel()
	cmd := NewSchedulerPrintIdePasteApplescriptCommandBuilder()
	if cmd == nil || cmd.Use != "print-ide-paste-applescript" {
		t.Fatalf("NewSchedulerPrintIdePasteApplescriptCommandBuilder Use=%v", cmd)
	}
	if !slices.Contains(cmd.Aliases, "print-cursor-paste-applescript") {
		t.Fatalf("NewSchedulerPrintIdePasteApplescriptCommandBuilder Aliases=%v want print-cursor-paste-applescript", cmd.Aliases)
	}
}
