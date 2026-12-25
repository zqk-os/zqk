package cli

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	commandSpecYAMLExtension  = ".yaml"
	commandSpecYMLExtension   = ".yml"
	commandSpecFilenameSuffix = "_command"
)

// CommandSpecCoverage describes drift between a loaded Cobra tree and command specs.
type CommandSpecCoverage struct {
	Valid                   bool     `json:"valid" yaml:"valid"`
	Parity                  bool     `json:"parity" yaml:"parity"`
	SpecsDir                string   `json:"specs_dir" yaml:"specs_dir"`
	BaselinePath            string   `json:"baseline_path,omitempty" yaml:"baseline_path,omitempty"`
	LoadedCommandCount      int      `json:"loaded_command_count" yaml:"loaded_command_count"`
	CommandSpecCount        int      `json:"command_spec_count" yaml:"command_spec_count"`
	CommandsWithoutSpecs    []string `json:"commands_without_specs" yaml:"commands_without_specs"`
	SpecsWithoutCommands    []string `json:"specs_without_commands" yaml:"specs_without_commands"`
	NewCommandsWithoutSpecs []string `json:"new_commands_without_specs,omitempty" yaml:"new_commands_without_specs,omitempty"`
	NewSpecsWithoutCommands []string `json:"new_specs_without_commands,omitempty" yaml:"new_specs_without_commands,omitempty"`
	ResolvedCommands        []string `json:"resolved_commands,omitempty" yaml:"resolved_commands,omitempty"`
	ResolvedSpecs           []string `json:"resolved_specs,omitempty" yaml:"resolved_specs,omitempty"`
}

// CommandSpecCoverageBaseline records accepted historical drift. It is an
// enforcement inventory, not a command-definition source.
type CommandSpecCoverageBaseline struct {
	CommandsWithoutSpecs []string `json:"commands_without_specs"`
	SpecsWithoutCommands []string `json:"specs_without_commands"`
}

// AnalyzeCommandSpecCoverage compares static commands beneath root with specsDir.
func AnalyzeCommandSpecCoverage(root *cobra.Command, specsDir string) (CommandSpecCoverage, error) {
	loaded := make(map[string]string)
	walkStaticCommands(root, "", loaded)

	specs, err := LoadCommandSpecIDs(specsDir)
	if err != nil {
		return CommandSpecCoverage{}, err
	}

	result := CommandSpecCoverage{
		SpecsDir:           specsDir,
		LoadedCommandCount: len(loaded),
		CommandSpecCount:   len(specs),
	}
	for id, commandPath := range loaded {
		if DynamicCommandGroup(id) {
			continue
		}
		hasSpec := false
		for _, cand := range EquivalentCommandIDs(id) {
			if DynamicCommandGroup(cand) {
				hasSpec = true
				break
			}
			if _, ok := specs[cand]; ok {
				hasSpec = true
				break
			}
		}
		if !hasSpec {
			result.CommandsWithoutSpecs = append(result.CommandsWithoutSpecs, commandPath)
		}
	}
	for id, relativePath := range specs {
		if DynamicCommandGroup(id) || AdminCommandGroup(id) {
			continue
		}
		hasLoaded := false
		for _, cand := range EquivalentCommandIDs(id) {
			if _, ok := loaded[cand]; ok {
				hasLoaded = true
				break
			}
		}
		if !hasLoaded {
			result.SpecsWithoutCommands = append(result.SpecsWithoutCommands, relativePath)
		}
	}
	slices.Sort(result.CommandsWithoutSpecs)
	slices.Sort(result.SpecsWithoutCommands)
	result.Parity = len(result.CommandsWithoutSpecs) == 0 && len(result.SpecsWithoutCommands) == 0
	result.Valid = result.Parity
	return result, nil
}

