package cef

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	dispositionApplied               = "Applied"
	dispositionStillOpen             = "Still open"
	dispositionIntentionallyDeferred = "Intentionally deferred"

	post114ExpectedFindingCount = 114
	post114MinimumEnvelopeGrade = 4

	sleepAllowMarkerCEF   = "cef:allow-sleep"
	sleepAllowMarkerShort = "sleep:allow"
)

var followUpFindingIDPattern = regexp.MustCompile(`^F-[A-Z]+-[0-9]{3}$`)

// FollowUpInventorySummary holds the verified disposition tally parsed from a CEF follow-up inventory.
type FollowUpInventorySummary struct {
	Applied               int
	StillOpen             int
	IntentionallyDeferred int
	Total                 int
	FindingIDs            []string
}

type declaredSummaryCounts struct {
	applied      int
	stillOpen    int
	deferred     int
	total        int
	hasApplied   bool
	hasStillOpen bool
	hasDeferred  bool
	hasTotal     bool
}

// ParseFollowUpInventory parses a CEF follow-up markdown inventory, verifies the declared
// summary table matches actual inventory rows, and fails closed on any non-Applied,
// unknown, or duplicate finding disposition.
func ParseFollowUpInventory(content []byte) (*FollowUpInventorySummary, error) {
	lines := strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	declared, err := parseDeclaredSummary(lines)
	if err != nil {
		return nil, err
	}

	summary, nonApplied, err := parseInventoryRows(lines)
	if err != nil {
		return nil, err
	}
	if summary.Total == 0 {
		return nil, errfmt.Errorf("follow-up inventory contains no finding rows")
	}
	if err := verifySummaryMatchesRows(declared, summary); err != nil {
		return nil, err
	}
	if len(nonApplied) > 0 {
		return nil, errfmt.Errorf("follow-up inventory has %d non-Applied finding(s): %s",
			len(nonApplied), strings.Join(nonApplied, ", "))
	}
	return summary, nil
}

// ValidatePost114Scorecard loads the post-114 and prior scorecards, verifies non-negative
// per-axis deltas and an envelope minimum of at least 4, and verifies the follow-up inventory
// records exactly 114 Applied findings with 0 Still open and 0 Intentionally deferred.
func ValidatePost114Scorecard(scorecardPath, priorScorecardPath, inventoryPath string) error {
	current, err := LoadDiamondScorecardFile(scorecardPath)
	if err != nil {
		return errfmt.Errorf("load post-114 scorecard: %w", err)
	}
	prior, err := LoadDiamondScorecardFile(priorScorecardPath)
	if err != nil {
		return errfmt.Errorf("load prior scorecard: %w", err)
	}
	deltas, err := CompareDiamondScorecards(prior, current)
	if err != nil {
		return errfmt.Errorf("compare scorecards: %w", err)
	}
	for _, axis := range CoreAxes {
		if deltas[axis] < 0 {
			return errfmt.Errorf("core axis %s regressed by %d (%d -> %d)",
				axis, deltas[axis], prior.Axes[axis].Grade, current.Axes[axis].Grade)
		}
	}
	if minGrade := current.EnvelopeMin(); minGrade < post114MinimumEnvelopeGrade {
		return errfmt.Errorf("post-114 envelope_min %d is below required floor %d",
			minGrade, post114MinimumEnvelopeGrade)
	}

	rawInventory, err := fileutil.ReadFile(inventoryPath)
	if err != nil {
		return errfmt.Errorf("read follow-up inventory %s: %w", inventoryPath, err)
	}
	summary, err := ParseFollowUpInventory(rawInventory)
	if err != nil {
		return errfmt.Errorf("validate follow-up inventory %s: %w", inventoryPath, err)
	}
	if summary.Applied != post114ExpectedFindingCount ||
		summary.Total != post114ExpectedFindingCount ||
		summary.StillOpen != 0 ||
		summary.IntentionallyDeferred != 0 {
		return errfmt.Errorf("expected %d/%d Applied (0 open, 0 deferred), got %d/%d Applied (%d open, %d deferred)",
			post114ExpectedFindingCount, post114ExpectedFindingCount,
			summary.Applied, summary.Total, summary.StillOpen, summary.IntentionallyDeferred)
	}
	return nil
}

