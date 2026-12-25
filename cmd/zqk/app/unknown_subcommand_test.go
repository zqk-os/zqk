package app

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
)

func TestRootCommand_UnknownSubcommandRejected_GH2756(t *testing.T) {
	root := NewRootCommand()

	cases := []struct {
		name        string
		args        []string
		wantContain []string
	}{
		{
			name:        "system unknown subcommand with --help",
			args:        []string{"system", "no-such-command", "--help"},
			wantContain: []string{`unknown command "no-such-command" for "zqk system"`},
		},
		{
			name:        "system unknown subcommand without --help",
			args:        []string{"system", "no-such-command"},
			wantContain: []string{`unknown command "no-such-command" for "zqk system"`},
		},
		{
			name:        "system mistyped state-commit suggests state-commit",
			args:        []string{"system", "state-comit", "--help"},
			wantContain: []string{`unknown command "state-comit" for "zqk system"`, "state-commit"},
		},
		{
			name:        "object unknown subcommand with --help",
			args:        []string{"object", "no-such-command", "--help"},
			wantContain: []string{`unknown command "no-such-command" for "zqk object"`},
		},
		{
			name:        "system validate unknown subcommand with --help",
			args:        []string{"system", "validate", "no-such-thing", "--help"},
			wantContain: []string{`unknown command "no-such-thing" for "zqk system validate"`},
		},
		{
			name:        "system validate agent --help suggests zqk validate agent",
			args:        []string{"system", "validate", "agent", "--help"},
			wantContain: []string{`unknown command "agent" for "zqk system validate"`, "Did you mean this?", "zqk validate agent"},
		},
		{
			name:        "help system validate unknown subcommand",
			args:        []string{"help", "system", "validate", "no-such-thing"},
			wantContain: []string{`unknown command "no-such-thing" for "zqk system validate"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := cli.ValidateUnknownSubcommand(root, tc.args)
			if err == nil {
				t.Fatalf("expected error for args %v, got nil", tc.args)
			}
			for _, want := range tc.wantContain {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q missing %q", err.Error(), want)
				}
			}
		})
	}

	// Valid invocations must continue to pass.
	for _, validArgs := range [][]string{
		{"system", "--help"},
		{"system", "check", "--help"},
		{"system", "state-commit", "--help"},
		{"system", "validate", "--help"},
		{"system", "validate", "BLI-123"},
		{"help", "system", "validate"},
		{"new", "goal", "--help"},
		{"validate", "agent", "--help"},
		{"object", "create", "--help"},
	} {
		if err := cli.ValidateUnknownSubcommand(root, validArgs); err != nil {
			t.Errorf("expected nil error for valid args %v, got: %v", validArgs, err)
		}
	}
}
