package vet

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func countFindingsByCheckID(findings []Finding) map[string]int {
	ids := make(map[string]int, len(findings))
	for _, f := range findings {
		ids[f.CheckID]++
	}
	return ids
}

func TestVetBoundary_CommandSpecsSchemaAndDynamicParity(t *testing.T) {
	root := t.TempDir()
	specsDir := filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir)

	writeVetTestFile(t, root, specsDir+"/bad_yaml.yaml", ":\n  - [\n")
	writeVetTestFile(t, root, specsDir+"/missing_fields.yaml", "flags:\n  - not_a_map\n  - name: ''\n    shorthand: ab\nargs:\n  type: bogus_arg_type\nrequired_traits:\n  - ''\n  - 42\n")
	writeVetTestFile(t, root, specsDir+"/agent/status_command.yaml", "name: status\nshort: Agent status\nrequires_storage: true\nrequires_session: false\nrequires_scheduler_check: true\nflags:\n  - name: verbose\n    type: bool\n    description: verbose output\n")
	writeVetTestFile(t, root, specsDir+"/orphan_command.yaml", "name: orphan\nshort: Orphan spec\nargs:\n  type: exact\n")
	writeVetTestFile(t, root, filepath.Join(paths.ProjectDataDir, "cli", "command_spec_coverage_baseline.json"), `{"commands_without_specs":[],"specs_without_commands":[]}`)

	rootCmd := &cobra.Command{Use: "zqk"}
	agentCmd := &cobra.Command{Use: "agent", Short: "Agent group"}
	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Status subcommand",
		Annotations: map[string]string{
			"zqk.requires_storage":         "false",
			"zqk.requires_session":         "true",
			"zqk.requires_scheduler_check": "false",
		},
	}
	agentCmd.AddCommand(statusCmd)
	driftCmd := &cobra.Command{Use: "undocumented", Short: "No spec"}
	rootCmd.AddCommand(agentCmd, driftCmd)

	findings, err := CheckCommandSpecs(root, DefaultConfig(), rootCmd)
	require.NoError(t, err)

	ids := countFindingsByCheckID(findings)
	assert.GreaterOrEqual(t, ids["command_spec/syntax"], 1)
	assert.GreaterOrEqual(t, ids["command_spec/schema"], 2)
	assert.GreaterOrEqual(t, ids["command_spec/flags"], 4)
	assert.GreaterOrEqual(t, ids["command_spec/args"], 1)
	assert.GreaterOrEqual(t, ids["command_spec/traits"], 2)
	assert.GreaterOrEqual(t, ids["command_spec/missing"], 1)
	assert.GreaterOrEqual(t, ids["command_spec/orphaned"], 1)
	assert.GreaterOrEqual(t, ids["command_spec/flag_missing"], 1)
	assert.GreaterOrEqual(t, ids["command_spec/annotation_drift"], 3)
}

func TestVetBoundary_CommandSpecsASTAndBuildersErrors(t *testing.T) {
	root := t.TempDir()
	specsDir := filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir)
	writeVetTestFile(t, root, specsDir+"/known_command.yaml", "name: known\nshort: Known\n")
	writeVetTestFile(t, root, filepath.Join(paths.ProjectDataDir, "cli", "command_spec_coverage_baseline.json"), `{"commands_without_specs":["baselined"]}`)
	writeVetTestFile(t, root, "cmd/zqk/app/root_commands.go", `package app
func wire() {
	b := pkg.NewBaselinedCmd()
	m := extra.Build()
	rootCmd.AddCommand(b, m, NewHelpCmd(), NewFreshCmd())
}
`)

	findings, err := CheckCommandSpecs(root, DefaultConfig(), nil)
	require.NoError(t, err)
	assert.Len(t, findings, 2)

	// Parse error in root_commands.go returns empty AST findings cleanly.
	writeVetTestFile(t, root, "cmd/zqk/app/root_commands.go", "package app\nfunc (\n")
	findings2, err := CheckCommandSpecs(root, DefaultConfig(), nil)
	require.NoError(t, err)
	assert.Empty(t, findings2)

	// Invalid baseline JSON fails closed in collectNewUnbaselinedCommands.
	badBaseRoot := t.TempDir()
	writeVetTestFile(t, badBaseRoot, specsDir+"/x_command.yaml", "name: x\nshort: X\n")
	writeVetTestFile(t, badBaseRoot, filepath.Join(paths.ProjectDataDir, "cli", "command_spec_coverage_baseline.json"), "{bad")
	_, bErr := CheckCLIBuilders(badBaseRoot, DefaultConfig(), &cobra.Command{Use: "zqk"})
	assert.Error(t, bErr)

	// Syntax error in cmd/zqk/ fails closed in auditCLIBuilderConstructors.
	badCmdRoot := t.TempDir()
	writeVetTestFile(t, badCmdRoot, "cmd/zqk/bad/broken.go", "package bad\nfunc (\n")
	_, cErr := CheckCLIBuilders(badCmdRoot, DefaultConfig(), nil)
	assert.Error(t, cErr)
}

