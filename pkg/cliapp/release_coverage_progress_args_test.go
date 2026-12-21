package cli

import (
	"reflect"
	"testing"

	"github.com/spf13/cobra"
)

func TestReleaseCoverageProgressHeartbeatLabel(t *testing.T) {
	cases := map[string]string{
		"scheduler_start": "Scheduler daemon running",
		"mcp_serve":       "MCP server running",
		"object_list":     "Operation in progress: object_list",
	}
	for operation, want := range cases {
		if got := progressHeartbeatLabel(operation); got != want {
			t.Errorf("progressHeartbeatLabel(%q) = %q, want %q", operation, got, want)
		}
	}

	state := &progressState{}
	state.set("loading", "reading objects")
	stage, message := state.get()
	if stage != "loading" || message != "reading objects" {
		t.Fatalf("progress state = (%q, %q)", stage, message)
	}
}

func TestReleaseCoverageExtractPositionalArgs(t *testing.T) {
	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().String("format", "text", "output format")
	root.PersistentFlags().StringP("profile", "p", "", "profile")
	cmd := &cobra.Command{Use: "object"}
	cmd.Flags().Bool("verbose", false, "verbose")
	cmd.Flags().StringP("kind", "k", "", "kind")
	root.AddCommand(cmd)

	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"plain", []string{"list", "BLI-1"}, []string{"list", "BLI-1"}},
		{"long flag with value", []string{"--kind", "goal", "list"}, []string{"list"}},
		{"long flag equals", []string{"--kind=goal", "list"}, []string{"list"}},
		{"short flag with value", []string{"-k", "goal", "get"}, []string{"get"}},
		{"boolean flag", []string{"--verbose", "list"}, []string{"list"}},
		{"inherited flag", []string{"--format", "json", "-p", "ai", "list"}, []string{"list"}},
		{"help flags", []string{"--help", "-h", "list"}, []string{"list"}},
		{"terminator", []string{"list", "--", "--kind", "goal"}, []string{"list", "--kind", "goal"}},
		{"unknown flag", []string{"--unknown", "value"}, []string{"value"}},
	}
	for _, tc := range cases {
		got := extractPositionalArgs(cmd, tc.args)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: extractPositionalArgs(%v) = %v, want %v", tc.name, tc.args, got, tc.want)
		}
	}
}
