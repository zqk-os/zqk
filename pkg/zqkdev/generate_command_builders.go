package zqkdev

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/appledouble"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var defaultCLISpecsDirRel = paths.CLICommandSpecsDir

// NewGenerateCommandBuildersCmd creates a command to generate command builder files from YAML specs
func NewGenerateCommandBuildersCmd() *cobra.Command {
	var (
		specsDir                   string
		outputDir                  string
		overwrite                  bool
		includeProcessCommandSpecs bool
	)

	helpBuilder := clipkg.DynamicHelpBuilder(
		"Generate command builder Go files from YAML command spec files",
		"Generate command builder Go files from YAML command spec files.",
		"",
		"This command reads YAML command DNA under .zqk/cli/specs (default) and generates",
		"corresponding Go builder files following the versioned builder pattern.",
		"",
		"Do not point --specs-dir at process CAS trees — command DNA lives only under "+paths.CLICommandSpecsDir+" (paths_config command_specs).",
		"--include-process-command-specs is retained as an escape hatch for any leftover CSPEC-* instances elsewhere.",
		"",
		"The generated builders use the CommandBuilder/CRUDCommandBuilder pattern and",
		"can be used to create cobra.Command instances programmatically.",
	).
		AddExample("Generate builders from CLI DNA (default)", "%s system generate-command-builders --overwrite").
		AddExample("Generate builders from an explicit DNA directory", "%s system generate-command-builders --specs-dir "+paths.CLICommandSpecsDir+" --overwrite").
		AddExample("Generate builders to a specific output directory", "%s system generate-command-builders --output-dir pkg/cli").
		AddExample("Include leftover process CAS command_spec instances (escape hatch)", "%s system generate-command-builders --include-process-command-specs --overwrite").
		ExcludeCommonFlags()

	cmd := &cobra.Command{
		Use: "generate-command-builders",
	}
	cli.RequireSession(cmd, false) // no storage/session; codegen only
	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, args []string) error {
		return runGenerateCommandBuilders(cmd, specsDir, outputDir, overwrite, includeProcessCommandSpecs)
	})

	helpBuilder.ApplyToCommand(cmd)

	cmd.Flags().StringVar(&specsDir, "specs-dir", "", fmt.Sprintf("Directory containing YAML command DNA (default: <project>/%s)", paths.CLICommandSpecsDir))
	cmd.Flags().StringVar(&outputDir, "output-dir", "", "Output directory for generated builder files (default: <project>/pkg/cli)")
	cmd.Flags().BoolVar(&overwrite, "overwrite", false, "Overwrite existing command builder files")
	cmd.Flags().BoolVar(&includeProcessCommandSpecs, "include-process-command-specs", false, "Also generate from process CAS command_spec instances (CSPEC-*); off by default")

	cli.AddCommonFlags(cmd)
	return cmd
}

type commandBuilderOutcome int

const (
	commandBuilderGenerated commandBuilderOutcome = iota
	commandBuilderSkipped
	commandBuilderError
)

func runGenerateCommandBuilders(cmd *cobra.Command, specsDir, outputDir string, overwrite, includeProcessCommandSpecs bool) error {
	logger := cmdLogger(cmd)

	projectRoot := cli.ResolveProjectRoot(".")
	if specsDir == EmptyValue {
		specsDir = filepath.Join(projectRoot, defaultCLISpecsDirRel)
	}
	if outputDir == "" {
		outputDir = filepath.Join(projectRoot, "pkg/cli")
	}

	if err := fileutil.MkdirAll(outputDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create output directory").Wrap(err)
	}

	yamlFiles, err := collectCommandSpecYAMLFiles(specsDir)
	if err != nil {
		return errfmt.Newf("failed to walk specs directory").Wrap(err)
	}

	logging.Fluent(logger).Info("Starting command builder generation").
		String("specs_dir", specsDir).
		Bool("include_process_command_specs", includeProcessCommandSpecs).
		Log()

	var generated, skipped, errors int
	for _, yamlPath := range yamlFiles {
		switch generateCommandBuilderForYAML(logger, specsDir, yamlPath, outputDir, overwrite, includeProcessCommandSpecs) {
		case commandBuilderGenerated:
			generated++
		case commandBuilderSkipped:
			skipped++
		case commandBuilderError:
			errors++
		}
	}

	return logSummaryAndCheckErrors(logger, generated, skipped, errors)
}

func collectCommandSpecYAMLFiles(specsDir string) ([]string, error) {
	var yamlFiles []string
	err := filepath.Walk(specsDir, func(path string, info fileutil.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if strings.Contains(path, "/scheduler/convergence/") || strings.Contains(path, "\\scheduler\\convergence\\") {
			return nil
		}
		if appledouble.SkipPathInTreeWalk(path) {
			return nil
		}
		if strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml") {
			yamlFiles = append(yamlFiles, path)
		}
		return nil
	})
	return yamlFiles, err
}

func generateCommandBuilderForYAML(logger logging.Logger, specsDir, yamlPath, outputDir string, overwrite, includeProcessCommandSpecs bool) commandBuilderOutcome {
	relPath, err := filepath.Rel(specsDir, yamlPath)
	if err != nil {
		logging.Fluent(logger).Error(fmt.Sprintf("Failed to get relative path for %s", yamlPath), err).Log()
		return commandBuilderError
	}

	data, err := fileutil.ReadFile(yamlPath)
	if err != nil {
		logging.Fluent(logger).Error(fmt.Sprintf("Failed to read %s", yamlPath), err).Log()
		return commandBuilderError
	}

	var tempSpec map[string]any
	if err := yaml.Unmarshal(data, &tempSpec); err != nil {
		logging.Fluent(logger).Error(fmt.Sprintf("Failed to parse YAML %s", yamlPath), err).Log()
		return commandBuilderError
	}

	if clipkg.IsProcessCommandSpecCAS(tempSpec) && !includeProcessCommandSpecs {
		logging.Fluent(logger).Info(fmt.Sprintf("Skipping process CAS command_spec %s (pass --include-process-command-specs to generate)", relPath)).Log()
		return commandBuilderSkipped
	}

	baseName := clipkg.ResolveCommandBuilderName(tempSpec, yamlPath)
	if baseName == "" || clipkg.IsNumericCASCommandStem(baseName) {
		logging.Fluent(logger).Error(fmt.Sprintf("Refusing numeric/empty builder name for %s", relPath), errfmt.Errorf("unusable command builder stem")).Log()
		return commandBuilderError
	}

	outputFile := filepath.Join(outputDir, "bldr_cli_cmd_v1", fmt.Sprintf("%s_command_builder.go", baseName))
	if !overwrite {
		if _, err := fileutil.Stat(outputFile); err == nil {
			logging.Fluent(logger).Debug(fmt.Sprintf("Skipping %s (builder already exists, use --overwrite to replace)", relPath)).Log()
			return commandBuilderSkipped
		}
	}

	if err := clipkg.GenerateCommandBuilderFromYAML(yamlPath, outputDir); err != nil {
		logging.Fluent(logger).Error(fmt.Sprintf("Failed to generate command builder for %s", relPath), err).Log()
		return commandBuilderError
	}

	logging.Fluent(logger).Debug(fmt.Sprintf("Generated command builder for %s -> %s", relPath, baseName)).Log()
	return commandBuilderGenerated
}
