package vet

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CheckCLIBuilders verifies:
//  1. Every declarative command spec in .zqk/cli/specs/ has a generated builder in pkg/cli/bldr_cli_cmd_v1/.
//  2. Command constructors in cmd/zqk/ follow the established builder pattern (using bldr_cli_cmd_v1 or clipkg.ApplyBuilder)
//     rather than constructing ad-hoc &cobra.Command structs directly for specced or un-baselined commands.
func CheckCLIBuilders(projectRoot string, cfg *GatesConfig, rootCmd any) ([]Finding, error) {
	return checkCLIBuildersWithCache(projectRoot, cfg, rootCmd, nil)
}

func checkCLIBuildersWithCache(projectRoot string, cfg *GatesConfig, rootCmd any, cache *RepoScanCache) ([]Finding, error) {
	var findings []Finding

	specsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CLISpecsDir)
	buildersDir := filepath.Join(projectRoot, "pkg", "cli", "bldr_cli_cmd_v1")
	baselinePath := filepath.Join(projectRoot, paths.ProjectDataDir, "cli", "command_spec_coverage_baseline.json")

	// Index existing builders in pkg/cli/bldr_cli_cmd_v1
	knownBuilders, err := indexGeneratedCLIBuilders(projectRoot, buildersDir, cache)
	if err != nil {
		return nil, err
	}

	// 1. Check spec -> builder existence
	speccedCommands, specFindings, err := auditCLISpecBuilders(projectRoot, specsDir, knownBuilders)
	if err != nil {
		return nil, err
	}
	findings = append(findings, specFindings...)

	// 2. Identify new un-baselined commands via live Cobra root if available
	newCommandsMap, err := collectNewUnbaselinedCommands(rootCmd, specsDir, baselinePath)
	if err != nil {
		return nil, err
	}

	// 3. Check cmd/zqk/ command constructors for specced or un-baselined commands
	cmdFindings, err := auditCLIBuilderConstructors(projectRoot, speccedCommands, newCommandsMap, cache)
	if err != nil {
		return nil, err
	}
	findings = append(findings, cmdFindings...)

	return findings, nil
}

func indexGeneratedCLIBuilders(projectRoot, buildersDir string, cache *RepoScanCache) (map[string]bool, error) {
	knownBuilders := make(map[string]bool)
	var visitedPaths []string
	if fi, err := fileutil.Stat(buildersDir); err == nil && fi.IsDir() {
		if walkErr := filepath.WalkDir(buildersDir, func(path string, d fileutil.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			if _, err := cachedReadFile(projectRoot, path, cache); err != nil {
				return fmt.Errorf("read builder %s: %w", path, err)
			}
			_, fullNode, _, err := cachedParseGoFile(projectRoot, path, 0, cache)
			if err != nil {
				return fmt.Errorf("parse builder %s: %w", path, err)
			}
			visitedPaths = append(visitedPaths, path)
			for _, decl := range fullNode.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name != nil {
					knownBuilders[strings.ToLower(fn.Name.Name)] = true
				}
			}
			if len(visitedPaths) >= hygieneFileChunkSize {
				cache.evictPaths(visitedPaths)
				visitedPaths = visitedPaths[:0]
			}
			return nil
		}); walkErr != nil {
			return nil, fmt.Errorf("index generated builders in %s: %w", buildersDir, walkErr)
		}
		if len(knownBuilders) > hygieneFileChunkSize && len(visitedPaths) > 0 {
			cache.evictPaths(visitedPaths)
		}
	}
	return knownBuilders, nil
}

func auditCLISpecBuilders(projectRoot, specsDir string, knownBuilders map[string]bool) (map[string]bool, []Finding, error) {
	speccedCommands := make(map[string]bool)
	var findings []Finding
	if fi, err := fileutil.Stat(specsDir); err == nil && fi.IsDir() {
		if walkErr := filepath.WalkDir(specsDir, func(path string, d fileutil.DirEntry, walkErr error) error {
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
			if strings.Contains(path, "/scheduler/convergence/") || strings.Contains(path, "\\scheduler\\convergence\\") {
				return nil
			}

			relToSpecs, relErr := filepath.Rel(specsDir, path)
			if relErr != nil {
				relToSpecs = path
			}
			baseName := strings.TrimSuffix(relToSpecs, ext)
			baseName = strings.TrimSuffix(baseName, "_command")
			baseName = strings.ReplaceAll(baseName, string(filepath.Separator), "_")
			baseName = strings.ReplaceAll(baseName, "/", "_")
			baseName = strings.ReplaceAll(baseName, "-", "_")

			canonSpec := canonicalCommandIDString(baseName)
			speccedCommands[canonSpec] = true

			expectedBuilderName := strings.ToLower(fmt.Sprintf("New%sCommandBuilder", toCamelCase(baseName)))
			if !knownBuilders[expectedBuilderName] {
				relSpec, specRelErr := filepath.Rel(projectRoot, path)
				if specRelErr != nil {
					relSpec = path
				}
				findings = append(findings, Finding{
					CheckID:  "cli/missing_builder",
					Suite:    "hygiene",
					Severity: SeverityError,
					File:     relSpec,
					Message:  fmt.Sprintf("command spec %q is missing builder func %s in pkg/cli/bldr_cli_cmd_v1/", baseName, fmt.Sprintf("New%sCommandBuilder()", toCamelCase(baseName))),
				})
			}
			return nil
		}); walkErr != nil {
			return nil, nil, fmt.Errorf("index command specs in %s: %w", specsDir, walkErr)
		}
	}
	return speccedCommands, findings, nil
}

