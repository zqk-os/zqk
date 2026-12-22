package app

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func executeRootHelpCapture(t *testing.T, args ...string) string {
	t.Helper()
	root := NewRootCommand()

	// Ensure any previously mutated subcommand writers inherit root's buffer.
	for _, sub := range root.Commands() {
		sub.SetOut(nil)
		sub.SetErr(nil)
	}

	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs(args)
	t.Cleanup(func() {
		root.SetOut(os.Stdout)
		root.SetErr(os.Stderr)
		root.SetArgs(nil)
	})

	if err := root.Execute(); err != nil {
		t.Fatalf("root.Execute(%v) failed: %v\noutput:\n%s", args, err, buf.String())
	}
	return buf.String()
}

// TestHelpSurface_StaticFloor verifies the static floor for curated default
// top-level help (<= 25 visible commands across all four public groups) and
// complete command tree disclosure under `zqk help --all`.
func TestHelpSurface_StaticFloor(t *testing.T) {
	defaultOut := executeRootHelpCapture(t, "--help")
	defaultCmds := parseRenderedHelpCommandNames(defaultOut)
	if len(defaultCmds) == 0 {
		t.Fatalf("default --help rendered zero commands:\n%s", defaultOut)
	}
	if len(defaultCmds) > maxDefaultVisibleTopLevelCommands {
		t.Fatalf("default --help displayed %d visible commands, exceeding ceiling %d: %v",
			len(defaultCmds), maxDefaultVisibleTopLevelCommands, defaultCmds)
	}

	for _, header := range []string{
		"Getting Started:",
		"Everyday Commands:",
		"Integrations & Automation:",
		"Advanced Knowledge Kernel:",
	} {
		if !strings.Contains(defaultOut, header) {
			t.Errorf("default --help missing public group section %q", header)
		}
	}
	if !strings.Contains(defaultOut, "help --all") {
		t.Errorf("default --help missing progressive-disclosure hint for 'help --all'")
	}

	allOut := executeRootHelpCapture(t, "help", "--all")
	allCmds := parseRenderedHelpCommandNames(allOut)
	if len(allCmds) <= len(defaultCmds) {
		t.Fatalf("expected 'help --all' (%d commands) to expose more commands than default --help (%d commands)",
			len(allCmds), len(defaultCmds))
	}

	res, err := validateCuratedHelpSurface(NewRootCommand(), curatedTopLevelCommandNames, allCmds)
	if err != nil {
		t.Fatalf("validateCuratedHelpSurface failed: %v", err)
	}
	if res.DefaultVisibleCount > maxDefaultVisibleTopLevelCommands {
		t.Fatalf("validated default visible count %d exceeds %d", res.DefaultVisibleCount, maxDefaultVisibleTopLevelCommands)
	}
	for _, gid := range publicTopLevelGroupIDs {
		if res.GroupCounts[gid] < 1 {
			t.Errorf("public group %q has %d curated commands, want >= 1", gid, res.GroupCounts[gid])
		}
	}
}

// TestHelpSurface_OperationalProof verifies that default `zqk --help`,
// `zqk help`, `zqk help --all`, `zqk --help --all`, `zqk help <cmd>`, and direct
// `zqk <cmd> --help` all work cleanly for both curated and non-curated commands.
func TestHelpSurface_OperationalProof(t *testing.T) {
	t.Run("default_help_and_subcommand_parity", func(t *testing.T) {
		flagHelp := executeRootHelpCapture(t, "--help")
		subHelp := executeRootHelpCapture(t, "help")
		if flagHelp != subHelp {
			t.Errorf("'zqk --help' and 'zqk help' produced different output")
		}
		if count := len(parseRenderedHelpCommandNames(subHelp)); count > maxDefaultVisibleTopLevelCommands {
			t.Errorf("'zqk help' showed %d commands, want <= %d", count, maxDefaultVisibleTopLevelCommands)
		}
	})

	t.Run("help_all_flag_variants_match", func(t *testing.T) {
		subAll := executeRootHelpCapture(t, "help", "--all")
		flagAll := executeRootHelpCapture(t, "--help", "--all")
		if subAll != flagAll {
			t.Errorf("'zqk help --all' and 'zqk --help --all' produced different output")
		}
		// Subsequent default call must return to curated mode (no leaked --all state).
		afterOut := executeRootHelpCapture(t, "--help")
		if count := len(parseRenderedHelpCommandNames(afterOut)); count > maxDefaultVisibleTopLevelCommands {
			t.Errorf("default --help after --all leaked full surface (%d commands)", count)
		}
	})

	t.Run("curated_and_non_curated_commands_directly_accessible", func(t *testing.T) {
		cases := []struct {
			name        string
			wantSnippet string
		}{
			// Curated commands
			{name: "init", wantSnippet: "init"},
			{name: "onboard", wantSnippet: "onboard"},
			{name: "object", wantSnippet: "object"},
			{name: "docman", wantSnippet: "docman"},
			// Non-curated commands that must remain directly executable and discoverable
			{name: "convergence", wantSnippet: "convergence"},
			{name: "vector", wantSnippet: "vector"},
			{name: "router", wantSnippet: "router"},
			{name: "keystore", wantSnippet: "keystore"},
			{name: "eval", wantSnippet: "eval"},
		}
		for _, tc := range cases {
			directOut := executeRootHelpCapture(t, tc.name, "--help")
			if !strings.Contains(directOut, tc.wantSnippet) {
				t.Errorf("direct '%s --help' missing %q", tc.name, tc.wantSnippet)
			}
			viaHelpOut := executeRootHelpCapture(t, "help", tc.name)
			if !strings.Contains(viaHelpOut, tc.wantSnippet) {
				t.Errorf("'help %s' missing %q", tc.name, tc.wantSnippet)
			}
		}
	})
}

