package eval

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func newHarnessCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewEvalHarnessCommandBuilder(), &cobra.Command{
		RunE: runEvalHarness,
	})
}

func runEvalHarness(cmd *cobra.Command, _ []string) error {
	var skillFlag, scenarioSetPath, runsDir, formatFlag, candidateFile string
	for _, spec := range []struct {
		name string
		dest *string
	}{
		{"skill", &skillFlag},
		{"scenario-set", &scenarioSetPath},
		{"runs-dir", &runsDir},
		{"format", &formatFlag},
		{"candidate-file", &candidateFile},
	} {
		val, err := cmd.Flags().GetString(spec.name)
		if err != nil {
			return errfmt.Errorf("failed to parse --%s: %w", spec.name, err)
		}
		*spec.dest = strings.TrimSpace(val)
	}
	repeats, err := cmd.Flags().GetInt("repeats")
	if err != nil {
		return errfmt.Errorf("failed to parse --repeats: %w", err)
	}
	if repeats < 1 {
		return errfmt.Errorf("--repeats must be >= 1 (got %d)", repeats)
	}

	if skillFlag == "" {
		return errfmt.Errorf("--skill is required")
	}
	if runsDir == "" {
		return errfmt.Errorf("--runs-dir is required")
	}

	var candidateText string
	if candidateFile != "" {
		data, readErr := fileutil.ReadFile(candidateFile)
		if readErr != nil {
			return errfmt.Errorf("failed to read --candidate-file %s: %w", candidateFile, readErr)
		}
		candidateText = string(data)
		if strings.TrimSpace(candidateText) == "" {
			return errfmt.Errorf("--candidate-file %s is empty", candidateFile)
		}
	}

	cfg, err := buildHarnessConfigFromFlags(cmd)
	if err != nil {
		return err
	}
	if cfg.SkillSourceDir == "" {
		cfg.SkillSourceDir = resolveHarnessSkillSourceDir(skillFlag)
	}
	if candidateFile != "" && cfg.SkillSourceDir != "" {
		if rel, inside := eval.ResolveRelPathInsideDir(cfg.SkillSourceDir, candidateFile); inside {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: --candidate-file %s is inside the staged skill directory %s; excluding it from staged skill files\n", candidateFile, cfg.SkillSourceDir)
			cfg.ExcludeSkillFiles = append(cfg.ExcludeSkillFiles, rel)
		}
	}
	if !strings.Contains(cfg.CommandTemplate, "{prompt}") {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: harness command template %q does not contain {prompt}; prompt will be piped via stdin\n", cfg.CommandTemplate)
	}
	executor, err := eval.NewHarnessExecutor(cfg)
	if err != nil {
		return err
	}

	set, root, err := loadEvalScenarioSet(cmd, scenarioSetPath)
	if err != nil {
		return err
	}
	skillID, skillText, _, err := loadSkillForReduction(cmd, root, skillFlag)
	if err != nil {
		return err
	}
	if candidateFile != "" && eval.HasYAMLFrontMatter(skillText) && !eval.HasYAMLFrontMatter(candidateText) {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: original skill has YAML front matter (---) but --candidate-file %s does not; candidate replaces SKILL.md wholesale and may not be discovered by agent CLIs\n", candidateFile)
	}

	ctx := concurrency.ContextOrBackground(cmd.Context())
	report, err := executor.ExecuteToRunsDirWithCandidate(ctx, skillID, skillText, candidateText, set, strings.TrimSpace(runsDir), repeats)
	if err != nil {
		return err
	}

	return renderHarnessReport(cmd.OutOrStdout(), formatFlag, report)
}

func resolveHarnessSkillSourceDir(skillRef string) string {
	trimmed := strings.TrimSpace(skillRef)
	if trimmed == "" {
		return ""
	}
	info, err := fileutil.Stat(trimmed)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		if fi, sErr := fileutil.Stat(filepath.Join(trimmed, "SKILL.md")); sErr == nil && !fi.IsDir() {
			return trimmed
		}
		return ""
	}
	if strings.EqualFold(filepath.Base(trimmed), "SKILL.md") {
		return filepath.Dir(trimmed)
	}
	return ""
}