// ApplyCommandSpecCoverageBaseline fails only for drift not present in baseline.
// Resolving historical drift remains valid and is reported separately.
func ApplyCommandSpecCoverageBaseline(
	coverage CommandSpecCoverage,
	baseline CommandSpecCoverageBaseline,
	baselinePath string,
) CommandSpecCoverage {
	coverage.BaselinePath = baselinePath
	coverage.NewCommandsWithoutSpecs, coverage.ResolvedCommands = compareCoverageSets(
		coverage.CommandsWithoutSpecs,
		baseline.CommandsWithoutSpecs,
	)
	coverage.NewSpecsWithoutCommands, coverage.ResolvedSpecs = compareCoverageSets(
		coverage.SpecsWithoutCommands,
		baseline.SpecsWithoutCommands,
	)
	coverage.Valid = len(coverage.NewCommandsWithoutSpecs) == 0 &&
		len(coverage.NewSpecsWithoutCommands) == 0 &&
		len(coverage.SpecsWithoutCommands) == 0
	return coverage
}

// LoadCommandSpecCoverageBaseline reads an accepted historical-drift baseline.
func LoadCommandSpecCoverageBaseline(path string) (CommandSpecCoverageBaseline, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return CommandSpecCoverageBaseline{}, err
	}
	var baseline CommandSpecCoverageBaseline
	if err := json.Unmarshal(data, &baseline); err != nil {
		return CommandSpecCoverageBaseline{}, err
	}
	slices.Sort(baseline.CommandsWithoutSpecs)
	slices.Sort(baseline.SpecsWithoutCommands)
	return baseline, nil
}