func TestVetBoundary_CLIBuildersChunkEvictionAndApplyBuilder(t *testing.T) {
	root := t.TempDir()
	for i := 0; i <= hygieneFileChunkSize+1; i++ {
		writeVetTestFile(t, root, fmt.Sprintf("pkg/cli/bldr_cli_cmd_v1/b%03d.go", i), fmt.Sprintf("package bldr_cli_cmd_v1\n\nfunc NewCmd%03dCommandBuilder() {}\n", i))
	}
	specsDir := filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir)
	writeVetTestFile(t, root, specsDir+"/cmd000_command.yaml", "name: cmd000\nshort: Cmd000\n")
	writeVetTestFile(t, root, "cmd/zqk/cmd000/cmd000.go", `package cmd000
import "github.com/spf13/cobra"
func NewCmd000Cmd() *cobra.Command {
	c := &cobra.Command{Use: "cmd000"}
	clipkg.ApplyBuilder(c)
	return c
}
`)
	findings, err := checkCLIBuildersWithCache(root, DefaultConfig(), nil, NewRepoScanCache(root))
	require.NoError(t, err)
	assert.Empty(t, findings)

	// Exercise extractCommandNameFromFunc for NewCommandBuilder & NewCRUDCommandBuilder.
	fset := token.NewFileSet()
	src := `package demo
func NewAlphaCmd() { _ = clipkg.NewCommandBuilder("a", "alpha") }
func NewBetaCmd() { _ = clipkg.NewCRUDCommandBuilder("beta") }
`
	f, err := parser.ParseFile(fset, "demo.go", src, 0)
	require.NoError(t, err)
	assert.Equal(t, "alpha", extractCommandNameFromFunc(f.Decls[0].(*ast.FuncDecl)))
	assert.Equal(t, "beta", extractCommandNameFromFunc(f.Decls[1].(*ast.FuncDecl)))
}

func TestVetBoundary_CEFParityAndDocScrutinyEdges(t *testing.T) {
	root := t.TempDir()
	// Make CEF follow-up path a directory so fileutil.ReadFile fails.
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, filepath.FromSlash(cefFollowUpDocRelPath)), paths.DirPerm755))
	dirFindings := checkCEFFollowUpSummaryParity(root)
	require.Len(t, dirFindings, 1)
	assert.Contains(t, dirFindings[0].Message, "failed to read CEF follow-up inventory")

	assert.False(t, isMarkdownSeparatorRow(nil))
	assert.Nil(t, splitMarkdownTableCells("plain text"))

	// Missing summary heading.
	missingHead := validateCEFFollowUpSummaryParity("| F-SEC-01 | desc | Applied | note |\n")
	require.NotEmpty(t, missingHead)
	assert.Contains(t, missingHead[0].Message, "missing")

	// Malformed rows, duplicates, invalid counts, unexpected dispositions, count mismatches.
	badDoc := strings.Join([]string{
		"## Summary",
		"| Disposition | Count |",
		"| --- | --- |",
		"| OnlyOneCol |",
		"| BogusDisp | 1 |",
		"| Applied | -2 |",
		"| Applied | 2 |",
		"| Applied | 3 |",
		"| Still open | 0 |",
		"| Total | 99 |",
		"## Inventory",
		"| F-SEC-01 | short |",
		"| F-SEC-02 | desc | Applied | ok |",
		"| F-SEC-02 | dup | Applied | ok |",
		"| F-SEC-03 | desc | UnknownDisp | ok |",
	}, "\n")
	badFindings := validateCEFFollowUpSummaryParity(badDoc)
	assert.GreaterOrEqual(t, len(badFindings), 8)
}

