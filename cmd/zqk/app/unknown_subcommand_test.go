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
		{"object", "create", "--help"},
	} {
		if err := cli.ValidateUnknownSubcommand(root, validArgs); err != nil {
			t.Errorf("expected nil error for valid args %v, got: %v", validArgs, err)
		}
	}
}
