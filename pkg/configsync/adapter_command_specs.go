package configsync

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CommandSpecsValidator is a thin adapter that delegates CLI command spec parity
// checks to pkg/cli.AnalyzeCommandSpecCoverage and its coverage baseline.
type CommandSpecsValidator struct {
	rootCmd    *cobra.Command
	requireDir bool
}

// NewCommandSpecsValidator constructs a CommandSpecsValidator.
func NewCommandSpecsValidator(rootCmd *cobra.Command, requireDir bool) *CommandSpecsValidator {
	return &CommandSpecsValidator{
		rootCmd:    rootCmd,
		requireDir: requireDir,
	}
}

func (v *CommandSpecsValidator) Name() string {
	return "command_specs"
}

func (v *CommandSpecsValidator) ConfigSource() string {
	return filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir))
}

func (v *CommandSpecsValidator) TruthSource() string {
	return "live cobra command tree + command_spec_coverage_baseline.json"
}

// Validate checks that CLI specs and live Cobra commands stay in sync.
func (v *CommandSpecsValidator) Validate(ctx context.Context, projectRoot string) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	relSpecsDir := v.ConfigSource()
	specsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CLISpecsDir)

	fi, err := fileutil.Stat(specsDir)
	if err != nil || !fi.IsDir() {
		if v.requireDir {
			return []Finding{{
				Validator: v.Name(),
				Kind:      FindingMissing,
				File:      relSpecsDir,
				Entry:     relSpecsDir,
				Message:   fmt.Sprintf("required CLI command specs directory %s is missing", relSpecsDir),
				Severity:  SeverityError,
			}}, nil
		}
		return nil, nil
	}

	if v.rootCmd == nil {
		return nil, nil
	}

	coverage, err := clipkg.AnalyzeCommandSpecCoverage(v.rootCmd, specsDir)
	if err != nil {
		return nil, fmt.Errorf("analyze command spec coverage: %w", err)
	}

	baselinePath := filepath.Join(projectRoot, paths.ProjectDataDir, "cli", "command_spec_coverage_baseline.json")
	if baseline, berr := clipkg.LoadCommandSpecCoverageBaseline(baselinePath); berr == nil {
		coverage = clipkg.ApplyCommandSpecCoverageBaseline(coverage, baseline, baselinePath)
	} else if v.requireDir {
		// Initialized consumer projects receive shipped specs without the repo baseline file;
		// verify specs exist rather than treating un-baselined repo commands as errors.
		if coverage.CommandSpecCount == 0 {
			return []Finding{{
				Validator: v.Name(),
				Kind:      FindingMissing,
				File:      relSpecsDir,
				Entry:     relSpecsDir,
				Message:   fmt.Sprintf("CLI command specs directory %s contains no spec files", relSpecsDir),
				Severity:  SeverityError,
			}}, nil
		}
		return nil, nil
	}

	var findings []Finding
	for _, missingCmd := range coverage.NewCommandsWithoutSpecs {
		findings = append(findings, Finding{
			Validator: v.Name(),
			Kind:      FindingMissing,
			File:      relSpecsDir,
			Entry:     missingCmd,
			Message:   fmt.Sprintf("command %q lacks a declarative specification in %s", missingCmd, relSpecsDir),
			Severity:  SeverityError,
		})
	}
	for _, orphanSpec := range coverage.NewSpecsWithoutCommands {
		findings = append(findings, Finding{
			Validator: v.Name(),
			Kind:      FindingOrphan,
			File:      orphanSpec,
			Entry:     orphanSpec,
			Message:   fmt.Sprintf("command spec %q has no matching active CLI command", orphanSpec),
			Severity:  SeverityError,
		})
	}

	return findings, nil
}