func TestVetBoundary_DocScrutinyBudgetsLeaksAndAcronyms(t *testing.T) {
	defaultBudgets := resolveDocScrutinyBudgets(nil)
	assert.Equal(t, 4000, defaultBudgets.maxConceptChars)
	assert.Equal(t, 8000, defaultBudgets.maxArchChars)

	cfg := DefaultConfig()
	cfg.DocScrutiny.MaxTopicCharsConcept = 20
	cfg.DocScrutiny.MaxTopicCharsArchitecture = 25
	cfg.DocScrutiny.FailOnTopicOverflow = true
	cfg.DocScrutiny.CheckPackageREADMECatalog = false

	root := t.TempDir()
	fakeKernelID := "BLI" + "-" + "179" + strings.Repeat("1", 16) + "-abcdef12"
	fakeCycle := "Cycle " + "42" + " achievement summary"
	docBody := strings.Join([]string{
		"This introduction text deliberately exceeds twenty characters in length.",
		"",
		"## Oversized Topic",
		"This topic body also deliberately exceeds the configured character budget.",
		"```yaml",
		"yaml_id: " + fakeKernelID,
		"```",
		"Leaked outside code block: " + fakeKernelID,
		fakeCycle,
		"VDS means virtual dataset in this wrong doc.",
	}, "\n")
	writeVetTestFile(t, root, "docs/architecture/design.md", docBody)
	writeVetTestFile(t, root, "docs/releases/v1.md", docBody)

	findings, err := CheckDocumentationQuality(root, cfg)
	require.NoError(t, err)
	ids := countFindingsByCheckID(findings)
	assert.GreaterOrEqual(t, ids[checkIDTopicBudget], 2)
	assert.Equal(t, 1, ids[checkIDKernelIDLeak])
	assert.Equal(t, 1, ids[checkIDCycleNarrative])
	assert.Equal(t, 1, ids[checkIDBadAcronym])
}

func TestVetBoundary_DuplicationClosuresSequencesAndMapDrift(t *testing.T) {
	root := t.TempDir()
	src := `package dupcase
var topClosure = func() int {
	a := 1
	b := 2
	return a + b
}
var ignoredIntMap = map[int]string{1: "a", 2: "b", 3: "c"}
var typedStrMap map[string]int = map[string]int{"alpha": 1, "beta": 2, "gamma": 3}
func ExternDecl()
func UsesMapDirectly(k string) int { return typedStrMap[k] }
func MultiLineSeqA(x int) int {
	x = x + 10
	if x > 0 {
		x = x + 1
		x = x + 2
		x = x + 3
	}
	if x < 100 {
		x = x * 2
	}
	return x
}
func MultiLineSeqB(x int) int {
	x = x + 20
	if x > 0 {
		x = x + 1
		x = x + 2
		x = x + 3
	}
	if x < 100 {
		x = x * 2
	}
	return x
}
func HasInnerClosure() int {
	fn := func() int {
		v := 1
		return v
	}
	return fn()
}
`
	writeVetTestFile(t, root, "pkg/dupcase/dup.go", src)
	cfg := DefaultConfig()
	cfg.Hygiene.DupMinStatements = 2
	cfg.Hygiene.DupMinLines = 3
	findings, err := CheckDuplication(root, []string{"pkg/dupcase/dup.go", "pkg/dupcase/missing.go"}, cfg)
	require.NoError(t, err)
	assert.NotEmpty(t, findings)
	assert.Nil(t, auditMapKeyReferenceDrift(token.NewFileSet(), "x.go", nil))

	// Exercise expandSequenceMatch edge guards directly (same offset, swapped indices, overlap, full-body skip, dedup).
	seqs := []FuncSequence{
		{File: "a.go", Name: "F1", Line: 1, Stmts: []StmtItem{
			{CleanText: "s1", Lines: 3, Line: 2},
			{CleanText: "s2", Lines: 3, Line: 5},
			{CleanText: "s1", Lines: 3, Line: 8},
			{CleanText: "s2", Lines: 3, Line: 11},
		}},
		{File: "b.go", Name: "F2", Line: 1, Stmts: []StmtItem{
			{CleanText: "s1", Lines: 3, Line: 2},
			{CleanText: "s2", Lines: 3, Line: 5},
		}},
	}
	reported := make(map[string]bool)
	_, okSame := expandSequenceMatch(seqs, kgramOccur{0, 0}, kgramOccur{0, 0}, 3, reported)
	assert.False(t, okSame)
	_, okSwap := expandSequenceMatch(seqs, kgramOccur{1, 0}, kgramOccur{0, 0}, 3, reported)
	assert.True(t, okSwap)
	_, okDup := expandSequenceMatch(seqs, kgramOccur{0, 0}, kgramOccur{1, 0}, 3, reported)
	assert.False(t, okDup)
}

