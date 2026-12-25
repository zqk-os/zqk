package router

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	routerpkg "github.com/zqk-os/zqk/pkg/router"
)

// NewRouterCmd creates the 'zqk router' command group for evaluating and inspecting the L7 gradient router.
func NewRouterCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Universal tool and model gradient router daemon and evaluator",
		"Evaluates tool invocations, shell commands, and model requests through the L7 gradient router pipeline.",
		"",
		"Ensures token budgeting, in-repo interception, AST optimization, and graceful fallback.",
	).
		AddExample("Evaluate a command route", paths.CLIUsage("router", "eval", "--", "grep -rn 'foo' pkg/")).
		AddExample("Evaluate route with token budget", paths.CLIUsage("router", "eval", "--token-budget", "1500", "--", "grep 'foo' pkg/")).
		AddExample("View router runtime statistics", paths.CLIUsage("router", "stats"))

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewRouterCommandBuilder(), &cobra.Command{
		Use:   "router",
		Short: "Universal tool and model gradient router",
		Long:  "Universal tool and model gradient router daemon and evaluator for L7 token budgeting and dispatch.",
	})

	helpBuilder.ApplyToCommand(cmd)

	cmd.AddCommand(newEvalCmd())
	cmd.AddCommand(newStatsCmd())

	cliapp.RequireNoSessionOrStorage(cmd)

	return cmd
}

func newEvalCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewRouterEvalCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := process.CheckContextActivity(cmd.Context()); err != nil {
				return err
			}

			var flags clipkg.FlagBag
			tokenBudget := flags.Int(cmd, "token-budget")
			format := flags.String(cmd, "format")
			cwd := flags.String(cmd, "cwd")
			explain := flags.Bool(cmd, "explain")
			if err := flags.Err(); err != nil {
				return err
			}

			cmdLine := strings.Join(args, " ")
			gr := routerpkg.NewGradientRouter(nil, nil)

			var rendered bytes.Buffer
			if explain {
				projectRoot := ""
				if cwd != "" {
					projectRoot = paths.ResolveProjectRoot(cwd)
				}
				explainRes := gr.Explain(cmd.Context(), cmdLine, cwd, projectRoot)
				if err := renderExplainResult(&rendered, explainRes, format); err != nil {
					return err
				}
			} else {
				req := &routerpkg.RouteRequest{
					CommandLine: cmdLine,
					TokenBudget: tokenBudget,
					Cwd:         cwd,
				}
				decision, err := gr.Route(cmd.Context(), req)
				if err != nil {
					return errfmt.Errorf("router eval failed: %w", err)
				}
				if err := renderRouteDecision(&rendered, decision, format); err != nil {
					return err
				}
			}

			return writeRenderedOutput(cmd, rendered.Bytes())
		},
	})

	return cmd
}

func renderRouteDecision(rendered *bytes.Buffer, decision *routerpkg.RouteDecision, format string) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text", "table":
		fmt.Fprintf(rendered, "Action:     %s\n", decision.Action)
		fmt.Fprintf(rendered, "Target:     %s\n", decision.TargetTool)
		fmt.Fprintf(rendered, "Intercept:  %t\n", decision.Intercepted)
		fmt.Fprintf(rendered, "Bypassed:   %t\n", decision.Bypassed)
		fmt.Fprintf(rendered, "Fallback:   %t\n", decision.Fallback)
		if decision.Reason != "" {
			fmt.Fprintf(rendered, "Reason:     %s\n", decision.Reason)
		}
		if decision.RewrittenCommand != "" {
			fmt.Fprintf(rendered, "Rewritten:  %s\n", decision.RewrittenCommand)
		}
		if decision.MatchedRuleID != "" {
			fmt.Fprintf(rendered, "Rule:       %s\n", decision.MatchedRuleID)
		}
		if decision.ForbiddenRaw {
			fmt.Fprintf(rendered, "Forbidden:  true\n")
		}
		if decision.Note != "" {
			fmt.Fprintf(rendered, "Note:       %s\n", decision.Note)
		}
		fmt.Fprintf(rendered, "Stage:      %s\n", decision.Stage)
		fmt.Fprintf(rendered, "Tokens:     %d\n", decision.TokenBudget)
		return nil
	case "json":
		enc := json.NewEncoder(rendered)
		enc.SetIndent("", "  ")
		return enc.Encode(decision)
	case "yaml", "yml":
		data, err := yaml.Marshal(decision)
		if err != nil {
			return err
		}
		rendered.Write(data)
		return nil
	default:
		return errfmt.Errorf("unsupported format %q: supported formats are text, table, json, yaml", format)
	}
}