func parseDeclaredSummary(lines []string) (declaredSummaryCounts, error) {
	var declared declaredSummaryCounts
	inSummary := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			inSummary = trimmed == "## Summary"
			continue
		}
		if !inSummary {
			continue
		}
		cells, ok := splitMarkdownCells(trimmed)
		if !ok || len(cells) < 2 {
			continue
		}
		if err := assignSummaryCount(&declared, cells[0], cells[1]); err != nil {
			return declared, err
		}
	}
	if !declared.hasApplied || !declared.hasStillOpen || !declared.hasDeferred || !declared.hasTotal {
		return declared, errfmt.Errorf("follow-up inventory missing complete ## Summary table (Applied, Still open, Intentionally deferred, Total)")
	}
	return declared, nil
}

func assignSummaryCount(declared *declaredSummaryCounts, label, rawCount string) error {
	switch label {
	case dispositionApplied, dispositionStillOpen, dispositionIntentionallyDeferred, "Total":
	default:
		return nil
	}
	count, err := strconv.Atoi(rawCount)
	if err != nil || count < 0 {
		return errfmt.Errorf("invalid summary count %q for %q", rawCount, label)
	}
	switch label {
	case dispositionApplied:
		declared.applied = count
		declared.hasApplied = true
	case dispositionStillOpen:
		declared.stillOpen = count
		declared.hasStillOpen = true
	case dispositionIntentionallyDeferred:
		declared.deferred = count
		declared.hasDeferred = true
	case "Total":
		declared.total = count
		declared.hasTotal = true
	}
	return nil
}

func parseInventoryRows(lines []string) (*FollowUpInventorySummary, []string, error) {
	summary := &FollowUpInventorySummary{}
	seen := make(map[string]struct{})
	var nonApplied []string

	for _, line := range lines {
		cells, ok := splitMarkdownCells(strings.TrimSpace(line))
		if !ok || len(cells) < 4 {
			continue
		}
		findingID := cells[0]
		if !followUpFindingIDPattern.MatchString(findingID) {
			continue
		}
		if _, dup := seen[findingID]; dup {
			return nil, nil, errfmt.Errorf("duplicate finding ID %s in inventory", findingID)
		}
		seen[findingID] = struct{}{}
		summary.FindingIDs = append(summary.FindingIDs, findingID)
		summary.Total++

		disposition := cells[2]
		switch disposition {
		case dispositionApplied:
			summary.Applied++
		case dispositionStillOpen:
			summary.StillOpen++
			nonApplied = append(nonApplied, fmt.Sprintf("%s (%s)", findingID, disposition))
		case dispositionIntentionallyDeferred:
			summary.IntentionallyDeferred++
			nonApplied = append(nonApplied, fmt.Sprintf("%s (%s)", findingID, disposition))
		default:
			return nil, nil, errfmt.Errorf("unknown disposition %q for finding %s", disposition, findingID)
		}
	}
	return summary, nonApplied, nil
}

func verifySummaryMatchesRows(declared declaredSummaryCounts, actual *FollowUpInventorySummary) error {
	if declared.applied != actual.Applied ||
		declared.stillOpen != actual.StillOpen ||
		declared.deferred != actual.IntentionallyDeferred ||
		declared.total != actual.Total {
		return errfmt.Errorf(
			"summary table mismatch: declared (Applied=%d, Still open=%d, Deferred=%d, Total=%d) != rows (Applied=%d, Still open=%d, Deferred=%d, Total=%d)",
			declared.applied, declared.stillOpen, declared.deferred, declared.total,
			actual.Applied, actual.StillOpen, actual.IntentionallyDeferred, actual.Total,
		)
	}
	return nil
}

