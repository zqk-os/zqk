package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

// NewEvalCmd creates the root 'eval' command suite.
func NewEvalCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewEvalCommandBuilder(), &cobra.Command{})

	cmd.AddCommand(newRunCmd())
	cmd.AddCommand(newValidateCmd())
	cmd.AddCommand(newMatrixCmd())
	cmd.AddCommand(newLLMScrutinyCmd())
	cmd.AddCommand(newParityCmd())
	cmd.AddCommand(newReduceCmd())
	cmd.AddCommand(newHarnessCmd())

	return cmd
}

func resolveOptionalProjectRoot(cmd *cobra.Command) string {
	root, projRootErr := cliapp.ResolveCommandProjectRoot(cmd)
	if projRootErr != nil || root == "" {
		root = cliapp.ResolveProjectRoot(".")
	}
	if root != "" && !paths.IsValidProjectRoot(root) {
		return ""
	}
	return root
}

func resolveRoot(cmd *cobra.Command) string {
	root, projRootErr := cliapp.ResolveCommandProjectRoot(cmd)
	if projRootErr != nil || root == "" {
		root = cliapp.ResolveProjectRoot(".")
	}
	if root == "" {
		root = "."
	}
	return root
}

func newRunCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewEvalRunCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			root := resolveRoot(cmd)
			tmplFlag, tmplErr := cmd.Flags().GetString("template")
			targetFlag, targetErr := cmd.Flags().GetString("target")
			autoMint, autoMintErr := cmd.Flags().GetBool("auto-mint")
			outputJSON, jsonErr := cmd.Flags().GetBool("json")
			if tmplErr != nil || targetErr != nil || autoMintErr != nil || jsonErr != nil {
				return errfmt.Errorf("failed to parse evaluation flags")
			}
			formatNorm := resolveOutputFormat(cmd, outputJSON)

			if strings.TrimSpace(tmplFlag) == "" {
				return errfmt.Errorf("--template is required")
			}

			// Resolve template path (direct file or under .zqk/eval/templates/)
			tmplPath := tmplFlag
			if _, err := fileutil.Stat(tmplPath); err != nil {
				candidate := filepath.Join(root, paths.ProjectDataDir, "eval", "templates", tmplFlag)
				if !strings.HasSuffix(candidate, ".yaml") && !strings.HasSuffix(candidate, ".yml") {
					candidate += ".yaml"
				}
				if _, err2 := fileutil.Stat(candidate); err2 == nil {
					tmplPath = candidate
				}
			}

			tmpl, err := eval.LoadTemplate(tmplPath)
			if err != nil {
				return err
			}

			tmpl.Remediation.AutoMint = autoMint

			engine := eval.NewEngine(root).WithRemediationSink(newKernelRemediationMinter(cmd, root))
			result, err := engine.Execute(concurrency.ContextOrBackground(cmd.Context()), tmpl, targetFlag)
			if err != nil {
				return err
			}

			if renderErr := renderEvalRunOutput(cmd.OutOrStdout(), formatNorm, tmpl, result); renderErr != nil {
				return renderErr
			}

			if !result.Passed {
				if result.RemediationError != "" {
					return errfmt.Errorf("evaluation failed against template %s (%s)", tmpl.TemplateID, result.RemediationError)
				}
				return errfmt.Errorf("evaluation failed against template %s", tmpl.TemplateID)
			}
			return nil
		},
	})
}

func resolveOutputFormat(cmd *cobra.Command, outputJSON bool) string {
	if outputJSON {
		return "json"
	}
	if formatFlag := cmd.Flags().Lookup("format"); formatFlag != nil {
		return strings.ToLower(strings.TrimSpace(formatFlag.Value.String()))
	}
	return ""
}