func renderExplainResult(rendered *bytes.Buffer, res *routerpkg.ExplainResult, format string) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text", "table":
		fmt.Fprintf(rendered, "Query:      %s\n", res.Query)
		fmt.Fprintf(rendered, "Kind:       %s\n", res.InputKind)
		fmt.Fprintf(rendered, "Equivalent: %t\n", res.HasEquivalent)
		if res.SuggestedCommand != "" {
			fmt.Fprintf(rendered, "Suggested:  %s\n", res.SuggestedCommand)
		}
		if res.RewriteTemplate != "" {
			fmt.Fprintf(rendered, "Template:   %s\n", res.RewriteTemplate)
		}
		if res.ForbiddenRaw {
			fmt.Fprintf(rendered, "Forbidden:  true\n")
		}
		if res.Rationale != "" {
			fmt.Fprintf(rendered, "Rationale:  %s\n", res.Rationale)
		}
		if len(res.MatchedRules) > 0 {
			fmt.Fprintf(rendered, "Matched Rules:\n")
			for _, rule := range res.MatchedRules {
				fmt.Fprintf(rendered, "  - %s (%s): %s\n", rule.ID, rule.ZQKCommand, rule.Summary)
			}
		}
		return nil
	case "json":
		enc := json.NewEncoder(rendered)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	case "yaml", "yml":
		data, err := yaml.Marshal(res)
		if err != nil {
			return err
		}
		rendered.Write(data)
		return nil
	default:
		return errfmt.Errorf("unsupported format %q: supported formats are text, table, json, yaml", format)
	}
}

func newStatsCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewRouterStatsCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := process.CheckContextActivityAndFormat(cmd.Context(), cmd.Flags())
			if err != nil {
				return err
			}

			gr := routerpkg.NewGradientRouter(nil, nil)
			stats := gr.Stats()
			if root := paths.ResolveProjectRoot("."); root != "" {
				if persisted, err := routerpkg.SummarizeDecisions(root); err == nil && persisted.RouteRequestsTotal > 0 {
					stats.ToolCallsTotal += persisted.ToolCallsTotal
					stats.ToolCallsIntercepted += persisted.ToolCallsIntercepted
					stats.ToolCallsPassthrough += persisted.ToolCallsPassthrough
					stats.FallbackEventsTotal += persisted.FallbackEventsTotal
					stats.RouteRequestsTotal += persisted.RouteRequestsTotal
					for k, v := range persisted.RoutesChosen {
						stats.RoutesChosen[k] += v
					}
					for k, v := range persisted.BypassReasons {
						stats.BypassReasons[k] += v
					}
					if len(persisted.CommandWords) > 0 {
						if stats.CommandWords == nil {
							stats.CommandWords = make(map[string]uint64, len(persisted.CommandWords))
						}
						for k, v := range persisted.CommandWords {
							stats.CommandWords[k] += v
						}
					}
					stats.FallenThroughCommands = persisted.FallenThroughCommands
					stats.SequenceSuggestions = persisted.SequenceSuggestions
				}
			}

			var rendered bytes.Buffer
			switch strings.ToLower(strings.TrimSpace(format)) {
			case "text", "table":
				renderStatsTable(&rendered, stats)
			case "yaml", "yml":
				data, err := yaml.Marshal(stats)
				if err != nil {
					return err
				}
				rendered.Write(data)
			case "", "json":
				enc := json.NewEncoder(&rendered)
				enc.SetIndent("", "  ")
				if err := enc.Encode(stats); err != nil {
					return err
				}
			default:
				return errfmt.Errorf("unsupported format %q: supported formats are text, table, json, yaml", format)
			}

			return writeRenderedOutput(cmd, rendered.Bytes())
		},
	})

	return cmd
}

func renderStatsTable(out *bytes.Buffer, stats routerpkg.RouterStats) {
	fmt.Fprintf(out, "Model Requests:  %d\n", stats.ModelRequestsTotal)
	fmt.Fprintf(out, "Tool Calls:      %d\n", stats.ToolCallsTotal)
	fmt.Fprintf(out, "Intercepted:     %d\n", stats.ToolCallsIntercepted)
	fmt.Fprintf(out, "Passthrough:     %d\n", stats.ToolCallsPassthrough)
	fmt.Fprintf(out, "Fallback Events: %d\n", stats.FallbackEventsTotal)
	fmt.Fprintf(out, "Route Requests:  %d\n", stats.RouteRequestsTotal)

	if len(stats.FallenThroughCommands) > 0 {
		fmt.Fprintf(out, "\nFallen-Through Commands:\n")
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "COMMAND\tCOUNT\tSUGGESTED ZQK COMMAND")
		for _, item := range stats.FallenThroughCommands {
			fmt.Fprintf(tw, "%s\t%d\t%s\n", item.CommandWord, item.Count, item.SuggestedCommand)
		}
		if flushErr := tw.Flush(); flushErr != nil {
			logging.LogSwallowedError(flushErr)
		}
	}

	if len(stats.SequenceSuggestions) > 0 {
		fmt.Fprintf(out, "\nDetected Command Sequences:\n")
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "SEQUENCE\tCOUNT\tSUGGESTED ZQK COMMAND\tPATTERN")
		for _, seq := range stats.SequenceSuggestions {
			fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", strings.Join(seq.ObservedSequence, " -> "), seq.Occurrences, seq.SuggestedCommand, seq.Pattern)
		}
		if flushErr := tw.Flush(); flushErr != nil {
			logging.LogSwallowedError(flushErr)
		}
	}
}

func writeRenderedOutput(cmd *cobra.Command, data []byte) error {
	if outPath := cliapp.GetOutputPath(cmd); outPath != "" && outPath != "-" {
		return cliapp.WriteSafeOutputFile(cmd, outPath, data, paths.FilePerm600)
	}
	_, err := cmd.OutOrStdout().Write(data)
	return err
}