func splitMarkdownCells(line string) ([]string, bool) {
	if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") || len(line) < 2 {
		return nil, false
	}
	inner := line[1 : len(line)-1]
	var cells []string
	var buf strings.Builder
	escaped := false
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if escaped {
			buf.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if ch == '|' {
			cells = append(cells, strings.TrimSpace(buf.String()))
			buf.Reset()
			continue
		}
		buf.WriteByte(ch)
	}
	if escaped {
		buf.WriteByte('\\')
	}
	cells = append(cells, strings.TrimSpace(buf.String()))
	return cells, true
}

type hygieneScanContext struct {
	fset               *token.FileSet
	relPath            string
	timeAliases        map[string]bool
	dotImported        bool
	approvedSleepLines map[int]bool
	violations         []string
}

// CheckTestHygieneGuards inspects Go *_test.go files under dir and flags unapproved
// error-conditioned t.Skip/t.Skipf/t.SkipNow calls and unapproved time.Sleep calls
// lacking an explicit // cef:allow-sleep or // sleep:allow comment.
func CheckTestHygieneGuards(dir string) ([]string, error) {
	testFiles, err := collectGoTestFiles(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var violations []string
	for _, fullPath := range testFiles {
		fileViolations, scanErr := scanGoTestFileHygiene(fset, dir, fullPath)
		if scanErr != nil {
			return nil, scanErr
		}
		violations = append(violations, fileViolations...)
	}
	sort.Strings(violations)
	return violations, nil
}

func collectGoTestFiles(dir string) ([]string, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, errfmt.Errorf("read test directory %s: %w", dir, err)
	}
	var files []string
	for _, entry := range entries {
		name := entry.Name()
		fullPath := filepath.Join(dir, name)
		if entry.IsDir() {
			if name == ".git" || name == "testdata" {
				continue
			}
			nested, nestedErr := collectGoTestFiles(fullPath)
			if nestedErr != nil {
				return nil, nestedErr
			}
			files = append(files, nested...)
			continue
		}
		if strings.HasSuffix(name, "_test.go") {
			files = append(files, fullPath)
		}
	}
	return files, nil
}

func scanGoTestFileHygiene(fset *token.FileSet, rootDir, filePath string) ([]string, error) {
	src, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, errfmt.Errorf("read test file %s: %w", filePath, err)
	}
	parsed, err := parser.ParseFile(fset, filePath, src, parser.ParseComments)
	if err != nil {
		return nil, errfmt.Errorf("parse test file %s: %w", filePath, err)
	}

	relPath, relErr := filepath.Rel(rootDir, filePath)
	if relErr != nil {
		relPath = filepath.Base(filePath)
	}
	timeAliases, dotImported := collectTimeImportAliases(parsed)
	ctx := &hygieneScanContext{
		fset:               fset,
		relPath:            filepath.ToSlash(relPath),
		timeAliases:        timeAliases,
		dotImported:        dotImported,
		approvedSleepLines: collectApprovedSleepLines(fset, parsed),
	}
	inspectTestHygieneNode(parsed, false, ctx)
	return ctx.violations, nil
}

func inspectTestHygieneNode(node ast.Node, inErrorIf bool, ctx *hygieneScanContext) {
	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch cur := n.(type) {
		case *ast.IfStmt:
			if cur.Init != nil {
				inspectTestHygieneNode(cur.Init, inErrorIf, ctx)
			}
			if cur.Cond != nil {
				inspectTestHygieneNode(cur.Cond, inErrorIf, ctx)
			}
			if cur.Body != nil {
				inspectTestHygieneNode(cur.Body, inErrorIf || isErrorConditionExpr(cur.Cond), ctx)
			}
			if cur.Else != nil {
				inspectTestHygieneNode(cur.Else, inErrorIf, ctx)
			}
			return false
		case *ast.CallExpr:
			ctx.checkCall(cur, inErrorIf)
		}
		return true
	})
}

