package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func buildTestCommandTree() *cobra.Command {
	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().String("context", "", "execution context")

	sys := &cobra.Command{Use: "system"}
	sys.PersistentFlags().Bool("allow-degraded", false, "allow degraded mode")

	check := &cobra.Command{
		Use:  "check",
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	stateCommit := &cobra.Command{
		Use:  "state-commit",
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	hiddenRepair := &cobra.Command{
		Use:    "repair-cas",
		Hidden: true,
		RunE:   func(_ *cobra.Command, _ []string) error { return nil },
	}
	sys.AddCommand(check, stateCommit, hiddenRepair)

	doCmd := &cobra.Command{
		Use:  "do",
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	doSub := &cobra.Command{
		Use:  "status",
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	doCmd.AddCommand(doSub)

	root.AddCommand(sys, doCmd)
	return root
}

func TestValidateUnknownSubcommand_RejectsUnknownUnderGroup(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		args        []string
		wantContain []string
	}{
		{
			name:        "unknown subcommand with --help",
			args:        []string{"system", "no-such-command", "--help"},
			wantContain: []string{`unknown command "no-such-command" for "zqk system"`},
		},
		{
			name:        "unknown subcommand with -h",
			args:        []string{"system", "no-such-command", "-h"},
			wantContain: []string{`unknown command "no-such-command" for "zqk system"`},
		},
		{
			name:        "unknown subcommand without --help",
			args:        []string{"system", "no-such-command"},
			wantContain: []string{`unknown command "no-such-command" for "zqk system"`},
		},
		{
			name:        "unknown subcommand via help command",
			args:        []string{"help", "system", "no-such-command"},
			wantContain: []string{`unknown command "no-such-command" for "zqk system"`},
		},
		{
			name:        "unknown subcommand with leading persistent flag",
			args:        []string{"--context", "ai-agent", "system", "no-such-command", "--help"},
			wantContain: []string{`unknown command "no-such-command" for "zqk system"`},
		},
		{
			name:        "unknown subcommand with bool group flag",
			args:        []string{"system", "--allow-degraded", "no-such-command"},
			wantContain: []string{`unknown command "no-such-command" for "zqk system"`},
		},
		{
			name:        "typo suggests nearest visible subcommand",
			args:        []string{"system", "state-comit", "--help"},
			wantContain: []string{`unknown command "state-comit" for "zqk system"`, "Did you mean this?", "state-commit"},
		},
		{
			name:        "typo suggests nearest hidden subcommand",
			args:        []string{"system", "repair-ca", "--help"},
			wantContain: []string{`unknown command "repair-ca" for "zqk system"`, "Did you mean this?", "repair-cas"},
		},
		{
			name:        "root-level unknown command with --help",
			args:        []string{"no-such-root-cmd", "--help"},
			wantContain: []string{`unknown command "no-such-root-cmd" for "zqk"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateUnknownSubcommand(buildTestCommandTree(), tc.args)
			if err == nil {
				t.Fatalf("expected error for args %v, got nil", tc.args)
			}
			for _, want := range tc.wantContain {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q missing expected substring %q", err.Error(), want)
				}
			}
		})
	}
}

func TestValidateUnknownSubcommand_AllowsValidInvocations(t *testing.T) {
	t.Parallel()
	root := buildTestCommandTree()

	validCases := [][]string{
		{},
		{"--help"},
		{"help"},
		{"help", "system"},
		{"help", "system", "check"},
		{"system"},
		{"system", "--help"},
		{"system", "-h"},
		{"system", "--allow-degraded", "--help"},
		{"system", "check"},
		{"system", "check", "--help"},
		{"system", "repair-cas", "--help"},
		{"do", "BLI-123", "--help"},
		{"__complete", "system", "no-such"},
	}

	for _, args := range validCases {
		if err := ValidateUnknownSubcommand(root, args); err != nil {
			t.Errorf("expected nil error for valid args %v, got: %v", args, err)
		}
	}
}

func TestValidateUnknownSubcommand_TypedError(t *testing.T) {
	t.Parallel()
	root := buildTestCommandTree()

	err := ValidateUnknownSubcommand(root, []string{"system", "chek", "--help"})
	var uErr *UnknownSubcommandError
	if !errors.As(err, &uErr) {
		t.Fatalf("expected *UnknownSubcommandError, got %T: %v", err, err)
	}
	if uErr.Command.CommandPath() != "zqk system" {
		t.Errorf("CommandPath = %q, want %q", uErr.Command.CommandPath(), "zqk system")
	}
	if uErr.Unknown != "chek" {
		t.Errorf("Unknown = %q, want %q", uErr.Unknown, "chek")
	}
	if len(uErr.Suggestions) == 0 || uErr.Suggestions[0] != "check" {
		t.Errorf("Suggestions = %v, want [check]", uErr.Suggestions)
	}
}