func renderEvalRunOutput(out io.Writer, formatNorm string, tmpl *eval.EvalTemplate, result *eval.EvalResult) error {
	switch formatNorm {
	case "json":
		data, mErr := json.MarshalIndent(result, "", "  ")
		if mErr != nil {
			return mErr
		}
		fmt.Fprintln(out, string(data))
		return nil
	case "yaml", "yml":
		data, mErr := yaml.Marshal(result)
		if mErr != nil {
			return mErr
		}
		fmt.Fprint(out, string(data))
		return nil
	case "markdown", "md":
		fmt.Fprint(out, eval.FormatEvalResultMarkdown(result))
		return nil
	default:
		fmt.Fprintln(out, "================================================================================")
		fmt.Fprintf(out, "  Scenario Evaluation: %s (%s)\n", tmpl.Title, tmpl.TemplateID)
		fmt.Fprintln(out, "================================================================================")
		fmt.Fprintf(out, "Target          : %s\n", result.Target)
		fmt.Fprintf(out, "Composite Score : %0.2f / 5.0\n", result.CompositeScore)
		fmt.Fprintf(out, "Status          : %s\n", evalStatusStr(result.Passed))

		if len(result.DimensionScores) > 0 {
			fmt.Fprintln(out, "\n--- Quality Dimension Scores ---")
			dims := make([]string, 0, len(result.DimensionScores))
			for dim := range result.DimensionScores {
				dims = append(dims, dim)
			}
			sort.Strings(dims)
			for _, dim := range dims {
				score := result.DimensionScores[dim]
				req := tmpl.Dimensions[dim].Threshold
				fmt.Fprintf(out, "  • %-10s : %0.2f (threshold: %0.2f)\n", dim, score, req)
			}
		}

		if len(result.Violations) > 0 {
			fmt.Fprintln(out, "\n--- Violations ---")
			for _, v := range result.Violations {
				fmt.Fprintf(out, "  [%s] %s: %s\n", v.Severity, v.Rule, v.Message)
			}
		}

		if len(result.Remediations) > 0 {
			fmt.Fprintln(out, "\n--- Minted Remediations ---")
			for _, rem := range result.Remediations {
				fmt.Fprintf(out, "  • %s\n", rem)
			}
		}
		if result.RemediationError != "" {
			fmt.Fprintln(out, "\n--- Remediation Not Recorded ---")
			fmt.Fprintf(out, "  %s\n", result.RemediationError)
		}
		return nil
	}
}

func newValidateCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewEvalValidateCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			filePath, fileErr := cmd.Flags().GetString("file")
			if fileErr != nil || strings.TrimSpace(filePath) == "" {
				return errfmt.Errorf("--file is required")
			}

			tmpl, err := eval.LoadTemplate(filePath)
			if err != nil {
				return err
			}

			fmt.Fprintf(cmd.OutOrStdout(), strutil.GlyphSuccess+" Eval template %s (%s) is valid (%d fast_path rule(s), %d rubric item(s)).\n",
				tmpl.TemplateID, tmpl.Title, len(tmpl.FastPath.Rules), len(tmpl.RubricItems))
			return nil
		},
	})
}

func newMatrixCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewEvalMatrixCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			sessionID, sErr := cmd.Flags().GetString("session-id")
			tmplFlag, tErr := cmd.Flags().GetString("template")
			outputJSON, jErr := cmd.Flags().GetBool("json")
			if sErr != nil || tErr != nil || jErr != nil {
				return errfmt.Errorf("failed to parse matrix flags")
			}

			if strings.TrimSpace(sessionID) == "" {
				return errfmt.Errorf("--session-id is required")
			}
			if strings.TrimSpace(tmplFlag) == "" {
				return errfmt.Errorf("--template is required")
			}

			root := resolveRoot(cmd)
			if err := validateMatrixSessionExists(cmd, root, sessionID); err != nil {
				return err
			}

			tmpl, err := eval.LoadTemplate(tmplFlag)
			if err != nil {
				return err
			}

			matrixEngine := eval.NewMatrixEngine(root)
			cfg := eval.MatrixConfig{
				Templates: []*eval.EvalTemplate{tmpl},
				SessionID: sessionID,
			}
			result, err := matrixEngine.ExecuteMatrix(context.Background(), cfg)
			if err != nil {
				return err
			}

			formatNorm := resolveOutputFormat(cmd, outputJSON)
			return renderEvalMatrixOutput(cmd.OutOrStdout(), formatNorm, sessionID, tmpl.TemplateID, result)
		},
	})
}

