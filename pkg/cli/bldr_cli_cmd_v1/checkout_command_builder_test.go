package bldr_cli_cmd_v1

import "testing"

func TestNewCiCheckoutCommandBuilder(t *testing.T) {
	t.Parallel()
	cmd := NewCiCheckoutCommandBuilder()
	if cmd == nil || cmd.Name() != "checkout" {
		t.Fatalf("NewCiCheckoutCommandBuilder Use=%v", cmd)
	}
	if cmd.Flags().Lookup("sha") == nil {
		t.Fatal("expected --sha flag")
	}
}
