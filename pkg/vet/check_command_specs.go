package vet

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CheckCommandSpecs validates:
// 1. Declarative command specs in .zqk/cli/specs/ parse as valid YAML and contain required schema fields (name, short or description).
// 2. All CLI commands defined in cmd/zqk/ are either backed by a spec in .zqk/cli/specs/ or baselined in .zqk/cli/command_spec_coverage_baseline.json.
// Any new, un-specced, and un-baselined command generates a SeverityError finding.
func CheckCommandSpecs(projectRoot string, cfg *GatesConfig, rootCmd any) ([]Finding, error) {
	return checkCommandSpecsWithCache(projectRoot, cfg, rootCmd, nil)
}

type commandSpecIndex struct {
	knownSpecs        map[string]string
	knownSpecsByName  map[string]string
	specMapsByCanonID map[string]map[string]any
	specMapsByName    map[string]map[string]any
}

func newCommandSpecIndex() *commandSpecIndex {
	return &commandSpecIndex{
		knownSpecs:        make(map[string]string),
		knownSpecsByName:  make(map[string]string),
		specMapsByCanonID: make(map[string]map[string]any),
		specMapsByName:    make(map[string]map[string]any),
	}
}

func checkCommandSpecsWithCache(projectRoot string, cfg *GatesConfig, rootCmd any, cache *RepoScanCache) ([]Finding, error) {
	specsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CLISpecsDir)
	if fi, err := fileutil.Stat(specsDir); err != nil || !fi.IsDir() {
		logging.LogSwallowedError(err)
		return nil, nil
	}

	idx, findings, err := walkAndIndexCommandSpecs(projectRoot, specsDir, cache)
	if err != nil {
		return nil, err
	}

	baselinePath := filepath.Join(projectRoot, paths.ProjectDataDir, "cli", "command_spec_coverage_baseline.json")
	seenMissingCmds := make(map[string]bool)

	if cmd, ok := rootCmd.(*cobra.Command); ok && cmd != nil {
		if dynamicFindings, handled := checkDynamicCommandSpecCoverage(cmd, specsDir, baselinePath, idx, seenMissingCmds); handled {
			findings = append(findings, dynamicFindings...)
			return findings, nil
		}
	}

	baselineMap := loadCommandSpecBaselineMap(projectRoot, baselinePath, cache)
	rootFindings := scanRootCommandsASTWithCache(projectRoot, idx.knownSpecs, idx.knownSpecsByName, baselineMap, seenMissingCmds, cache)
	findings = append(findings, rootFindings...)
	return findings, nil
}