func buildSyntheticRootForHelpSurfaceTest(cmdCount int) (*cobra.Command, []string) {
	root := &cobra.Command{Use: "zqk"}
	for _, gid := range publicTopLevelGroupIDs {
		root.AddGroup(&cobra.Group{ID: gid, Title: gid + ":"})
	}
	names := make([]string, 0, cmdCount)
	for i := 0; i < cmdCount; i++ {
		name := fmt.Sprintf("cmd-%02d", i)
		gid := publicTopLevelGroupIDs[i%len(publicTopLevelGroupIDs)]
		root.AddCommand(&cobra.Command{
			Use:     name,
			Short:   "Synthetic test command",
			GroupID: gid,
			RunE:    func(_ *cobra.Command, _ []string) error { return nil },
		})
		names = append(names, name)
	}
	configureCuratedHelpSurface(root)
	return root, names
}

// TestHelpSurface_NegativeBoundaries proves fail-closed validation when the
// curated count exceeds 25, when the allowlist references an unknown command,
// or when any registered non-hidden command is dropped from `help --all`.
func TestHelpSurface_NegativeBoundaries(t *testing.T) {
	t.Run("rejects_curated_count_above_25", func(t *testing.T) {
		root, allNames := buildSyntheticRootForHelpSurfaceTest(30)
		// 26 curated commands (+ help = 27) must fail closed.
		oversizedAllowlist := allNames[:26]
		_, err := validateCuratedHelpSurface(root, oversizedAllowlist, allNames)
		if err == nil {
			t.Fatalf("expected error when curated count exceeds %d, got nil", maxDefaultVisibleTopLevelCommands)
		}
		if !strings.Contains(err.Error(), "exceeds maximum allowed") {
			t.Errorf("unexpected error message: %v", err)
		}
	})

	t.Run("rejects_unknown_curated_command", func(t *testing.T) {
		root, allNames := buildSyntheticRootForHelpSurfaceTest(8)
		badAllowlist := append([]string{"nonexistent-cmd"}, allNames[:4]...)
		_, err := validateCuratedHelpSurface(root, badAllowlist, allNames)
		if err == nil {
			t.Fatalf("expected error for unregistered command in allowlist, got nil")
		}
		if !strings.Contains(err.Error(), "unregistered or hidden") {
			t.Errorf("unexpected error message: %v", err)
		}
	})

	t.Run("rejects_dropped_command_in_help_all", func(t *testing.T) {
		root, allNames := buildSyntheticRootForHelpSurfaceTest(8)
		allowlist := allNames[:4]
		incompleteAll := allNames[:len(allNames)-1]
		_, err := validateCuratedHelpSurface(root, allowlist, incompleteAll)
		if err == nil {
			t.Fatalf("expected error when registered non-hidden command is dropped from help --all, got nil")
		}
		if !strings.Contains(err.Error(), "omitted from help --all") {
			t.Errorf("unexpected error message: %v", err)
		}
	})

	t.Run("rejects_empty_public_group", func(t *testing.T) {
		root, allNames := buildSyntheticRootForHelpSurfaceTest(8)
		// Only pick commands from first 3 groups, leaving 'advanced' empty.
		missingGroupAllowlist := []string{allNames[0], allNames[1], allNames[2]}
		_, err := validateCuratedHelpSurface(root, missingGroupAllowlist, allNames)
		if err == nil {
			t.Fatalf("expected error when a public help group has zero curated commands, got nil")
		}
		if !strings.Contains(err.Error(), "has zero curated commands") {
			t.Errorf("unexpected error message: %v", err)
		}
	})
}
