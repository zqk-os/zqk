package router

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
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

	cliapp.RequireSession(cmd, false)
	cliapp.RequireStorage(cmd, false)

	return cmd
}

func newEvalCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewRouterEvalCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			process.TouchMeaningfulActivity()

			tokenBudget, _ := cmd.Flags().GetInt("token-budget")
			format, _ := cmd.Flags().GetString("format")
			cwd, _ := cmd.Flags().GetString("cwd")

			cmdLine := strings.Join(args, " ")
			gr := routerpkg.NewGradientRouter(nil, nil)

			req := &routerpkg.RouteRequest{
				CommandLine: cmdLine,
				TokenBudget: tokenBudget,
				Cwd:         cwd,
			}

			decision, err := gr.Route(cmd.Context(), req)
			if err != nil {
				return errfmt.Errorf("router eval failed: %w", err)
			}

			var rendered bytes.Buffer
			switch strings.ToLower(strings.TrimSpace(format)) {
			case "", "text", "table":
				fmt.Fprintf(&rendered, "Action:     %s\n", decision.Action)
				fmt.Fprintf(&rendered, "Target:     %s\n", decision.TargetTool)
				fmt.Fprintf(&rendered, "Intercept:  %t\n", decision.Intercepted)
				fmt.Fprintf(&rendered, "Bypassed:   %t\n", decision.Bypassed)
				fmt.Fprintf(&rendered, "Fallback:   %t\n", decision.Fallback)
				if decision.Reason != "" {
					fmt.Fprintf(&rendered, "Reason:     %s\n", decision.Reason)
				}
				if decision.RewrittenCommand != "" {
					fmt.Fprintf(&rendered, "Rewritten:  %s\n", decision.RewrittenCommand)
				}
				fmt.Fprintf(&rendered, "Stage:      %s\n", decision.Stage)
				fmt.Fprintf(&rendered, "Tokens:     %d\n", decision.TokenBudget)
			case "json":
				enc := json.NewEncoder(&rendered)
				enc.SetIndent("", "  ")
				if err := enc.Encode(decision); err != nil {
					return err
				}
			case "yaml", "yml":
				data, err := yaml.Marshal(decision)
				if err != nil {
					return err
				}
				rendered.Write(data)
			default:
				return errfmt.Errorf("unsupported format %q: supported formats are text, table, json, yaml", format)
			}

			if outPath := cliapp.GetOutputPath(cmd); outPath != "" && outPath != "-" {
				return cliapp.WriteSafeOutputFile(cmd, outPath, rendered.Bytes(), paths.FilePerm600)
			}
			_, err = cmd.OutOrStdout().Write(rendered.Bytes())
			return err
		},
	})

	return cmd
}

func newStatsCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewRouterStatsCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			process.TouchMeaningfulActivity()

			format, _ := cmd.Flags().GetString("format")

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
				}
			}

			switch strings.ToLower(strings.TrimSpace(format)) {
			case "text":
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "Model Requests:  %d\n", stats.ModelRequestsTotal)
				fmt.Fprintf(out, "Tool Calls:      %d\n", stats.ToolCallsTotal)
				fmt.Fprintf(out, "Intercepted:     %d\n", stats.ToolCallsIntercepted)
				fmt.Fprintf(out, "Passthrough:     %d\n", stats.ToolCallsPassthrough)
				fmt.Fprintf(out, "Fallback Events: %d\n", stats.FallbackEventsTotal)
				fmt.Fprintf(out, "Route Requests:  %d\n", stats.RouteRequestsTotal)
				return nil
			case "yaml":
				data, err := yaml.Marshal(stats)
				if err != nil {
					return err
				}
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}

			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(stats)
		},
	})

	return cmd
}