func walkAndIndexCommandSpecs(projectRoot, specsDir string, cache *RepoScanCache) (*commandSpecIndex, []Finding, error) {
	idx := newCommandSpecIndex()
	var findings []Finding

	err := filepath.WalkDir(specsDir, func(path string, d fileutil.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == "_schemas" || name == "schemas" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if ext != ".yaml" && ext != ".yml" {
			return nil
		}
		// scheduler/convergence/*.yaml are sub-spec fragments for convergence_command.yaml
		if strings.Contains(path, "/scheduler/convergence/") || strings.Contains(path, "\\scheduler\\convergence\\") {
			return nil
		}

		rel := relPathOrFallback(projectRoot, path)
		data, err := cachedReadFile(projectRoot, path, cache)
		if err != nil {
			findings = append(findings, Finding{
				CheckID:  "command_spec/unreadable",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Message:  fmt.Sprintf("failed to read command spec: %v", err),
			})
			return nil
		}

		var specMap map[string]any
		if err := yaml.Unmarshal(data, &specMap); err != nil {
			findings = append(findings, Finding{
				CheckID:  "command_spec/syntax",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Message:  fmt.Sprintf("invalid YAML syntax in command spec: %v", err),
			})
			return nil
		}

		findings = append(findings, validateCommandSpecMap(rel, specMap)...)
		relToSpecs := relPathOrFallback(specsDir, path)
		indexCommandSpec(idx, rel, relToSpecs, specMap)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return idx, findings, nil
}

func indexCommandSpec(idx *commandSpecIndex, rel, relToSpecs string, specMap map[string]any) {
	canonicalID := canonicalCommandSpecID(relToSpecs)
	idx.knownSpecs[canonicalID] = rel
	idx.specMapsByCanonID[canonicalID] = specMap

	name := objects.GetString(specMap, "name")
	nameFields := strings.Fields(name)
	if len(nameFields) == 0 {
		return
	}

	dir := filepath.Dir(relToSpecs)
	firstWord := nameFields[0]
	if dir == "." || dir == "" {
		idx.knownSpecsByName[firstWord] = rel
		idx.specMapsByName[firstWord] = specMap
		canonName := canonicalCommandIDString(name)
		idx.knownSpecsByName[canonName] = rel
		idx.specMapsByName[canonName] = specMap
		return
	}

	scopedWord := canonicalCommandIDString(filepath.ToSlash(dir) + " " + firstWord)
	idx.knownSpecsByName[scopedWord] = rel
	idx.specMapsByName[scopedWord] = specMap
	canonScoped := canonicalCommandIDString(filepath.ToSlash(dir) + " " + name)
	idx.knownSpecsByName[canonScoped] = rel
	idx.specMapsByName[canonScoped] = specMap
}

func checkDynamicCommandSpecCoverage(
	cmd *cobra.Command,
	specsDir, baselinePath string,
	idx *commandSpecIndex,
	seenMissingCmds map[string]bool,
) ([]Finding, bool) {
	coverage, err := clipkg.AnalyzeCommandSpecCoverage(cmd, specsDir)
	if err != nil {
		return nil, false
	}
	if baseline, err := clipkg.LoadCommandSpecCoverageBaseline(baselinePath); err == nil {
		coverage = clipkg.ApplyCommandSpecCoverageBaseline(coverage, baseline, baselinePath)
	}

	var findings []Finding
	for _, missingCmd := range coverage.NewCommandsWithoutSpecs {
		seenMissingCmds[missingCmd] = true
		seenMissingCmds[canonicalCommandIDString(missingCmd)] = true
		findings = append(findings, Finding{
			CheckID:  "command_spec/missing",
			Suite:    "hygiene",
			Severity: SeverityError,
			File:     filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir),
			Message:  fmt.Sprintf("command %q lacks a declarative specification in .zqk/cli/specs/ (un-baselined command drift)", missingCmd),
		})
	}
	for _, missingSpec := range coverage.NewSpecsWithoutCommands {
		findings = append(findings, Finding{
			CheckID:  "command_spec/orphaned",
			Suite:    "hygiene",
			Severity: SeverityError,
			File:     missingSpec,
			Message:  fmt.Sprintf("command spec %q has no matching active CLI command (un-baselined spec drift)", missingSpec),
		})
	}

	parityFindings := verifyCommandTreeParity(cmd, idx.specMapsByCanonID, idx.specMapsByName, idx.knownSpecs)
	findings = append(findings, parityFindings...)
	return findings, true
}

func loadCommandSpecBaselineMap(projectRoot, baselinePath string, cache *RepoScanCache) map[string]bool {
	baselineMap := make(map[string]bool)
	baselineData, err := cachedReadFile(projectRoot, baselinePath, cache)
	if err != nil {
		return baselineMap
	}
	var baseline struct {
		CommandsWithoutSpecs []string `json:"commands_without_specs"`
		SpecsWithoutCommands []string `json:"specs_without_commands"`
	}
	if err := json.Unmarshal(baselineData, &baseline); err != nil {
		return baselineMap
	}
	for _, cmd := range baseline.CommandsWithoutSpecs {
		baselineMap[cmd] = true
		baselineMap[canonicalCommandIDString(cmd)] = true
	}
	return baselineMap
}

func scanRootCommandsASTWithCache(
	projectRoot string,
	knownSpecs map[string]string,
	knownSpecsByName map[string]string,
	baselineMap map[string]bool,
	seenMissingCmds map[string]bool,
	cache *RepoScanCache,
) []Finding {
	rootCmdsFile := filepath.Join(projectRoot, "cmd", "zqk", "app", "root_commands.go")
	if !fileutil.Exists(rootCmdsFile) {
		return nil
	}
	fset, node, _, err := cachedParseGoFile(projectRoot, rootCmdsFile, 0, cache)
	if err != nil {
		return nil
	}

	varToCmd, varToPos := collectRootCmdVarBindings(fset, node)

	var findings []Finding
	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel == nil || sel.Sel.Name != "AddCommand" {
			return true
		}
		xIdent, ok := sel.X.(*ast.Ident)
		if !ok || xIdent.Name != "rootCmd" {
			return true
		}

		for _, arg := range call.Args {
			var cmdName string
			var pos token.Position
			if ident, ok := arg.(*ast.Ident); ok {
				cmdName = varToCmd[ident.Name]
				pos = varToPos[ident.Name]
			} else if callArg, ok := arg.(*ast.CallExpr); ok {
				cmdName = inferCommandNameFromConstructor(callFunName(callArg))
				if cmdName == "" {
					if sel, ok := callArg.Fun.(*ast.SelectorExpr); ok {
						if xIdent, ok := sel.X.(*ast.Ident); ok {
							cmdName = xIdent.Name
						}
					}
				}
				pos = fset.Position(callArg.Pos())
			}

			if cmdName == "" || cmdName == "help" || cmdName == "completion" || cmdName == "internal" {
				continue
			}

			canonID := canonicalCommandIDString(cmdName)
			hasSpec := knownSpecs[canonID] != "" || knownSpecsByName[cmdName] != "" || knownSpecsByName[canonID] != ""
			if !hasSpec {
				isBaselined := baselineMap[cmdName] || baselineMap[canonID]
				if !isBaselined && !seenMissingCmds[cmdName] && !seenMissingCmds[canonID] {
					seenMissingCmds[cmdName] = true
					seenMissingCmds[canonID] = true
					relFile, relErr := filepath.Rel(projectRoot, rootCmdsFile)
					if relErr != nil {
						relFile = rootCmdsFile
					}
					findings = append(findings, Finding{
						CheckID:  "command_spec/missing",
						Suite:    "hygiene",
						Severity: SeverityError,
						File:     relFile,
						Line:     pos.Line,
						Message:  fmt.Sprintf("root command %q lacks a declarative specification in .zqk/cli/specs/ and is not in baseline", cmdName),
					})
				}
			}
		}
		return true
	})
	return findings
}