func buildHarnessConfigFromFlags(cmd *cobra.Command) (eval.HarnessConfig, error) {
	var cfg eval.HarnessConfig

	configPath, err := cmd.Flags().GetString("config")
	if err != nil {
		return eval.HarnessConfig{}, errfmt.Errorf("failed to parse --config: %w", err)
	}
	if strings.TrimSpace(configPath) != "" {
		loaded, loadErr := eval.LoadHarnessConfig(configPath)
		if loadErr != nil {
			return eval.HarnessConfig{}, loadErr
		}
		cfg = loaded
	}

	if err := applyHarnessStringFlag(cmd, "command", &cfg.CommandTemplate); err != nil {
		return eval.HarnessConfig{}, err
	}
	if err := applyHarnessStringFlag(cmd, "provider", &cfg.Provider); err != nil {
		return eval.HarnessConfig{}, err
	}
	if err := applyHarnessStringFlag(cmd, "workdir", &cfg.WorkDir); err != nil {
		return eval.HarnessConfig{}, err
	}
	if err := applyHarnessStringFlag(cmd, "skill-target-dir", &cfg.SkillTargetDir); err != nil {
		return eval.HarnessConfig{}, err
	}

	if cmd.Flags().Changed("timeout") || cfg.Timeout == 0 {
		timeoutStr, tErr := cmd.Flags().GetString("timeout")
		if tErr != nil {
			return eval.HarnessConfig{}, errfmt.Errorf("failed to parse --timeout: %w", tErr)
		}
		trimmedTimeout := strings.TrimSpace(timeoutStr)
		if trimmedTimeout != "" {
			dur, pErr := time.ParseDuration(trimmedTimeout)
			if pErr != nil {
				return eval.HarnessConfig{}, errfmt.Errorf("invalid --timeout %q: %w", timeoutStr, pErr)
			}
			if dur <= 0 {
				return eval.HarnessConfig{}, errfmt.Errorf("invalid --timeout %q: must be > 0", timeoutStr)
			}
			cfg.Timeout = dur
		} else if cmd.Flags().Changed("timeout") {
			return eval.HarnessConfig{}, errfmt.Errorf("invalid --timeout %q: must be > 0", timeoutStr)
		}
	}

	return cfg, nil
}

func applyHarnessStringFlag(cmd *cobra.Command, name string, dest *string) error {
	if !cmd.Flags().Changed(name) && strings.TrimSpace(*dest) != "" {
		return nil
	}
	val, err := cmd.Flags().GetString(name)
	if err != nil {
		return errfmt.Errorf("failed to parse --%s: %w", name, err)
	}
	if strings.TrimSpace(val) != "" || cmd.Flags().Changed(name) {
		*dest = strings.TrimSpace(val)
	}
	return nil
}

func renderHarnessReport(out io.Writer, formatNorm string, report *eval.HarnessExecutionReport) error {
	switch strings.ToLower(strings.TrimSpace(formatNorm)) {
	case "json":
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(data))
		return err
	case "yaml", "yml":
		data, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(out, string(data))
		return err
	default:
		if _, err := fmt.Fprintf(out, "Harness Execution: %s (provider=%s, runs_dir=%s)\n", report.SkillID, report.Provider, report.RunsDir); err != nil {
			return err
		}
		for _, r := range report.Results {
			if _, err := fmt.Fprintf(out, "  • %s / %-10s (rep=%d) staged=%t exit=%d transcript=%s\n",
				r.ScenarioID, r.Arm, r.Repeat, r.SkillStaged, r.ExitCode, r.TranscriptPath); err != nil {
				return err
			}
		}
		return nil
	}
}
