package vector

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/events"
	"github.com/zqk-os/zqk/pkg/paths"
	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	"github.com/zqk-os/zqk/pkg/strutil"
	vectorpkg "github.com/zqk-os/zqk/pkg/vector"
)

// NewVectorCmd creates the 'zqk vector' command suite.
func NewVectorCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewVectorCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVectorList(cmd, args)
		},
	})

	cmd.AddCommand(NewListCmd())
	cmd.AddCommand(NewEvaluateCmd())
	cmd.AddCommand(NewSteerCmd())
	return cmd
}

// NewListCmd creates the 'zqk vector list' command.
func NewListCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewVectorListCommandBuilder(), &cobra.Command{
		RunE: runVectorList,
	})
}

// NewEvaluateCmd creates the 'zqk vector evaluate' command.
func NewEvaluateCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewVectorEvaluateCommandBuilder(), &cobra.Command{
		RunE: runVectorEvaluate,
	})
}

// NewSteerCmd creates the 'zqk vector steer' command.
func NewSteerCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewVectorSteerCommandBuilder(), &cobra.Command{
		RunE: runVectorSteer,
	})
}

func getRegistry(projectRoot string) *vectorpkg.Registry {
	bus := events.GetDefaultBus()
	reg := vectorpkg.NewRegistry(projectRoot, bus)
	if err := reg.Load(); err != nil {
		return reg
	}
	return reg
}

func getStringFlag(cmd *cobra.Command, name string) string {
	val, err := cmd.Flags().GetString(name)
	if err != nil {
		return ""
	}
	return val
}

func validateVectorFormat(format, subcmd string) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "table", "text", "json", "yaml", "yml":
		return nil
	default:
		return fmt.Errorf("unsupported format %q: supported formats are table, text, json, yaml. Try: %s",
			format, paths.CLIUsage("vector", subcmd, "--format", "json"))
	}
}

func writeVectorStructured(cmd *cobra.Command, format string, payload any) (bool, error) {
	out := cmd.OutOrStdout()
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "table", "text":
		return false, nil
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
		return true, validateVectorFormat(format, "list")
	}
}

func runVectorList(cmd *cobra.Command, args []string) error {
	prioritized := cli.OptionalBoolFlag(cmd, "prioritized")
	format := getStringFlag(cmd, "format")
	if err := validateVectorFormat(format, "list"); err != nil {
		return err
	}

	projectRoot := paths.ResolveProjectRoot(".")
	reg := getRegistry(projectRoot)
	vectors := reg.List(prioritized)

	if handled, err := writeVectorStructured(cmd, format, vectors); handled {
		return err
	}

	writeVectorListTable(cmd.OutOrStdout(), vectors, loadActiveSteeringOffsets(projectRoot, reg))
	return nil
}

func writeVectorListTable(out io.Writer, vectors []vectorpkg.Vector, activeOffsets map[string]float64) {
	rows := make([][]string, len(vectors))
	for i, v := range vectors {
		scoreStr := "-"
		if !v.LastEvaluated.IsZero() || v.CurrentScore > 0 {
			scoreStr = fmt.Sprintf("%.2f", v.CurrentScore)
		}
		offsetStr := fmt.Sprintf("%+.2f", round2(activeOffsets[v.ID]))
		rows[i] = []string{v.ID, string(v.Dimension), strconv.Itoa(v.PriorityRank), fmt.Sprintf("%.2f", v.Weight),
			fmt.Sprintf("%.2f", v.Threshold), scoreStr, offsetStr, strings.ToUpper(v.Status)}
	}
	fmt.Fprint(out, strutil.Table{
		Headers:         vectorListHeaders,
		HeaderRule:      "─",
		HeaderRuleWidth: vectorListRuleWidth,
		Rows:            rows,
		Separator:       strutil.NarrowColumnSeparator,
		Widths:          vectorListWidths,
	}.String())
}

const vectorListRuleWidth = 92

var (
	vectorListHeaders = []string{"VECTOR ID", "DIMENSION", "RANK", "WEIGHT", "THRESHOLD", "SCORE", "OFFSET", "STATUS"}
	vectorListWidths  = []int{18, 14, 6, 8, 10, 8, 8}
)

func evaluateTargetVectors(
	cmd *cobra.Command,
	reg *vectorpkg.Registry,
	args []string,
	all bool,
) ([]vectorpkg.EvaluationResult, error) {
	if len(args) > 1 {
		return nil, fmt.Errorf("expected at most 1 vector ID argument, got %d. Usage: %s",
			len(args), paths.CLIUsage("vector", "evaluate", "[vector-id|--all]"))
	}
	if len(args) == 1 {
		targetID := strings.TrimSpace(args[0])
		if targetID == "" {
			return nil, fmt.Errorf("vector ID must not be empty. Usage: %s",
				paths.CLIUsage("vector", "evaluate", "<vector-id>"))
		}
		if all {
			return nil, fmt.Errorf("cannot specify both a vector ID (%q) and --all. Usage: %s",
				targetID, paths.CLIUsage("vector", "evaluate", "--all"))
		}
		res, err := reg.EvaluateByID(cmd.Context(), targetID)
		if err != nil {
			return nil, fmt.Errorf("evaluating vector %q: %w. Run '%s' to see available vector IDs",
				targetID, err, paths.CLIUsage("vector", "list"))
		}
		return []vectorpkg.EvaluationResult{res}, nil
	}
	results, err := reg.Evaluate(cmd.Context(), all)
	if err != nil {
		return nil, fmt.Errorf("evaluating vectors: %w", err)
	}
	return results, nil
}