func collectRootCmdVarBindings(fset *token.FileSet, node *ast.File) (map[string]string, map[string]token.Position) {
	varToCmd := make(map[string]string)
	varToPos := make(map[string]token.Position)
	ast.Inspect(node, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for i, lhs := range assign.Lhs {
			ident, ok := lhs.(*ast.Ident)
			if !ok || i >= len(assign.Rhs) {
				continue
			}
			call, ok := assign.Rhs[i].(*ast.CallExpr)
			if !ok {
				continue
			}
			cmdName := inferCommandNameFromConstructor(callFunName(call))
			if cmdName == "" {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if xIdent, ok := sel.X.(*ast.Ident); ok {
						cmdName = xIdent.Name
					}
				}
			}
			if cmdName != "" {
				varToCmd[ident.Name] = cmdName
				varToPos[ident.Name] = fset.Position(assign.Pos())
			}
		}
		return true
	})
	return varToCmd, varToPos
}

func inferCommandNameFromConstructor(callName string) string {
	name := callName
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		name = name[idx+1:]
	}
	if strings.HasPrefix(name, "New") && (strings.HasSuffix(name, "Cmd") || strings.HasSuffix(name, "Command")) {
		raw := strings.TrimPrefix(name, "New")
		raw = strings.TrimSuffix(raw, "Cmd")
		raw = strings.TrimSuffix(raw, "Command")
		return strings.ToLower(raw)
	}
	return ""
}

func isCommandConstructorName(name string) bool {
	if strings.HasPrefix(name, "New") && (strings.HasSuffix(name, "Cmd") || strings.HasSuffix(name, "Command")) {
		return true
	}
	return false
}

func extractSubpackage(cmdDir, path string) string {
	rel, err := filepath.Rel(cmdDir, path)
	if err != nil {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) > 1 {
		return parts[0]
	}
	return ""
}

func resolveFullCommandPath(subpkg, primaryCmd string) string {
	if subpkg == "" || subpkg == "app" || subpkg == primaryCmd {
		return primaryCmd
	}
	return subpkg + " " + primaryCmd
}

