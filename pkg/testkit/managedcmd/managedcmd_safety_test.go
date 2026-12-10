package managedcmd

import (
	"context"
	"testing"
)

func TestManagedCommand_NilTBAndNilContextSafeAndIdempotentKill(t *testing.T) {
	cmd := ManagedCommand(nil, context.TODO(), "true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	// Killing an already-exited process group must return nil (ignoring ESRCH).
	if err := KillManagedProcessGroup(cmd); err != nil {
		t.Fatalf("expected nil from KillManagedProcessGroup after exit, got %v", err)
	}
	if err := KillManagedProcessGroup(nil); err != nil {
		t.Fatalf("expected nil from KillManagedProcessGroup(nil), got %v", err)
	}
}
