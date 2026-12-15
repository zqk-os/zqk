package bldr_cli_cmd_v1

import "testing"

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