func extractCommandNameFromFunc(fn *ast.FuncDecl) string {
	var cmdName string

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if cmdName != "" {
			return false
		}
		switch node := n.(type) {
		case *ast.CallExpr:
			callName := callFunName(node)
			if strings.HasSuffix(callName, "NewCommandBuilder") || strings.HasSuffix(callName, "NewCRUDCommandBuilder") {
				if len(node.Args) > 0 {
					if lit, ok := node.Args[len(node.Args)-1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						cmdName = strings.Trim(lit.Value, `"`)
						return false
					}
				}
			}
			if strings.HasPrefix(callName, "New") && strings.HasSuffix(callName, "CommandBuilder") {
				raw := strings.TrimPrefix(callName, "New")
				raw = strings.TrimSuffix(raw, "CommandBuilder")
				cmdName = strings.ToLower(raw)
				return false
			}
		case *ast.KeyValueExpr:
			if key, ok := node.Key.(*ast.Ident); ok && key.Name == "Use" {
				if val, ok := node.Value.(*ast.BasicLit); ok && val.Kind == token.STRING {
					cmdName = strings.Trim(val.Value, `"`)
					return false
				}
			}
		}
		return true
	})

	return cmdName
}

func canonicalCommandSpecID(relPath string) string {
	ext := filepath.Ext(relPath)
	raw := strings.TrimSuffix(relPath, ext)
	raw = strings.TrimSuffix(raw, "_command")
	raw = strings.TrimPrefix(raw, "CSPEC-")
	raw = strings.TrimSuffix(raw, "-command")
	return canonicalCommandIDString(raw)
}

func canonicalCommandIDString(s string) string {
	r := strings.NewReplacer(" ", "_", "-", "_", "/", "_", "\\", "_")
	parts := strings.Split(r.Replace(s), "_")
	var dedup []string
	for _, p := range parts {
		if p != "" && (len(dedup) == 0 || dedup[len(dedup)-1] != p) {
			dedup = append(dedup, p)
		}
	}
	return strings.Join(dedup, "_")
}

func validateCommandSpecMap(rel string, specMap map[string]any) []Finding {
	var findings []Finding

	name := objects.GetString(specMap, "name")
	short := objects.GetString(specMap, "short")
	desc := objects.GetString(specMap, "description")

	if strings.TrimSpace(name) == "" {
		findings = append(findings, Finding{
			CheckID:  "command_spec/schema",
			Suite:    "hygiene",
			Severity: SeverityError,
			File:     rel,
			Message:  "command spec missing required 'name' field",
		})
	}
	if strings.TrimSpace(short) == "" && strings.TrimSpace(desc) == "" {
		findings = append(findings, Finding{
			CheckID:  "command_spec/schema",
			Suite:    "hygiene",
			Severity: SeverityError,
			File:     rel,
			Message:  fmt.Sprintf("command spec %q missing required 'short' or 'description' field", name),
		})
	}

	findings = append(findings, validateCommandSpecFlags(rel, name, specMap["flags"])...)
	findings = append(findings, validateCommandSpecArgs(rel, name, specMap["args"])...)
	findings = append(findings, validateCommandSpecTraits(rel, name, specMap["required_traits"])...)
	return findings
}

func validateCommandSpecFlags(rel, name string, rawFlags any) []Finding {
	flagsList, ok := rawFlags.([]any)
	if !ok {
		return nil
	}
	var findings []Finding
	for i, item := range flagsList {
		flagMap, ok := item.(map[string]any)
		if !ok {
			findings = append(findings, Finding{
				CheckID:  "command_spec/flags",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Message:  fmt.Sprintf("command spec %q flag at index %d must be an object", name, i),
			})
			continue
		}
		flagName := objects.GetString(flagMap, "name")
		flagType := objects.GetString(flagMap, "type")
		flagDesc := objects.GetString(flagMap, "description")

		if strings.TrimSpace(flagName) == "" {
			findings = append(findings, Finding{
				CheckID:  "command_spec/flags",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Message:  fmt.Sprintf("command spec %q flag at index %d missing required 'name'", name, i),
			})
		}
		if strings.TrimSpace(flagType) == "" {
			findings = append(findings, Finding{
				CheckID:  "command_spec/flags",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Message:  fmt.Sprintf("command spec %q flag %q missing required 'type'", name, flagName),
			})
		}
		if strings.TrimSpace(flagDesc) == "" {
			findings = append(findings, Finding{
				CheckID:  "command_spec/flags",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Message:  fmt.Sprintf("command spec %q flag %q missing required 'description'", name, flagName),
			})
		}
		if sh := objects.GetString(flagMap, "shorthand"); len(sh) > 1 {
			findings = append(findings, Finding{
				CheckID:  "command_spec/flags",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Message:  fmt.Sprintf("command spec %q flag %q shorthand %q must be a single character", name, flagName, sh),
			})
		}
	}
	return findings
}