func seedOkAndBrokenGoPackage(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeVetTestFile(t, root, "pkg/m/ok.go", "package m\n\nfunc Ok() {}\n")
	writeVetTestFile(t, root, "pkg/m/broken.go", "package m\nfunc (\n")
	return root
}

func TestVetBoundary_QAASTScanCacheConfigAndPayloadDefaults(t *testing.T) {
	root := seedOkAndBrokenGoPackage(t)

	// QAAST edge paths: default targets fail closed when 0 files found, non-.go/blank skipped, missing recursive, non-dir recursive, directory target, dedup, audit error.
	_, err := CheckQAAST(root, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scanned 0 Go files")
	fSkip, err := CheckQAAST(root, []string{"  ", "notes.txt", "missing_dir"})
	require.NoError(t, err)
	assert.Empty(t, fSkip)
	_, err = CheckQAAST(root, []string{"missing/..."})
	assert.Error(t, err)
	_, err = CheckQAAST(root, []string{"pkg/m/ok.go/..."})
	assert.Error(t, err)
	fDedup, err := CheckQAAST(root, []string{"pkg/m/ok.go", "pkg/m/ok.go"})
	require.NoError(t, err)
	assert.Empty(t, fDedup)
	_, err = CheckQAAST(root, []string{"pkg/m"})
	assert.Error(t, err)
	assert.Equal(t, suiteQAAST, qaASTCheckID(""))
	assert.Equal(t, "qa_ast/x", qaASTCheckID("x"))
	assert.False(t, isBlockingQAASTSeverity("low"))
	assert.True(t, isBlockingQAASTSeverity("HIGH"))

	// LoadConfig explicit missing & invalid YAML.
	_, err = LoadConfig(root, filepath.Join(root, "does-not-exist.yaml"))
	assert.Error(t, err)
	badCfgPath := writeVetTestFile(t, root, "bad_gates.yaml", ":\n  - [\n")
	_, err = LoadConfig(root, badCfgPath)
	assert.Error(t, err)
}

func TestVetBoundary_ScanCachePrintReportAndTreePayloadDefaults(t *testing.T) {
	root := seedOkAndBrokenGoPackage(t)
	writeVetTestFile(t, root, "docs/quality/codebase_evaluation/skip.md", "tiny")
	writeVetTestFile(t, root, "docs/guide/template.md", strings.Repeat("x", 60)+" TODO_OVERWRITE\n")

	// ScanCache hits/misses/errors/eviction + nil PrintReport + Tree/Payload defaults.
	cache := NewRepoScanCache(root)
	_, err := cache.ReadFile("pkg/m/ok.go")
	require.NoError(t, err)
	_, err = cache.ReadFile("pkg/m/ok.go")
	require.NoError(t, err)
	_, err = cache.ReadFile("pkg/m/missing.go")
	assert.Error(t, err)
	_, _, _, err = cache.ParseGoFile("pkg/m/ok.go", 0)
	require.NoError(t, err)
	_, _, _, err = cache.ParseGoFile("pkg/m/ok.go", 0)
	require.NoError(t, err)
	_, _, _, err = cache.ParseGoFile("pkg/m/broken.go", 0)
	assert.Error(t, err)
	_, _, _, err = cache.ParseGoFile("pkg/m/missing.go", 0)
	assert.Error(t, err)
	cache.evictPaths([]string{"pkg/m/ok.go"})
	assert.GreaterOrEqual(t, cache.Stats().FileReadHits, int64(1))
	assert.GreaterOrEqual(t, cache.Stats().ASTParseHits, int64(1))

	var nilBuf bytes.Buffer
	NewRunner(root, nil).PrintReport(nil, nil)
	NewRunner(root, nil).PrintReport(&nilBuf, nil)
	assert.Empty(t, nilBuf.String())

	tpFindings, err := CheckTreePolice(root, nil)
	require.NoError(t, err)
	assert.NotEmpty(t, tpFindings)
	plFindings, err := CheckPayload(root, nil)
	require.NoError(t, err)
	assert.NotEmpty(t, plFindings)
	matches, err := runGitGrep(root, "   ", nil)
	require.NoError(t, err)
	assert.Empty(t, matches)
	assert.False(t, goModDeclaresModule("// comment only\n", "github.com/zqk-os/zqk"))
}

func TestVetBoundary_RunnerDocsChunkedAndErrorPropagation(t *testing.T) {
	root := t.TempDir()
	writeVetTestFile(t, root, "docs/guide.md", "# Guide\n\nValid short doc.\n")
	writeVetTestFile(t, root, "pkg/ok/ok.go", "package ok\n\nfunc Ok() {}\n")
	writeVetTestFile(t, root, filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir, "_schemas", "skip.yaml"), "name: skip\n")
	writeVetTestFile(t, root, filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir, "scheduler", "convergence", "frag.yaml"), "name: frag\n")
	writeVetTestFile(t, root, filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir, "ok_command.yaml"), "name: ok\nshort: Ok\nargs:\n  type: 123\n")
	writeVetTestFile(t, root, "pkg/cli/bldr_cli_cmd_v1/ok.go", "package bldr_cli_cmd_v1\n\nfunc NewOkCommandBuilder() {}\n")
	writeVetTestFile(t, root, "cmd/zqk/ok/ok_test.go", "package ok\n")
	writeVetTestFile(t, root, "cmd/zqk/app/root_commands.go", `package app
func wire() {
	x := 1
	a, b := pair()
	otherCmd.AddCommand(a, b, x)
}
`)
	writeVetTestFile(t, root, filepath.Join(paths.ProjectDataDir, "cli", "command_spec_coverage_baseline.json"), "{bad")

	// Direct "docs" suite through Runner.Run.
	docCfg := DefaultConfig()
	docCfg.DocScrutiny.CheckPackageREADMECatalog = false
	rep, err := NewRunner(root, docCfg).Run(RunOptions{Suites: []string{"docs"}})
	require.NoError(t, err)
	assert.True(t, rep.Passed)

	// Chunked hygiene with CommandSpecs + CLIBuilders enabled and one file check disabled.
	cfg := makeAllEnabledHygieneConfig()
	cfg.Hygiene.CheckCommandSpecs = true
	cfg.Hygiene.CheckCLIBuilders = true
	cfg.Hygiene.CheckCLINames = false
	r := NewRunner(root, cfg)
	_, err = r.runHygieneChunkedWithCache([]string{"pkg/ok/ok.go"}, nil, NewRepoScanCache(root))
	require.NoError(t, err)

	// Directory named *.go forces non-NotExist ReadFile error across checkers and chunked runner.
	dirGo := "pkg/ok/dir.go"
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, dirGo), paths.DirPerm755))
	_, err = r.runHygieneChunkedWithCache([]string{dirGo}, nil, NewRepoScanCache(root))
	assert.Error(t, err)
	_, err = r.runHygieneChunkedWithCache([]string{"pkg/ok/ok.go"}, []string{dirGo}, NewRepoScanCache(root))
	assert.Error(t, err)
	_, err = CheckDuplication(root, []string{dirGo}, DefaultConfig())
	assert.Error(t, err)
	_, err = CheckMagicBuffers(root, []string{"pkg/ok/missing.go", dirGo}, DefaultConfig())
	assert.Error(t, err)
	_, err = CheckImperativeBlankValidation(root, []string{"pkg/ok/missing.go", dirGo}, DefaultConfig())
	assert.Error(t, err)
	_, err = CheckVendorNeutralCore(root, []string{"pkg/storage/dir.go"}, DefaultConfig())
	assert.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, "pkg/storage/dir.go"), paths.DirPerm755))
	_, err = CheckVendorNeutralCore(root, []string{"pkg/storage/dir.go"}, DefaultConfig())
	assert.Error(t, err)
}