func (ctx *hygieneScanContext) checkCall(call *ast.CallExpr, inErrorIf bool) {
	pos := ctx.fset.Position(call.Pos())
	if inErrorIf {
		if expr, matched := matchSkipCallExpr(call.Fun); matched {
			ctx.violations = append(ctx.violations,
				fmt.Sprintf("%s:%d: error-conditioned %s inside error check", ctx.relPath, pos.Line, expr))
		}
	}
	if len(ctx.timeAliases) > 0 || ctx.dotImported {
		if expr, matched := matchTimeSleepCallExpr(call.Fun, ctx.timeAliases, ctx.dotImported); matched {
			if !ctx.approvedSleepLines[pos.Line] {
				ctx.violations = append(ctx.violations,
					fmt.Sprintf("%s:%d: unapproved %s call without %s justification",
						ctx.relPath, pos.Line, expr, sleepAllowMarkerCEF))
			}
		}
	}
}

func collectTimeImportAliases(parsed *ast.File) (map[string]bool, bool) {
	aliases := make(map[string]bool)
	dotImported := false
	for _, imp := range parsed.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != "time" {
			continue
		}
		if imp.Name == nil {
			aliases["time"] = true
			continue
		}
		switch imp.Name.Name {
		case ".":
			dotImported = true
		case "_":
		default:
			aliases[imp.Name.Name] = true
		}
	}
	return aliases, dotImported
}

func collectApprovedSleepLines(fset *token.FileSet, parsed *ast.File) map[int]bool {
	approved := make(map[int]bool)
	for _, group := range parsed.Comments {
		for _, comment := range group.List {
			lower := strings.ToLower(comment.Text)
			if strings.Contains(lower, sleepAllowMarkerCEF) || strings.Contains(lower, sleepAllowMarkerShort) {
				line := fset.Position(comment.End()).Line
				approved[line] = true
				approved[line+1] = true
			}
		}
	}
	return approved
}

func matchTimeSleepCallExpr(fun ast.Expr, timeAliases map[string]bool, dotImported bool) (string, bool) {
	switch fn := fun.(type) {
	case *ast.SelectorExpr:
		ident, ok := fn.X.(*ast.Ident)
		if ok && timeAliases[ident.Name] && fn.Sel.Name == "Sleep" {
			return ident.Name + ".Sleep", true
		}
	case *ast.Ident:
		if dotImported && fn.Name == "Sleep" {
			return "Sleep", true
		}
	}
	return "", false
}

func matchSkipCallExpr(fun ast.Expr) (string, bool) {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	ident, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", false
	}
	switch sel.Sel.Name {
	case "Skip", "Skipf", "SkipNow":
		return ident.Name + "." + sel.Sel.Name, true
	default:
		return "", false
	}
}

func isErrorConditionExpr(expr ast.Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return isErrorConditionExpr(e.X)
	case *ast.BinaryExpr:
		if e.Op == token.LAND || e.Op == token.LOR {
			return isErrorConditionExpr(e.X) || isErrorConditionExpr(e.Y)
		}
		if e.Op == token.NEQ {
			return (isNilIdent(e.X) && looksLikeErrorExpr(e.Y)) ||
				(isNilIdent(e.Y) && looksLikeErrorExpr(e.X))
		}
	case *ast.CallExpr:
		return isErrorPredicateCall(e.Fun)
	}
	return false
}

func isNilIdent(expr ast.Expr) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == "nil"
}

func looksLikeErrorExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		lower := strings.ToLower(e.Name)
		return lower == "err" || strings.HasSuffix(lower, "err") || strings.HasSuffix(lower, "error")
	case *ast.SelectorExpr:
		lower := strings.ToLower(e.Sel.Name)
		return lower == "err" || strings.HasSuffix(lower, "err") || strings.HasSuffix(lower, "error")
	case *ast.CallExpr:
		return looksLikeErrorExpr(e.Fun)
	default:
		return false
	}
}

func isErrorPredicateCall(fun ast.Expr) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	if ident.Name == "errors" && (sel.Sel.Name == "Is" || sel.Sel.Name == "As") {
		return true
	}
	return ident.Name == "os" && (sel.Sel.Name == "IsNotExist" || sel.Sel.Name == "IsPermission" || sel.Sel.Name == "IsTimeout")
}