func runVectorEvaluate(cmd *cobra.Command, args []string) error {
	all := cli.OptionalBoolFlag(cmd, "all")
	format := getStringFlag(cmd, "format")
	if err := validateVectorFormat(format, "evaluate"); err != nil {
		return err
	}

	projectRoot := paths.ResolveProjectRoot(".")
	reg := getRegistry(projectRoot)
	results, err := evaluateTargetVectors(cmd, reg, args, all)
	if err != nil {
		return err
	}

	activeOffsets := loadActiveSteeringOffsets(projectRoot, reg)
	payload, entries, breachedIDs, overallScore := buildEvaluationPayload(reg, results, activeOffsets)
	if handled, err := writeVectorStructured(cmd, format, payload); handled {
		return err
	}

	renderEvaluationText(cmd.OutOrStdout(), entries, breachedIDs, overallScore)
	return nil
}

func parseExplicitSteerDelta(input string) (vectorpkg.VectorSteerDelta, error) {
	sep := "="
	if !strings.Contains(input, "=") {
		sep = ":"
	}
	parts := strings.SplitN(input, sep, 2)
	target := strings.TrimSpace(parts[0])
	valStr := strings.TrimSpace(parts[1])
	if target == "" {
		return vectorpkg.VectorSteerDelta{}, fmt.Errorf("invalid steering directive %q: missing target vector. Usage: %s",
			input, paths.CLIUsage("vector", "steer", "VEC-SECURITY=+0.1"))
	}

	targetID := target
	if !strings.HasPrefix(targetID, "VEC-") {
		targetID = "VEC-" + strings.ToUpper(targetID)
	}

	delta := vectorpkg.VectorSteerDelta{
		VectorID: targetID,
		Reason:   fmt.Sprintf("explicit directive: %s", input),
	}

	if strings.HasPrefix(valStr, "+") || strings.HasPrefix(valStr, "-") {
		v, err := strconv.ParseFloat(valStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return vectorpkg.VectorSteerDelta{}, fmt.Errorf("invalid delta value %q: must be a finite number. Usage: %s",
				valStr, paths.CLIUsage("vector", "steer", "VEC-SECURITY=+0.1"))
		}
		delta.WeightDelta = &v
		return delta, nil
	}

	v, err := strconv.ParseFloat(valStr, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return vectorpkg.VectorSteerDelta{}, fmt.Errorf("invalid weight value %q: must be a finite number. Usage: %s",
			valStr, paths.CLIUsage("vector", "steer", "VEC-SECURITY:0.85"))
	}
	delta.NewWeight = &v
	return delta, nil
}

func parseSteerDirective(input string) (vectorpkg.VectorSteerDelta, error) {
	if strings.Contains(input, "=") || strings.Contains(input, ":") {
		return parseExplicitSteerDelta(input)
	}

	intent := steerpkg.ParseIntent(input)
	if len(intent.TargetVectorIDs) == 0 || len(intent.ExtractedKeywords) == 0 {
		return vectorpkg.VectorSteerDelta{}, fmt.Errorf("could not identify target vector in %q: specify a vector ID or dimension keyword. Usage: %s",
			input, paths.CLIUsage("vector", "steer", "VEC-SECURITY=+0.1"))
	}

	sign := 1.0
	if intent.Direction == "reduce" {
		sign = -1.0
	}
	wDelta := 0.10 * intent.Intensity * sign
	rDelta := int(math.Round(5.0 * intent.Intensity * sign))
	return vectorpkg.VectorSteerDelta{
		VectorID:    intent.TargetVectorIDs[0],
		Reason:      input,
		WeightDelta: &wDelta,
		RankDelta:   &rDelta,
	}, nil
}

func runVectorSteer(cmd *cobra.Command, args []string) error {
	format := getStringFlag(cmd, "format")
	if err := validateVectorFormat(format, "steer"); err != nil {
		return err
	}
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return fmt.Errorf("steering directive required. Usage: %s",
			paths.CLIUsage("vector", "steer", "<natural language or delta>"))
	}

	input := strings.TrimSpace(args[0])
	delta, err := parseSteerDirective(input)
	if err != nil {
		return err
	}

	reg := getRegistry(paths.ResolveProjectRoot("."))
	vec, err := reg.Steer(cmd.Context(), delta)
	if err != nil {
		return fmt.Errorf("steering vector %q: %w. Run '%s' to see available vector IDs",
			delta.VectorID, err, paths.CLIUsage("vector", "list"))
	}

	if err := reg.Save(); err != nil {
		return fmt.Errorf("saving vector registry: %w", err)
	}

	if handled, err := writeVectorStructured(cmd, format, vec); handled {
		return err
	}

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "🎯 Vector Steered Successfully: %s\n", vec.ID)
	fmt.Fprintf(out, "  Dimension:     %s\n", vec.Dimension)
	fmt.Fprintf(out, "  New Weight:    %.2f\n", vec.Weight)
	fmt.Fprintf(out, "  Priority Rank: %d\n", vec.PriorityRank)
	fmt.Fprintf(out, "  Threshold:     %.2f\n", vec.Threshold)
	fmt.Fprintf(out, strutil.GlyphSuccess+" Dispatched event '%s'\n", vectorpkg.EventVectorSteered)
	return nil
}