func collectNewUnbaselinedCommands(rootCmd any, specsDir, baselinePath string) (map[string]bool, error) {
	newCommandsMap := make(map[string]bool)
	cmd, ok := rootCmd.(*cobra.Command)
	if !ok || cmd == nil {
		return newCommandsMap, nil
	}
	coverage, err := clipkg.AnalyzeCommandSpecCoverage(cmd, specsDir)
	if err != nil {
		return nil, fmt.Errorf("analyze command spec coverage: %w", err)
	}
	baseline, err := clipkg.LoadCommandSpecCoverageBaseline(baselinePath)
	switch {
	case err == nil:
		coverage = clipkg.ApplyCommandSpecCoverageBaseline(coverage, baseline, baselinePath)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("load command spec coverage baseline %s: %w", baselinePath, err)
	}
	for _, missingCmd := range coverage.NewCommandsWithoutSpecs {
		newCommandsMap[missingCmd] = true
		newCommandsMap[canonicalCommandIDString(missingCmd)] = true
	}
	return newCommandsMap, nil
}

func auditCLIBuilderConstructors(projectRoot string, speccedCommands, newCommandsMap map[string]bool, cache *RepoScanCache) ([]Finding, error) {
	var findings []Finding
	cmdDir := filepath.Join(projectRoot, "cmd", "zqk")
	if fi, err := fileutil.Stat(cmdDir); err != nil || !fi.IsDir() {
		logging.LogSwallowedError(err)
		return findings, nil
	}

	err := filepath.WalkDir(cmdDir, func(path string, d fileutil.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		src, err := cachedReadFile(projectRoot, path, cache)
		if err != nil {
			return fmt.Errorf("read command source %s: %w", path, err)
		}
		if isGeneratedCode(src) {
			return nil
		}

		fset, fileNode, _, err := cachedParseGoFile(projectRoot, path, 0, cache)
		if err != nil {
			return fmt.Errorf("parse command source %s: %w", path, err)
		}

		relFile, relErr := filepath.Rel(projectRoot, path)
		if relErr != nil {
			relFile = path
		}
		subpkg := extractSubpackage(cmdDir, path)

		for _, decl := range fileNode.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil || fn.Body == nil || !isCommandConstructorName(fn.Name.Name) {
				continue
			}

			cmdName := extractCommandNameFromFunc(fn)
			cmdFields := strings.Fields(cmdName)
			if len(cmdFields) == 0 {
				continue
			}
			primaryCmd := cmdFields[0]
			fullCmdPath := resolveFullCommandPath(subpkg, primaryCmd)

			fnStem := strings.TrimPrefix(fn.Name.Name, "New")
			fnStem = strings.TrimSuffix(fnStem, "Cmd")
			fnStem = strings.TrimSuffix(fnStem, "Command")
			fnCanon := canonicalCommandIDString(fnStem)
			subpkgCanon := canonicalCommandIDString(subpkg)

			var canonID string
			if strings.HasPrefix(fnCanon, subpkgCanon) {
				canonID = fnCanon
			} else {
				canonID = subpkgCanon + fnCanon
			}
			shortID := canonicalCommandIDString(primaryCmd)

			isSpecced := speccedCommands[canonID] || (subpkg == "" && speccedCommands[shortID])
			isNewDrift := newCommandsMap[fullCmdPath] || newCommandsMap[primaryCmd] || newCommandsMap[canonID] || newCommandsMap[shortID]

			if !isSpecced && !isNewDrift {
				continue
			}

			violates, line := checkDirectCobraInstantiation(fn, fset)
			if violates {
				findings = append(findings, Finding{
					CheckID:  "cli/builder_pattern_violation",
					Suite:    "hygiene",
					Severity: SeverityError,
					File:     relFile,
					Line:     line,
					Message: fmt.Sprintf("command constructor %s directly instantiates &cobra.Command for %q (%s); must adopt bldr_cli_cmd_v1 builder pattern or clipkg.ApplyBuilder",
						fn.Name.Name, primaryCmd, fullCmdPath),
				})
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return findings, nil
}

// toCamelCase converts snake_case or kebab-case to CamelCase.
func toCamelCase(s string) string {
	s = strings.ReplaceAll(s, "-", "_")
	parts := strings.Split(s, "_")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[0:1]) + p[1:]
		}
	}
	return strings.Join(parts, "")
}

// checkDirectCobraInstantiation returns true if the function directly constructs &cobra.Command
// without using bldr_cli_cmd_v1 or clipkg builder wrappers.
func checkDirectCobraInstantiation(fn *ast.FuncDecl, fset *token.FileSet) (bool, int) {
	usesBuilder := false
	hasDirectCobraLit := false
	directCobraLine := 0

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			callName := callFunName(node)
			if strings.Contains(callName, "CommandBuilder") ||
				strings.HasPrefix(callName, "ApplyBuilder") ||
				strings.HasSuffix(callName, "ApplyBuilder") {
				usesBuilder = true
			}
		case *ast.CompositeLit:
			if sel, ok := node.Type.(*ast.SelectorExpr); ok {
				if sel.Sel != nil && sel.Sel.Name == "Command" {
					if xIdent, ok := sel.X.(*ast.Ident); ok && xIdent.Name == "cobra" {
						hasDirectCobraLit = true
						directCobraLine = fset.Position(node.Pos()).Line
					}
				}
			}
		}
		return true
	})

	if hasDirectCobraLit && !usesBuilder {
		return true, directCobraLine
	}
	return false, 0
}