func validateMatrixSessionExists(cmd *cobra.Command, root, sessionID string) error {
	if st := existingStorageProvider(cmd, root); st != nil {
		ctx := concurrency.ContextOrBackground(cmd.Context())
		obj, readErr := st.Read(ctx, evalSecurityContext(ctx), sessionID)
		if readErr == nil && obj != nil {
			return nil
		}
		if sessionExistsReadOnlyOnDisk(root, sessionID) {
			return nil
		}
		if readErr != nil {
			return errfmt.Errorf("session %s: object not found: %w", sessionID, readErr)
		}
		return errfmt.Errorf("session %s: object not found", sessionID)
	}
	if sessionExistsReadOnlyOnDisk(root, sessionID) {
		return nil
	}
	return errfmt.Errorf("session %s: object not found", sessionID)
}

func existingStorageProvider(cmd *cobra.Command, root string) storage.ObjectStorageProvider {
	for c := cmd; c != nil; c = c.Parent() {
		if p := cliapp.GetStorageProvider(c.Context()); p != nil {
			if st, ok := p.(storage.ObjectStorageProvider); ok && st != nil {
				return st
			}
		}
	}
	if st, ok := cliapp.GetObjectStorageForProjectRoot(root); ok && st != nil {
		return st
	}
	return nil
}

// sessionExistsReadOnlyOnDisk checks for a convergence session in every plane `zqk object get` reads
// (stream overlay, draft plane, CAS index, plain process YAML) without initializing FileObjectStorage
// or opening/writing .zqk/wal/object.wal.
func sessionExistsReadOnlyOnDisk(root, sessionID string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(sessionID) == "" {
		return false
	}
	if overlay := storage.GetStreamBackedObjectFilePath(root, objects.KindConvergenceSession, sessionID); overlay != "" {
		return true
	}
	if storage.ObjectDraftPlaneExists(root, objects.KindConvergenceSession, sessionID) {
		return true
	}
	if storage.CasBackedObjectID(root, objects.KindConvergenceSession, sessionID) {
		return true
	}
	kindDir := filepath.Join(root, paths.ProjectDataDir, "process", objects.GetDirectoryFromKind(objects.KindConvergenceSession))
	for _, ext := range []string{".yaml", ".yml"} {
		if info, err := fileutil.Stat(filepath.Join(kindDir, sessionID+ext)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func renderEvalMatrixOutput(out io.Writer, formatNorm, sessionID, templateID string, result *eval.MatrixResult) error {
	switch formatNorm {
	case "json":
		data, mErr := json.MarshalIndent(result, "", "  ")
		if mErr != nil {
			return mErr
		}
		fmt.Fprintln(out, string(data))
		return nil
	case "yaml", "yml":
		data, mErr := yaml.Marshal(result)
		if mErr != nil {
			return mErr
		}
		fmt.Fprint(out, string(data))
		return nil
	case "markdown", "md":
		fmt.Fprint(out, eval.FormatMatrixResultMarkdown(result))
		return nil
	default:
		fmt.Fprintf(out, strutil.GlyphSuccess+" Convergence matrix evaluated for session %s using template %s (scenarios: %d, passed: %d, score: %0.2f)\n",
			sessionID, templateID, result.TotalScenarios, result.PassedScenarios, result.AverageCompositeScore)
		return nil
	}
}

func evalStatusStr(passed bool) string {
	if passed {
		return "PASS"
	}
	return "FAIL"
}

func newLLMScrutinyCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewEvalLlmScrutinyCommandBuilder(), &cobra.Command{
		RunE: runLLMScrutiny,
	})
	cmd.Flags().Bool("include-user-logs", false, "Include user-level / machine-wide agent harness logs outside the project root")
	return cmd
}

func discoverScrutinyLogs(root, logsFlag string, sinceFlag time.Duration, includeUserLogs bool) ([]string, []eval.ScannedLocation, error) {
	if strings.TrimSpace(logsFlag) != "" {
		info, err := fileutil.Stat(logsFlag)
		if err != nil {
			return nil, nil, errfmt.Errorf("failed to access logs path: %w", err)
		}
		if info.IsDir() {
			discovered, locs, discErr := eval.DiscoverLogsDetailed(logsFlag, sinceFlag, false)
			if discErr != nil {
				logging.LogSwallowedError(discErr)
			}
			for i := range locs {
				locs[i].Scope = "explicit"
			}
			return discovered, locs, nil
		}
		return []string{logsFlag}, []eval.ScannedLocation{{
			Path:      filepath.Clean(logsFlag),
			Scope:     "explicit",
			LogsFound: 1,
		}}, nil
	}
	discovered, locs, discErr := eval.DiscoverLogsDetailed(root, sinceFlag, includeUserLogs)
	if discErr != nil {
		logging.LogSwallowedError(discErr)
	}
	return discovered, locs, nil
}

func parseScrutinyLogs(logFiles []string, modelFilter string) []eval.LLMInteraction {
	parser := eval.NewLLMScrutinyParser()
	var allInteractions []eval.LLMInteraction
	for _, path := range logFiles {
		f, err := fileutil.Open(path)
		if err != nil {
			continue
		}
		var (
			items    []eval.LLMInteraction
			parseErr error
		)
		if strings.HasSuffix(path, ".jsonl") {
			items, parseErr = parser.ParseTranscriptJSONL(f, path)
		} else if strings.HasSuffix(path, ".log") {
			items, parseErr = parser.ParseLLMTraceLog(f, path)
		}
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		if parseErr != nil {
			logging.LogSwallowedError(parseErr)
		}
		for _, item := range items {
			if modelFilter != "" && !strings.EqualFold(strings.Trim(item.Model, `"'`), strings.Trim(modelFilter, `"'`)) {
				continue
			}
			allInteractions = append(allInteractions, item)
		}
	}
	return allInteractions
}

func renderLLMScrutinyOutput(out io.Writer, formatFlag string, report eval.ScrutinyReport) error {
	switch strings.ToLower(strings.TrimSpace(formatFlag)) {
	case "json":
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(data))
	case "yaml", "yml":
		data, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		fmt.Fprint(out, string(data))
	case "md", "markdown":
		fmt.Fprint(out, eval.FormatMarkdown(report))
	default:
		fmt.Fprint(out, eval.FormatTable(report))
	}
	return nil
}

