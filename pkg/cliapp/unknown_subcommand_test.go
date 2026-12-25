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
	sysValidate := &cobra.Command{
		Use:  "validate [object-id]",
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	sys.AddCommand(check, stateCommit, hiddenRepair, sysValidate)

	topValidate := &cobra.Command{Use: "validate"}
	validateAgent := &cobra.Command{
		Use:  "agent",
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	topValidate.AddCommand(validateAgent)

	doCmd := &cobra.Command{
		Use:  "do",
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	doSub := &cobra.Command{
		Use:  "status",
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	doCmd.AddCommand(doSub)

	root.AddCommand(sys, topValidate, doCmd)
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
		{
			name:        "runnable system validate with unknown subcommand and --help",
			args:        []string{"system", "validate", "no-such-thing", "--help"},
			wantContain: []string{`unknown command "no-such-thing" for "zqk system validate"`},
		},
		{
			name:        "runnable system validate with unknown subcommand and -h",
			args:        []string{"system", "validate", "no-such-thing", "-h"},
			wantContain: []string{`unknown command "no-such-thing" for "zqk system validate"`},
		},
		{
			name:        "runnable system validate via help command",
			args:        []string{"help", "system", "validate", "no-such-thing"},
			wantContain: []string{`unknown command "no-such-thing" for "zqk system validate"`},
		},
		{
			name:        "system validate agent --help suggests top-level zqk validate agent",
			args:        []string{"system", "validate", "agent", "--help"},
			wantContain: []string{`unknown command "agent" for "zqk system validate"`, "Did you mean this?", "zqk validate agent"},
		},
		{
			name:        "runnable command with positional token and --help",
			args:        []string{"do", "BLI-123", "--help"},
			wantContain: []string{`unknown command "BLI-123" for "zqk do"`},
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
		{"system", "validate", "--help"},
		{"system", "validate", "-h"},
		{"system", "validate", "BLI-123"},
		{"system", "validate", "--", "--help"},
		{"help", "system", "validate"},
		{"validate", "agent", "--help"},
		{"do", "--help"},
		{"do", "BLI-123"},
		{"do", "status", "--help"},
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