func validateCommandSpecArgs(rel, name string, rawArgs any) []Finding {
	argsMap, ok := rawArgs.(map[string]any)
	if !ok {
		return nil
	}
	argType, ok := argsMap["type"].(string)
	if !ok {
		return nil
	}
	validTypes := map[string]bool{
		"exact": true, "minimum": true, "maximum": true, "range": true, "no_args": true,
		"none": true, "arbitrary": true, "arbitrary_args": true, "any": true,
	}
	if validTypes[argType] {
		return nil
	}
	return []Finding{{
		CheckID:  "command_spec/args",
		Suite:    "hygiene",
		Severity: SeverityError,
		File:     rel,
		Message:  fmt.Sprintf("command spec %q has invalid args type %q", name, argType),
	}}
}

func validateCommandSpecTraits(rel, name string, rawTraits any) []Finding {
	traitsList, ok := rawTraits.([]any)
	if !ok {
		return nil
	}
	var findings []Finding
	for i, t := range traitsList {
		if tStr, ok := t.(string); !ok || strings.TrimSpace(tStr) == "" {
			findings = append(findings, Finding{
				CheckID:  "command_spec/traits",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Message:  fmt.Sprintf("command spec %q required_traits[%d] must be a non-empty string", name, i),
			})
		}
	}
	return findings
}

func verifyCommandTreeParity(
	root *cobra.Command,
	specMapsByCanonID map[string]map[string]any,
	specMapsByName map[string]map[string]any,
	knownSpecs map[string]string,
) []Finding {
	var findings []Finding

	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		cmdPath := cmd.CommandPath()
		trimmed := strings.TrimPrefix(cmdPath, "zqk ")
		canonID := canonicalCommandIDString(trimmed)

		specMap := specMapsByCanonID[canonID]
		specRel := knownSpecs[canonID]
		if specMap == nil {
			specMap = specMapsByName[trimmed]
			specRel = knownSpecs[canonicalCommandIDString(trimmed)]
		}

		if specMap != nil {
			parityFindings := checkCommandFlagAndAnnotationParity(cmd, specMap, specRel)
			findings = append(findings, parityFindings...)
		}

		for _, sub := range cmd.Commands() {
			walk(sub)
		}
	}

	for _, sub := range root.Commands() {
		walk(sub)
	}

	return findings
}

func checkCommandFlagAndAnnotationParity(cmd *cobra.Command, specMap map[string]any, relFile string) []Finding {
	var findings []Finding
	cmdPath := cmd.CommandPath()

	// 1. Check flags defined in spec
	if rawFlags, exists := specMap["flags"]; exists && rawFlags != nil {
		if flagsList, ok := rawFlags.([]any); ok {
			for _, item := range flagsList {
				if flagMap, ok := item.(map[string]any); ok {
					flagName, _ := flagMap["name"].(string)
					if flagName != "" {
						if cmd.Flags().Lookup(flagName) == nil && cmd.PersistentFlags().Lookup(flagName) == nil {
							findings = append(findings, Finding{
								CheckID:  "command_spec/flag_missing",
								Suite:    "hygiene",
								Severity: SeverityWarn,
								File:     relFile,
								Message:  fmt.Sprintf("runtime command %q missing flag %q defined in specification", cmdPath, flagName),
							})
						}
					}
				}
			}
		}
	}

	// 2. Check orchestration requirements annotations
	checkAnnotation := func(specKey, annKey string) {
		if specVal, ok := specMap[specKey].(bool); ok {
			annVal := strings.ToLower(cmd.Annotations[annKey])
			if specVal && annVal == "false" {
				findings = append(findings, Finding{
					CheckID:  "command_spec/annotation_drift",
					Suite:    "hygiene",
					Severity: SeverityWarn,
					File:     relFile,
					Message:  fmt.Sprintf("runtime command %q annotation %s is false but spec specifies %s: true", cmdPath, annKey, specKey),
				})
			} else if !specVal && annVal == "true" {
				findings = append(findings, Finding{
					CheckID:  "command_spec/annotation_drift",
					Suite:    "hygiene",
					Severity: SeverityWarn,
					File:     relFile,
					Message:  fmt.Sprintf("runtime command %q annotation %s is true but spec specifies %s: false", cmdPath, annKey, specKey),
				})
			}
		}
	}

	checkAnnotation("requires_storage", "zqk.requires_storage")
	checkAnnotation("requires_session", "zqk.requires_session")
	checkAnnotation("requires_scheduler_check", "zqk.requires_scheduler_check")

	return findings
}
