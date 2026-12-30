package system

import (
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewGeneratePipelineOutcomeKeysCmd wires command builder from spec:
// .zqk/cli/specs/system/generate_pipeline_outcome_keys_command.yaml
func NewGeneratePipelineOutcomeKeysCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "generate-pipeline-outcome-keys"}
	cli.RequireSession(cmd, false)
	cli.BindAsyncProgress(cmd, runGeneratePipelineOutcomeKeys)
	return cmd
}

func runGeneratePipelineOutcomeKeys(cmd *cobra.Command, _ []string) error {
	ctx, logger := resolveCommandLogger(cmd, systemProfileHuman)

	projectRoot := ""
	if ctx != nil && ctx.ProjectRoot != emptyValue {
		projectRoot = ctx.ProjectRoot
	}
	if projectRoot == emptyValue {
		if wd, err := fileutil.Getwd(); err == nil {
			projectRoot = wd
		}
	}

	registryPath, err := resolveOutcomeKeyPath(wave10OptionalFlagString(cmd, "registry"), projectRoot, paths.ProcessInternalPipelineOutcomeKeysFile)
	if err != nil {
		return err
	}
	output, err := resolveOutcomeKeyPath(wave10OptionalFlagString(cmd, "output"), projectRoot, filepath.Join("pkg", "pipeline", "outcome_keys.go"))
	if err != nil {
		return err
	}

	logging.Fluent(logger).Info("Generating pipeline outcome keys").
		String("registry", registryPath).
		String("output", output).
		Log()

	names, err := pipeline.LoadOutcomeKeyNamesFromYAML(registryPath)
	if err != nil {
		return errfmt.Newf("load outcome key registry").Wrap(err)
	}

	relReg := paths.ProcessInternalPipelineOutcomeKeysFile
	src, err := pipeline.GenerateOutcomeKeysGoSource(relReg, names)
	if err != nil {
		return errfmt.Newf("generate outcome_keys.go").Wrap(err)
	}

	if err := fileutil.WriteFile(output, src, paths.FilePerm644); err != nil { //nolint:gosec // Generated source; 0600 matches other codegen
		return errfmt.Errorf("write %s: %w", output, err)
	}

	logging.Fluent(logger).Info("outcome_keys.go written").
		String("output", output).
		Int("key_count", len(names)).
		Log()

	return nil
}

func resolveOutcomeKeyPath(flagVal, projectRoot, defaultRel string) (string, error) {
	if flagVal == emptyValue {
		if projectRoot != emptyValue {
			return filepath.Join(projectRoot, defaultRel), nil
		}
		abs, err := filepath.Abs(defaultRel)
		if err != nil {
			return "", errfmt.Newf("resolve path").Wrap(err)
		}
		return abs, nil
	}
	if filepath.IsAbs(flagVal) {
		return flagVal, nil
	}
	if projectRoot == emptyValue {
		var err error
		projectRoot, err = fileutil.Getwd()
		if err != nil {
			return "", errfmt.Newf("getwd").Wrap(err)
		}
	}
	return filepath.Join(projectRoot, flagVal), nil
}
