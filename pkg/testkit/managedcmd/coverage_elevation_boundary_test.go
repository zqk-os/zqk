package managedcmd

import (
	"context"
	"os/exec"
	"syscall"
	"testing"
)

func TestManagedCommand_NilContextAndSetProcessGroupBoundaries(t *testing.T) {
	// Passing a nil context must default safely to context.Background().
	var nilCtx context.Context
	cmd := ManagedCommand(t, nilCtx, "true")
	if cmd == nil {
		t.Fatal("expected non-nil command")
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("expected true command to succeed with nil context, got %v", err)
	}

	// setProcessGroup must be a safe no-op on nil cmd.
	setProcessGroup(nil)

	// setProcessGroup must preserve an existing SysProcAttr and set Setpgid.
	existingAttr := &syscall.SysProcAttr{}
	manualCmd := &exec.Cmd{SysProcAttr: existingAttr}
	setProcessGroup(manualCmd)
	if !manualCmd.SysProcAttr.Setpgid {
		t.Fatal("expected Setpgid=true on existing SysProcAttr")
	}
	if manualCmd.SysProcAttr != existingAttr {
		t.Fatal("expected existing SysProcAttr pointer to be preserved")
	}
}
