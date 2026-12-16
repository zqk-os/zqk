package bldr_cli_cmd_v1

import (
	"testing"
)

func TestKeystoreAuditCommandBuilder(t *testing.T) {
	cmd := NewKeystoreAuditCommandBuilder()
	if cmd == nil {
		t.Fatal("expected command to not be nil")
	}
	if cmd.Use != "audit" {
		t.Errorf("expected Use to be 'audit', got %s", cmd.Use)
	}
	if cmd.Flags().Lookup("max-age") == nil {
		t.Error("expected --max-age flag to be registered")
	}
	if cmd.Flags().Lookup("strict") == nil {
		t.Error("expected --strict flag to be registered")
	}
}