func TestVetBoundary_AntipatternsAllocFormattingAndDuplicationEdges(t *testing.T) {
	root := t.TempDir()
	src := `package edge
import "strings"
const (
	KAlpha = "alpha"
	KBeta  = "beta"
	KGamma = "gamma"
	KInherited
)
var myMap = map[string]int{KAlpha: 1, KBeta: 2, KGamma: 3}
func OneLiner() int { a := 1; b := 2; c := 3; d := 4; return a + b + c + d }
func LeftSideMapDrift(x string) bool { return KAlpha == x || KBeta == x }
func AllocAndBlankEdges(n int, s string) error {
	_ = make(chan int, n+1)
	if n == 1 { return nil }
	if getBox().TrimSpace(s) == "" { return nil }
	if customLen(s) == 0 { return nil }
	if len(strings.TrimSpace(s)) == n { return nil }
	if strings.TrimSpace(s) == "" { return nil }
	return nil
}
`
	writeVetTestFile(t, root, "pkg/edge/edge.go", src)

	allocFindings, err := CheckAllocSizeOverflow(root, []string{"pkg/edge/missing.go", "pkg/edge/edge.go"}, DefaultConfig())
	require.NoError(t, err)
	assert.Empty(t, allocFindings)

	antiFindings, err := CheckImperativeBlankValidation(root, []string{"pkg/edge/edge.go"}, DefaultConfig())
	require.NoError(t, err)
	assert.Empty(t, antiFindings)

	dupCfg := DefaultConfig()
	dupCfg.Hygiene.DupMinStatements = 3
	dupCfg.Hygiene.DupMinLines = 10
	dupFindings, err := CheckDuplication(root, []string{"pkg/edge/edge.go"}, dupCfg)
	require.NoError(t, err)
	assert.NotEmpty(t, dupFindings)

	// Formatting with empty exemptions + directory ReadFile error.
	fmtCfg := &GatesConfig{}
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, "pkg/edge/dir.go"), paths.DirPerm755))
	_, fmtErr := CheckGoFormatting(root, []string{"pkg/edge/dir.go"}, fmtCfg)
	assert.Error(t, fmtErr)

	// collectDuplicationFindings same-location dedup + expandSequenceMatch overlap & short guard.
	dupLocs := map[string]*dupGroup{
		"h1": {Stmts: 5, Lines: 8, Locations: []FuncLocation{
			{File: "a.go", Line: 10, Name: "F"},
			{File: "a.go", Line: 10, Name: "F"},
		}},
	}
	assert.Empty(t, collectDuplicationFindings(dupLocs))

	sameSeq := []FuncSequence{{File: "a.go", Name: "Self", Line: 1, Stmts: []StmtItem{
		{CleanText: "x", Lines: 1, Line: 2},
		{CleanText: "x", Lines: 1, Line: 3},
		{CleanText: "x", Lines: 1, Line: 4},
	}}}
	_, okOverlap := expandSequenceMatch(sameSeq, kgramOccur{0, 0}, kgramOccur{0, 1}, 2, make(map[string]bool))
	assert.False(t, okOverlap)
	shortSeq := []FuncSequence{
		{File: "a.go", Name: "A", Line: 1, Stmts: []StmtItem{{CleanText: "x", Lines: 1, Line: 2}, {CleanText: "y", Lines: 1, Line: 3}}},
		{File: "b.go", Name: "B", Line: 1, Stmts: []StmtItem{{CleanText: "x", Lines: 1, Line: 2}, {CleanText: "z", Lines: 1, Line: 3}}},
	}
	_, okShort := expandSequenceMatch(shortSeq, kgramOccur{0, 0}, kgramOccur{1, 0}, 3, make(map[string]bool))
	assert.False(t, okShort)
}

