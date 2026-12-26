package utility

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ScenarioBuilderFlags contains parsed scenario-builder command flags
type ScenarioBuilderFlags struct {
	TargetDir         string
	ScenarioID        string
	ObjectIDs         []string
	Kinds             []string
	Counts            map[string]int
	Diversity         map[string]int
	DefaultCount      int
	DefaultDiversity  int
	LinkProb          float64
	TimeRange         time.Duration
	DryRun            bool
	SourceProject     string
	IDPrefixOverride  string
	NamespaceOverride string
	PreserveState     bool
	ChangePolicy      string
	FieldOverrides    map[string]any
	DataFile          string // Path to YAML file with object data
	Force             bool   // Force overwrite existing objects
}

// resolveTargetDirectory resolves the target directory path
func resolveTargetDirectory(targetDir string) string {
	if filepath.IsAbs(targetDir) {
		return targetDir
	}

	// Try to find project root from current directory
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == emptyValue {
		// If no project root found, assume target is relative to current directory
		wd, err := fileutil.Getwd()
		if err != nil {
			logging.LogSwallowedError(err)
			wd = emptyValue
		}
		projectRoot = wd
	}

	return filepath.Join(projectRoot, targetDir)
}

// validateTargetDirectory is deprecated - we no longer require .zqk directory to exist
// The scenario builder will create the necessary directory structure if needed
// This function is kept for backward compatibility but does nothing
func validateTargetDirectory(targetDir string) error {
	// No validation needed - scenario builder will create structure as needed
	return nil
}

func parseKindIntMapFlag(cmd *cobra.Command, flagName, label string) (map[string]int, error) {
	rawMap, err := cmd.Flags().GetStringToString(flagName)
	if err != nil {
		return nil, errfmt.Newf("failed to parse --%s", flagName).Wrap(err)
	}
	parsed := make(map[string]int, len(rawMap))
	for kind, rawVal := range rawMap {
		var val int
		if _, err := fmt.Sscanf(rawVal, "%d", &val); err != nil {
			return nil, errfmt.Errorf("invalid %s for %s: %s", label, kind, rawVal)
		}
		parsed[kind] = val
	}
	return parsed, nil
}

func parseScenarioBuilderGenerationFlags(bag *clipkg.FlagBag, cmd *cobra.Command, flags *ScenarioBuilderFlags) {
	flags.ScenarioID = bag.String(cmd, "scenario-id")
	flags.ObjectIDs = bag.StringSlice(cmd, "object-ids")
	flags.Kinds = bag.StringSlice(cmd, "kinds")
	if flags.Kinds == nil {
		flags.Kinds = []string{}
	}
	flags.DefaultCount = bag.Int(cmd, "default-count")
	flags.DefaultDiversity = bag.Int(cmd, "default-diversity")
	flags.LinkProb = bag.Float64(cmd, "link-probability")
	flags.TimeRange = bag.Duration(cmd, "time-range")
	flags.DryRun = bag.Bool(cmd, "dry-run")
	flags.Force = bag.Bool(cmd, "force")
	flags.DataFile = bag.String(cmd, "data-file")
}

func parseScenarioBuilderCopyFlags(bag *clipkg.FlagBag, cmd *cobra.Command, flags *ScenarioBuilderFlags) {
	flags.SourceProject = bag.String(cmd, "source-project")
	flags.IDPrefixOverride = bag.String(cmd, "id-prefix-override")
	flags.NamespaceOverride = bag.String(cmd, "namespace-override")
	flags.PreserveState = bag.Bool(cmd, "preserve-state")
	flags.ChangePolicy = bag.StringTrimmedOrDefault(cmd, "change-policy", "include")

	fieldOverrideMap := bag.StringToString(cmd, "field-override")
	for k, v := range fieldOverrideMap {
		flags.FieldOverrides[k] = v
	}
}

// parseScenarioBuilderFlags parses all scenario-builder command flags
func parseScenarioBuilderFlags(cmd *cobra.Command) (*ScenarioBuilderFlags, error) {
	flags := &ScenarioBuilderFlags{
		Counts:         make(map[string]int),
		Diversity:      make(map[string]int),
		FieldOverrides: make(map[string]any),
	}

	targetDir, err := cmd.Flags().GetString("target")
	if err != nil || targetDir == emptyValue {
		return nil, errfmt.Errorf("--target is required")
	}
	flags.TargetDir = targetDir

	counts, err := parseKindIntMapFlag(cmd, "count", "count")
	if err != nil {
		return nil, err
	}
	flags.Counts = counts

	diversity, err := parseKindIntMapFlag(cmd, "diversity", "diversity")
	if err != nil {
		return nil, err
	}
	flags.Diversity = diversity

	var bag clipkg.FlagBag
	parseScenarioBuilderGenerationFlags(&bag, cmd, flags)
	parseScenarioBuilderCopyFlags(&bag, cmd, flags)
	if err := bag.Err(); err != nil {
		return nil, err
	}

	return flags, nil
}