func runLLMScrutiny(cmd *cobra.Command, args []string) error {
	logsFlag, logsErr := cmd.Flags().GetString("logs")
	modelFilter, modelErr := cmd.Flags().GetString("model")
	sinceFlag, sinceErr := cmd.Flags().GetDuration("since")
	topFlag, topErr := cmd.Flags().GetInt("top")
	formatFlag, formatErr := cmd.Flags().GetString("format")
	includeUserLogs, userLogsErr := cmd.Flags().GetBool("include-user-logs")
	if logsErr != nil || modelErr != nil || sinceErr != nil || topErr != nil || formatErr != nil || userLogsErr != nil {
		return errfmt.Errorf("failed to parse scrutiny flags")
	}

	root := resolveRoot(cmd)
	logFiles, scannedLocations, err := discoverScrutinyLogs(root, logsFlag, sinceFlag, includeUserLogs)
	if err != nil {
		return err
	}

	allInteractions := parseScrutinyLogs(logFiles, modelFilter)
	evaluator := eval.NewScrutinyEvaluator()
	report := evaluator.Evaluate(allInteractions)
	report.LogsParsed = len(logFiles)
	report.ScannedLocations = scannedLocations
	if saveErr := eval.SaveMetrics(root, report); saveErr != nil {
		logging.LogSwallowedError(saveErr)
	}

	if topFlag > 0 && len(report.Rankings) > topFlag {
		report.Rankings = report.Rankings[:topFlag]
	}

	return renderLLMScrutinyOutput(cmd.OutOrStdout(), formatFlag, report)
}
