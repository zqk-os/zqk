package steer

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/events"
	"github.com/zqk-os/zqk/pkg/paths"
	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	"github.com/zqk-os/zqk/pkg/vector"
)

// NewSteerCmd creates the 'zqk steer' command group.
func NewSteerCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewKernelSteerCommandBuilder(), &cobra.Command{
		RunE: runSteer,
	})

	cmd.AddCommand(NewResetCmd())
	return cmd
}

// NewResetCmd creates the 'zqk steer reset' subcommand.
func NewResetCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSteerResetCommandBuilder(), &cobra.Command{
		RunE: runSteerReset,
	})
}

func newSteerMetabolizer(loadRegistry bool) *steerpkg.Metabolizer {
	projectRoot := paths.ResolveProjectRoot(".")
	bus := events.GetDefaultBus()
	reg := vector.NewRegistry(projectRoot, bus)
	if loadRegistry {
		_ = reg.Load()
	}
	return steerpkg.NewMetabolizer(projectRoot, reg, bus)
}

func writeSteerStructured(cmd *cobra.Command, format string, payload any) (bool, error) {
	out := cmd.OutOrStdout()
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return true, err
		}
		fmt.Fprintln(out, string(data))
		return true, nil
	case "yaml", "yml":
		data, err := yaml.Marshal(payload)
		if err != nil {
			return true, err
		}
		fmt.Fprint(out, string(data))
		return true, nil
	default:
		return false, nil
	}
}

func runSteer(cmd *cobra.Command, args []string) error {
	metabolizer := newSteerMetabolizer(true)
	out := cmd.OutOrStdout()

	dryRun, _ := cmd.Flags().GetBool("dry-run")
	format, _ := cmd.Flags().GetString("format")

	if len(args) == 0 {
		st, err := metabolizer.LoadState()
		if err != nil || st == nil || len(st.ActiveOffsets) == 0 {
			fmt.Fprintln(out, "No active steering offsets currently applied.")
			fmt.Fprintf(out, "Usage: %s\n", paths.CLIUsage("steer", "<natural language intent>"))
			return nil
		}

		if handled, err := writeSteerStructured(cmd, format, st); handled {
			return err
		}

		fmt.Fprintln(out, "Active Steering State:")
		if st.LastIntent != "" {
			fmt.Fprintf(out, "  Last Intent: %q (applied %s)\n", st.LastIntent, st.LastAppliedAt.UTC().Format("2006-01-02 15:04:05 UTC"))
		}
		fmt.Fprintln(out, "  Active Offsets:")
		offsetKeys := make([]string, 0, len(st.ActiveOffsets))
		for k := range st.ActiveOffsets {
			offsetKeys = append(offsetKeys, k)
		}
		slices.Sort(offsetKeys)
		for _, k := range offsetKeys {
			fmt.Fprintf(out, "    • %s: %+.2f\n", k, st.ActiveOffsets[k])
		}
		return nil
	}

	intentText := strings.TrimSpace(args[0])
	if intentText == "" {
		return fmt.Errorf("steering intent cannot be blank. Usage: %s", paths.CLIUsage("steer", "<natural language intent>"))
	}

	if dryRun {
		parsed := steerpkg.ParseIntent(intentText)
		if handled, err := writeSteerStructured(cmd, format, parsed); handled {
			return err
		}

		fmt.Fprintf(out, "🔍 [Dry Run] Parsed Steering Intent: %q\n", intentText)
		fmt.Fprintf(out, "  Intensity:  %.1fx\n", parsed.Intensity)
		fmt.Fprintf(out, "  Direction:  %s\n", parsed.Direction)
		fmt.Fprintf(out, "  Dimensions: %v\n", parsed.Dimensions)
		fmt.Fprintf(out, "  Targets:    %v\n", parsed.TargetVectorIDs)
		return nil
	}

	outcome, err := metabolizer.Metabolize(cmd.Context(), intentText)
	if err != nil {
		return fmt.Errorf("applying steering: %w", err)
	}

	if handled, err := writeSteerStructured(cmd, format, outcome); handled {
		return err
	}

	fmt.Fprintf(out, "🎯 Steering Applied: %q\n", intentText)
	fmt.Fprintf(out, "  Intensity: %.1fx | Direction: %s\n", outcome.Intent.Intensity, outcome.Intent.Direction)
	if len(outcome.Adjustments) > 0 {
		fmt.Fprintln(out, "  Adjusted Vectors:")
		for _, adj := range outcome.Adjustments {
			fmt.Fprintf(out, "    • %s (%s): weight %.2f -> %.2f (%+.2f), rank %d -> %d\n",
				adj.VectorID, adj.Dimension, adj.OldWeight, adj.NewWeight, adj.WeightDelta, adj.OldRank, adj.NewRank)
		}
	}
	if len(outcome.SchedulerWeights) > 0 {
		fmt.Fprintln(out, "  Scheduler Queue Weights:")
		weightKeys := make([]string, 0, len(outcome.SchedulerWeights))
		for k := range outcome.SchedulerWeights {
			weightKeys = append(weightKeys, k)
		}
		slices.Sort(weightKeys)
		for _, k := range weightKeys {
			fmt.Fprintf(out, "    • %s: %.2f\n", k, outcome.SchedulerWeights[k])
		}
	}
	fmt.Fprintf(out, "✓ Dispatched event '%s'\n", steerpkg.EventSteeringApplied)
	return nil
}

func runSteerReset(cmd *cobra.Command, args []string) error {
	metabolizer := newSteerMetabolizer(false)

	format, _ := cmd.Flags().GetString("format")

	outcome, err := metabolizer.Reset(cmd.Context())
	if err != nil {
		return fmt.Errorf("resetting steering offsets: %w", err)
	}

	if handled, err := writeSteerStructured(cmd, format, outcome); handled {
		return err
	}

	out := cmd.OutOrStdout()
	fmt.Fprintln(out, "✓ Successfully reset all steering offsets and vector weights to kernel defaults.")
	fmt.Fprintf(out, "✓ Dispatched event '%s' (reset)\n", steerpkg.EventSteeringApplied)
	return nil
}
