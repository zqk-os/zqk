package bldr_cli_cmd_v1

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestBrokerCommandBuilders(t *testing.T) {
	t.Parallel()

	brokerCmd := NewBrokerCommandBuilder()
	if brokerCmd == nil {
		t.Fatal("NewBrokerCommandBuilder returned nil")
	}
	if brokerCmd.Use != "broker" {
		t.Fatalf("expected Use=%q, got %q", "broker", brokerCmd.Use)
	}

	doctorCmd := NewBrokerDoctorCommandBuilder()
	if doctorCmd == nil {
		t.Fatal("NewBrokerDoctorCommandBuilder returned nil")
	}
	if doctorCmd.Use != "doctor" {
		t.Fatalf("expected Use=%q, got %q", "doctor", doctorCmd.Use)
	}
	for _, flagName := range []string{"socket", "json"} {
		if doctorCmd.Flags().Lookup(flagName) == nil {
			t.Fatalf("expected broker doctor flag %q to be registered", flagName)
		}
	}
}

func TestBrokerGrantsAndAuditCommandBuilders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		build func() *cobra.Command
		use   string
		flags []string
	}{
		{"serve", NewBrokerServeCommandBuilder, "serve", []string{"socket", "runtime", "trusted-key", "json"}},
		{"grants", NewBrokerGrantsCommandBuilder, "grants", nil},
		{"grants issue", NewBrokerGrantsIssueCommandBuilder, "issue", []string{"subject", "persona", "role", "capability", "lifetime", "expires", "image-prefix", "network-mode", "reason", "key", "json"}},
		{"grants list", NewBrokerGrantsListCommandBuilder, "list", []string{"status", "capability", "principal", "json"}},
		{"grants show", NewBrokerGrantsShowCommandBuilder, "show <id>", []string{"trusted-key", "json"}},
		{"grants revoke", NewBrokerGrantsRevokeCommandBuilder, "revoke <id>", []string{"reason", "json"}},
		{"audit", NewBrokerAuditCommandBuilder, "audit", []string{"verify", "json"}},
		{"audit tail", NewBrokerAuditTailCommandBuilder, "tail", []string{"limit", "subject", "capability", "since", "json"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := tc.build()
			if cmd == nil {
				t.Fatal("builder returned nil")
			}
			if cmd.Use != tc.use {
				t.Fatalf("expected Use=%q, got %q", tc.use, cmd.Use)
			}
			for _, flagName := range tc.flags {
				if cmd.Flags().Lookup(flagName) == nil {
					t.Fatalf("expected flag %q to be registered", flagName)
				}
			}
		})
	}
}