// WriteCommandSpecCoverageBaseline replaces baseline with the measured drift.
func WriteCommandSpecCoverageBaseline(path string, coverage CommandSpecCoverage) error {
	if len(coverage.SpecsWithoutCommands) > 0 {
		return errfmt.Errorf("refusing to write baseline with %d orphaned specs without commands (fix path mapping or add to ignored specs): %s",
			len(coverage.SpecsWithoutCommands), strings.Join(coverage.SpecsWithoutCommands, ", "))
	}
	commandsWithoutSpecs := coverage.CommandsWithoutSpecs
	if commandsWithoutSpecs == nil {
		commandsWithoutSpecs = []string{}
	}
	specsWithoutCommands := coverage.SpecsWithoutCommands
	if specsWithoutCommands == nil {
		specsWithoutCommands = []string{}
	}
	baseline := CommandSpecCoverageBaseline{
		CommandsWithoutSpecs: commandsWithoutSpecs,
		SpecsWithoutCommands: specsWithoutCommands,
	}
	data, err := json.MarshalIndent(baseline, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fileutil.WriteFileAtomic(path, data, paths.FilePerm644)
}

func compareCoverageSets(current, baseline []string) (added, removed []string) {
	currentSet := make(map[string]struct{}, len(current))
	for _, value := range current {
		currentSet[value] = struct{}{}
	}
	baselineSet := make(map[string]struct{}, len(baseline))
	for _, value := range baseline {
		baselineSet[value] = struct{}{}
		if _, ok := currentSet[value]; !ok {
			removed = append(removed, value)
		}
	}
	for _, value := range current {
		if _, ok := baselineSet[value]; !ok {
			added = append(added, value)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	return added, removed
}

func walkStaticCommands(command *cobra.Command, parentPath string, commands map[string]string) {
	if command == nil {
		return
	}
	path := command.Name()
	if parentPath != "" {
		path = parentPath + " " + command.Name()
	} else if !command.HasParent() {
		path = ""
	}
	if path != "" {
		commands[CanonicalCommandID(path)] = path
	}
	for _, child := range command.Commands() {
		if child.Name() == "help" || child.Use == "help [command]" || child.Use == "completion [command]" {
			continue
		}
		walkStaticCommands(child, path, commands)
	}
}

func LoadCommandSpecIDs(specsDir string) (map[string]string, error) {
	specs := make(map[string]string)
	err := filepath.WalkDir(specsDir, func(path string, entry fileutil.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || appledouble.IsSidecarFileName(entry.Name()) || !isCommandSpecYAML(path) {
			return nil
		}
		relativePath, err := filepath.Rel(specsDir, path)
		if err != nil {
			return err
		}
		id := commandSpecIDFromPath(relativePath)
		specs[id] = relativePath
		return nil
	})
	return specs, err
}

func isCommandSpecYAML(path string) bool {
	extension := filepath.Ext(path)
	return extension == commandSpecYAMLExtension || extension == commandSpecYMLExtension
}

func commandSpecIDFromPath(relativePath string) string {
	extension := filepath.Ext(relativePath)
	rawID := strings.TrimSuffix(relativePath, extension)
	rawID = strings.TrimSuffix(rawID, commandSpecFilenameSuffix)
	rawID = strings.TrimPrefix(rawID, "CSPEC-")
	rawID = strings.TrimSuffix(rawID, "-command")
	id := CanonicalCommandID(rawID)

	parts := strings.Split(id, "_")
	deduplicated := parts[:0]
	for _, part := range parts {
		if len(deduplicated) == 0 || part != deduplicated[len(deduplicated)-1] {
			deduplicated = append(deduplicated, part)
		}
	}
	id = strings.Join(deduplicated, "_")
	id = strings.TrimSuffix(id, "_root")
	id = strings.TrimPrefix(id, "root_")
	if strings.HasPrefix(id, "mcp_svc_") {
		id = "mcp_" + strings.TrimPrefix(id, "mcp_svc_")
	}
	return id
}

// CanonicalCommandID normalizes command name/path into a canonical identifier.
func CanonicalCommandID(value string) string {
	replacer := strings.NewReplacer(" ", "_", "-", "_", "/", "_")
	return replacer.Replace(value)
}

var exactEquivalentCommandIDs = map[string]string{
	"do":                    "workflow_do",
	"workflow_do":           "do",
	"inspect":               "object_inspect",
	"object_inspect":        "inspect",
	"get":                   "object_get",
	"object_get":            "get",
	"mutate":                "object_mutate",
	"object_mutate":         "mutate",
	"query":                 "graph_query",
	"graph_query":           "query",
	"rollback":              "object_rollback",
	"object_rollback":       "rollback",
	"completion":            "system_completion",
	"system_completion":     "completion",
	"learn":                 "agent_learn",
	"agent_learn":           "learn",
	"new":                   "object_new",
	"object_new":            "new",
	"join":                  "graph_join",
	"graph_join":            "join",
	"mcp_cursor_adapter":    "vendor_cursor_adapter",
	"vendor_cursor_adapter": "mcp_cursor_adapter",
	"onboard":               "system_agent_onboard",
	"system_agent_onboard":  "onboard",
}

var prefixedCommandIDGroups = []struct {
	short  string
	prefix string
}{
	{short: "pplan", prefix: "object_"},
	{short: "spec", prefix: "object_"},
	{short: "sync", prefix: "mesh_"},
	{short: "pre_commit", prefix: "system_"},
	{short: "reports", prefix: "system_"},
	{short: "tray", prefix: "service_"},
	{short: "validate", prefix: "system_"},
	{short: "feed", prefix: "agent_"},
}

// EquivalentCommandIDs returns all equivalent IDs for aliases and root shortcuts.
func EquivalentCommandIDs(id string) []string {
	cands := []string{id}
	if mapped, ok := exactEquivalentCommandIDs[id]; ok {
		cands = append(cands, mapped)
	}
	for _, entry := range prefixedCommandIDGroups {
		prefixed := entry.prefix + entry.short
		if id == entry.short || strings.HasPrefix(id, entry.short+"_") {
			cands = append(cands, entry.prefix+id)
		} else if id == prefixed || strings.HasPrefix(id, prefixed+"_") {
			cands = append(cands, strings.TrimPrefix(id, entry.prefix))
		}
	}
	return cands
}

func commandIDGroup(id string) string {
	if idx := strings.IndexByte(id, '_'); idx >= 0 {
		return id[:idx]
	}
	return id
}

// DynamicCommandGroup checks if a command group is dynamic (e.g. object, internal, new).
func DynamicCommandGroup(id string) bool {
	group := commandIDGroup(id)
	return group == "object" || group == "internal" || group == "new"
}

// AdminCommandGroup reports whether id belongs to a zqk-admin-only command group
// (healthchk, utility) that is stripped from the standard non-admin zqk binary
// while remaining spec-backed for zqk-admin and test binaries.
func AdminCommandGroup(id string) bool {
	group := commandIDGroup(id)
	return group == "healthchk" || group == "utility"
}