func TestVetBoundary_BuildersSpecsPathsQAASTAndCommonEdges(t *testing.T) {
	root := t.TempDir()
	// Broken symlink *.yaml triggers command_spec/unreadable without failing d.IsDir().
	specsRoot := filepath.Join(root, paths.ProjectDataDir, paths.CLISpecsDir)
	require.NoError(t, fileutil.MkdirAll(specsRoot, paths.DirPerm755))
	require.NoError(t, os.Symlink(filepath.Join(root, "missing_target"), filepath.Join(specsRoot, "unreadable.yaml")))
	specFindings, err := CheckCommandSpecs(root, DefaultConfig(), nil)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, countFindingsByCheckID(specFindings)["command_spec/unreadable"], 1)

	// Broken symlink builder & cmd .go files fail closed in CheckCLIBuilders.
	bldrRoot := t.TempDir()
	bldrDir := filepath.Join(bldrRoot, "pkg", "cli", "bldr_cli_cmd_v1")
	require.NoError(t, fileutil.MkdirAll(bldrDir, paths.DirPerm755))
	require.NoError(t, os.Symlink(filepath.Join(bldrRoot, "missing_target"), filepath.Join(bldrDir, "bad.go")))
	_, err = CheckCLIBuilders(bldrRoot, DefaultConfig(), nil)
	assert.Error(t, err)

	cmdDirRoot := t.TempDir()
	badCmdDir := filepath.Join(cmdDirRoot, "cmd", "zqk", "bad")
	require.NoError(t, fileutil.MkdirAll(badCmdDir, paths.DirPerm755))
	require.NoError(t, os.Symlink(filepath.Join(cmdDirRoot, "missing_target"), filepath.Join(badCmdDir, "bad.go")))
	_, err = CheckCLIBuilders(cmdDirRoot, DefaultConfig(), nil)
	assert.Error(t, err)

	// Nil config defaults in checkPathsAndPermsFilesWithCache & checkGoSecurityGuardsFilesWithCache.
	_, err = checkPathsAndPermsFilesWithCache(root, nil, nil, nil)
	require.NoError(t, err)
	_, err = checkGoSecurityGuardsFilesWithCache(root, nil, nil, nil)
	require.NoError(t, err)
	assert.Nil(t, inspectStringLiteralPath(&ast.BasicLit{Kind: token.STRING, Value: "unquoted"}, "a.go", token.NewFileSet(), []string{".zqk"}))

	// Payload pathspecs with explicit exemptions + relPathOrFallback error path.
	ps := buildPayloadPathspecs(TokenRule{Scope: []string{"**"}, Exemptions: []string{"ex/*"}}, []string{"glob/*"})
	assert.Contains(t, ps, ":!ex/*")
	assert.Equal(t, "rel/path", relPathOrFallback("/abs/base", "rel/path"))

	// walkQAASTGoFiles skips non-.go files and propagates WalkDir error on missing root.
	qaRoot := t.TempDir()
	writeVetTestFile(t, qaRoot, "sub/readme.md", "hi")
	writeVetTestFile(t, qaRoot, "sub/ok.go", "package sub\n")
	targets, err := walkQAASTGoFiles(qaRoot, filepath.Join(qaRoot, "sub"))
	require.NoError(t, err)
	assert.Len(t, targets, 1)
	_, err = walkQAASTGoFiles(qaRoot, filepath.Join(qaRoot, "does-not-exist"))
	assert.Error(t, err)

	// ScanCache evictPaths(nil) and cachedParseGoFile missing file error.
	NewRepoScanCache(qaRoot).evictPaths(nil)
	_, _, _, err = cachedParseGoFile(qaRoot, "missing.go", 0, nil)
	assert.Error(t, err)
}
