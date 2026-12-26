package vet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	defaultDupMinStatements = 5
	defaultDupMinLines      = 8
)

var (
	commentLineRegex = regexp.MustCompile(`//.*$|/\*[\s\S]*?\*/`)
)

// FuncLocation records where a function was declared.
type FuncLocation struct {
	File  string
	Line  int
	Name  string
	Stmts int
	Lines int
}

type dupGroup struct {
	Stmts     int
	Lines     int
	Locations []FuncLocation
}

// StmtItem records a normalized statement and its line metrics.
type StmtItem struct {
	CleanText string
	Lines     int
	Line      int
}

// FuncSequence records a sequence of normalized statements in a function or closure.
type FuncSequence struct {
	File  string
	Name  string
	Line  int
	Stmts []StmtItem
}

// CheckDuplication scans Go source files for identical function bodies,
// enforcing DRY principles across packages and modules.
func CheckDuplication(projectRoot string, files []string, cfg *GatesConfig) ([]Finding, error) {
	return checkDuplicationWithCache(projectRoot, files, cfg, nil)
}

type dupAuditAccumulator struct {
	projectRoot   string
	exemptions    []string
	minStmts      int
	minLines      int
	bodyHashMap   map[string]*dupGroup
	allFuncSeqs   []FuncSequence
	driftFindings []Finding
}

func newDupAuditAccumulator(projectRoot string, cfg *GatesConfig) *dupAuditAccumulator {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	minStmts := cfg.Hygiene.DupMinStatements
	if minStmts <= 0 {
		minStmts = defaultDupMinStatements
	}
	minLines := cfg.Hygiene.DupMinLines
	if minLines <= 0 {
		minLines = defaultDupMinLines
	}
	exemptions := append([]string{}, cfg.Hygiene.Exemptions...)
	exemptions = append(exemptions, cfg.Hygiene.DupExemptions...)
	if len(exemptions) == 0 {
		exemptions = []string{"*_test.go", "vendor/*", "*/testdata/*", "*/mock/*"}
	}
	return &dupAuditAccumulator{
		projectRoot: projectRoot,
		exemptions:  exemptions,
		minStmts:    minStmts,
		minLines:    minLines,
		bodyHashMap: make(map[string]*dupGroup),
	}
}

func (a *dupAuditAccumulator) auditFiles(files []string, cache *RepoScanCache) error {
	for _, rel := range files {
		if err := auditFileDuplicationWithCache(a.projectRoot, rel, a.exemptions, a.minStmts, a.minLines, a.bodyHashMap, &a.allFuncSeqs, &a.driftFindings, cache); err != nil {
			return err
		}
	}
	return nil
}

func (a *dupAuditAccumulator) finalize() []Finding {
	findings := collectDuplicationFindings(a.bodyHashMap)
	seqFindings := collectSequenceDuplicationFindings(a.allFuncSeqs, a.minStmts)
	findings = append(findings, seqFindings...)
	findings = append(findings, a.driftFindings...)
	return findings
}

func checkDuplicationWithCache(projectRoot string, files []string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
	if cfg == nil {
		cfg = DefaultConfig()
	}

	if len(files) == 0 {
		var err error
		files, err = cachedCollectGoFiles(projectRoot, cfg.Hygiene.GoScanDirs, cache)
		if err != nil {
			return nil, err
		}
	}

	acc := newDupAuditAccumulator(projectRoot, cfg)
	if err := acc.auditFiles(files, cache); err != nil {
		return nil, err
	}
	return acc.finalize(), nil
}

func isDupAuditExempt(rel string, exemptions []string) bool {
	return strings.HasSuffix(rel, "_test.go") ||
		strings.HasPrefix(rel, "vendor/") ||
		strings.Contains(rel, "/testdata/") ||
		strings.HasPrefix(rel, "testdata/") ||
		strings.Contains(rel, "/mock/") ||
		isPathExempt(rel, exemptions)
}

func auditFileDuplicationWithCache(projectRoot, rel string, exemptions []string, minStmts, minLines int, bodyHashMap map[string]*dupGroup, allFuncSeqs *[]FuncSequence, driftFindings *[]Finding, cache *RepoScanCache) error {
	rel = filepath.ToSlash(rel)
	if isDupAuditExempt(rel, exemptions) {
		return nil
	}

	src, err := cachedReadFile(projectRoot, rel, cache)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return err
	}
	if isGeneratedCode(src) {
		return nil
	}

	fset, node, _, err := cachedParseGoFile(projectRoot, rel, 0, cache)
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}

	var currentFunc string
	ast.Inspect(node, func(n ast.Node) bool {
		switch fn := n.(type) {
		case *ast.FuncDecl:
			currentFunc = fn.Name.Name
			recordBlockDuplication(fset, rel, fn.Name.Name, fn.Body, fn.Pos(), fn.End(), minStmts, minLines, bodyHashMap, allFuncSeqs)
		case *ast.FuncLit:
			name := fmt.Sprintf("closure at L%d", fset.Position(fn.Pos()).Line)
			if currentFunc != "" {
				name = fmt.Sprintf("closure in %s at L%d", currentFunc, fset.Position(fn.Pos()).Line)
			}
			recordBlockDuplication(fset, rel, name, fn.Body, fn.Pos(), fn.End(), minStmts, minLines, bodyHashMap, allFuncSeqs)
		}
		return true
	})

	if driftFindings != nil {
		drifts := auditMapKeyReferenceDrift(fset, rel, node)
		*driftFindings = append(*driftFindings, drifts...)
	}

	return nil
}

func recordBlockDuplication(
	fset *token.FileSet,
	rel, name string,
	body *ast.BlockStmt,
	pos, end token.Pos,
	minStmts, minLines int,
	bodyHashMap map[string]*dupGroup,
	allFuncSeqs *[]FuncSequence,
) {
	if body == nil {
		return
	}

	startPos := fset.Position(pos)
	endPos := fset.Position(end)

	if allFuncSeqs != nil {
		stmtItems := extractStmtItems(fset, body.List)
		if len(stmtItems) >= 2 {
			*allFuncSeqs = append(*allFuncSeqs, FuncSequence{
				File:  rel,
				Name:  name,
				Line:  startPos.Line,
				Stmts: stmtItems,
			})
		}
	}

	stmtCount := len(body.List)
	if stmtCount < minStmts {
		return
	}
	lineCount := endPos.Line - startPos.Line + 1
	if lineCount < minLines {
		return
	}

	normalized, err := normalizeFuncBody(body)
	if err != nil || normalized == "" {
		return
	}

	hashBytes := sha256.Sum256([]byte(normalized))
	hash := hex.EncodeToString(hashBytes[:])

	group, exists := bodyHashMap[hash]
	if !exists {
		group = &dupGroup{
			Stmts: stmtCount,
			Lines: lineCount,
		}
		bodyHashMap[hash] = group
	}

	group.Locations = append(group.Locations, FuncLocation{
		File:  rel,
		Line:  startPos.Line,
		Name:  name,
		Stmts: stmtCount,
		Lines: lineCount,
	})
}

func collectDuplicationFindings(bodyHashMap map[string]*dupGroup) []Finding {
	var findings []Finding
	var hashes []string
	for h := range bodyHashMap {
		hashes = append(hashes, h)
	}
	sort.Strings(hashes)

	for _, h := range hashes {
		group := bodyHashMap[h]
		if len(group.Locations) < 2 {
			continue
		}

		primary := group.Locations[0]
		for _, dup := range group.Locations[1:] {
			if dup.File == primary.File && dup.Line == primary.Line {
				continue
			}

			findings = append(findings, Finding{
				CheckID:  "hygiene/duplication",
				Suite:    "hygiene",
				Severity: SeverityWarn,
				File:     dup.File,
				Line:     dup.Line,
				Message: fmt.Sprintf(
					"duplicative function body in %q (%d statements, %d lines) is identical to %s:%d (%s); refactor into a shared abstraction (DRY)",
					dup.Name, dup.Stmts, dup.Lines, primary.File, primary.Line, primary.Name,
				),
			})
		}
	}
	return findings
}

func extractStmtItems(fset *token.FileSet, list []ast.Stmt) []StmtItem {
	var items []StmtItem
	for _, s := range list {
		var buf bytes.Buffer
		if err := format.Node(&buf, token.NewFileSet(), s); err != nil {
			continue
		}
		raw := commentLineRegex.ReplaceAllString(buf.String(), "")
		lines := strings.Split(raw, "\n")
		var cleaned []string
		for _, l := range lines {
			t := strings.TrimSpace(l)
			if t != "" {
				cleaned = append(cleaned, t)
			}
		}
		if len(cleaned) == 0 {
			continue
		}
		startPos := fset.Position(s.Pos())
		endPos := fset.Position(s.End())
		lineCount := endPos.Line - startPos.Line + 1
		if lineCount < 1 {
			lineCount = 1
		}
		items = append(items, StmtItem{
			CleanText: strings.Join(cleaned, " "),
			Lines:     lineCount,
			Line:      startPos.Line,
		})
	}
	return items
}

type kgramOccur struct {
	fnIdx   int
	stmtIdx int
}

type seqMatchCandidate struct {
	file1     string
	line1     int
	name1     string
	file2     string
	line2     int
	name2     string
	stmtCount int
	lineCount int
}

func collectSequenceDuplicationFindings(allFuncSeqs []FuncSequence, minStmts int) []Finding {
	minSeqStmts := 3
	if minStmts < minSeqStmts && minStmts > 0 {
		minSeqStmts = minStmts
	}

	kgramMap := buildStmtKGramMap(allFuncSeqs)
	var candidates []seqMatchCandidate
	reported := make(map[string]bool)

	for _, occurs := range kgramMap {
		if len(occurs) < 2 {
			continue
		}
		for a := 0; a < len(occurs); a++ {
			for b := a + 1; b < len(occurs); b++ {
				if cand, ok := expandSequenceMatch(allFuncSeqs, occurs[a], occurs[b], minSeqStmts, reported); ok {
					candidates = append(candidates, cand)
				}
			}
		}
	}

	return formatSequenceCandidates(candidates)
}

func buildStmtKGramMap(allFuncSeqs []FuncSequence) map[string][]kgramOccur {
	kgramMap := make(map[string][]kgramOccur)
	for i, fnSeq := range allFuncSeqs {
		n := len(fnSeq.Stmts)
		for j := 0; j < n; j++ {
			if j+3 <= n {
				kgramKey := fnSeq.Stmts[j].CleanText + "\n" + fnSeq.Stmts[j+1].CleanText + "\n" + fnSeq.Stmts[j+2].CleanText
				kgramMap[kgramKey] = append(kgramMap[kgramKey], kgramOccur{fnIdx: i, stmtIdx: j})
			} else if j+2 <= n && fnSeq.Stmts[j].Lines+fnSeq.Stmts[j+1].Lines >= 5 {
				kgramKey := "2L:" + fnSeq.Stmts[j].CleanText + "\n" + fnSeq.Stmts[j+1].CleanText
				kgramMap[kgramKey] = append(kgramMap[kgramKey], kgramOccur{fnIdx: i, stmtIdx: j})
			}
		}
	}
	return kgramMap
}

func expandSequenceMatch(
	allFuncSeqs []FuncSequence,
	o1, o2 kgramOccur,
	minSeqStmts int,
	reported map[string]bool,
) (seqMatchCandidate, bool) {
	if o1.fnIdx == o2.fnIdx && o1.stmtIdx == o2.stmtIdx {
		return seqMatchCandidate{}, false
	}
	if o1.fnIdx > o2.fnIdx || (o1.fnIdx == o2.fnIdx && o1.stmtIdx > o2.stmtIdx) {
		o1, o2 = o2, o1
	}
	f1 := allFuncSeqs[o1.fnIdx]
	f2 := allFuncSeqs[o2.fnIdx]

	start1, start2 := o1.stmtIdx, o2.stmtIdx
	for start1 > 0 && start2 > 0 && f1.Stmts[start1-1].CleanText == f2.Stmts[start2-1].CleanText {
		start1--
		start2--
	}

	end1, end2 := o1.stmtIdx, o2.stmtIdx
	for end1 < len(f1.Stmts) && end2 < len(f2.Stmts) && f1.Stmts[end1].CleanText == f2.Stmts[end2].CleanText {
		end1++
		end2++
	}

	seqLen := end1 - start1
	if o1.fnIdx == o2.fnIdx && start1+seqLen > start2 {
		return seqMatchCandidate{}, false
	}

	totalLines := 0
	for k := start2; k < end2; k++ {
		totalLines += f2.Stmts[k].Lines
	}

	if seqLen < minSeqStmts && (seqLen < 2 || totalLines < 5) {
		return seqMatchCandidate{}, false
	}
	if seqLen == len(f1.Stmts) && seqLen == len(f2.Stmts) {
		return seqMatchCandidate{}, false
	}

	repKey := fmt.Sprintf("%s:%d::%s:%d", f1.File, f1.Stmts[start1].Line, f2.File, f2.Stmts[start2].Line)
	if reported[repKey] {
		return seqMatchCandidate{}, false
	}
	reported[repKey] = true

	return seqMatchCandidate{
		file1:     f1.File,
		line1:     f1.Stmts[start1].Line,
		name1:     f1.Name,
		file2:     f2.File,
		line2:     f2.Stmts[start2].Line,
		name2:     f2.Name,
		stmtCount: seqLen,
		lineCount: totalLines,
	}, true
}

func formatSequenceCandidates(candidates []seqMatchCandidate) []Finding {
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].file2 != candidates[j].file2 {
			return candidates[i].file2 < candidates[j].file2
		}
		return candidates[i].line2 < candidates[j].line2
	})

	var findings []Finding
	for _, c := range candidates {
		findings = append(findings, Finding{
			CheckID:  "hygiene/duplication",
			Suite:    "hygiene",
			Severity: SeverityWarn,
			File:     c.file2,
			Line:     c.line2,
			Message: fmt.Sprintf(
				"duplicative statement sequence in %q (%d statements, %d lines) is identical to %s:%d (%s); refactor into a shared abstraction (DRY)",
				c.name2, c.stmtCount, c.lineCount, c.file1, c.line1, c.name1,
			),
		})
	}
	return findings
}

func normalizeFuncBody(body *ast.BlockStmt) (string, error) {
	var buf bytes.Buffer
	if err := format.Node(&buf, token.NewFileSet(), body); err != nil {
		return "", err
	}

	raw := buf.String()
	raw = commentLineRegex.ReplaceAllString(raw, "")

	lines := strings.Split(raw, "\n")
	var cleaned []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}

	return strings.Join(cleaned, "\n"), nil
}

type declaredStringMap struct {
	name string
	keys map[string]bool
}

func auditMapKeyReferenceDrift(fset *token.FileSet, rel string, file *ast.File) []Finding {
	if file == nil {
		return nil
	}

	constStrings := collectFileConstStrings(file)
	declaredMaps := collectDeclaredStringMaps(file, constStrings)
	if len(declaredMaps) == 0 {
		return nil
	}

	var findings []Finding
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		for _, m := range declaredMaps {
			if finding := auditFuncMapKeyDrift(fset, rel, fn, m, constStrings); finding != nil {
				findings = append(findings, *finding)
			}
		}
	}
	return findings
}

func collectFileConstStrings(file *ast.File) map[string]string {
	constStrings := make(map[string]string)
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			valSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for j, name := range valSpec.Names {
				if j >= len(valSpec.Values) {
					continue
				}
				if lit, ok := valSpec.Values[j].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if val, err := strconv.Unquote(lit.Value); err == nil {
						constStrings[name.Name] = val
					}
				}
			}
		}
	}
	return constStrings
}

func isStringKeyMapType(expr ast.Expr) bool {
	mapType, ok := expr.(*ast.MapType)
	if !ok {
		return false
	}
	ident, ok := mapType.Key.(*ast.Ident)
	return ok && ident.Name == "string"
}

func extractConstOrLiteralString(expr ast.Expr, constStrings map[string]string) (string, bool) {
	switch x := expr.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			if s, err := strconv.Unquote(x.Value); err == nil {
				return s, true
			}
		}
	case *ast.Ident:
		if s, ok := constStrings[x.Name]; ok {
			return s, true
		}
	}
	return "", false
}

func collectDeclaredStringMaps(file *ast.File, constStrings map[string]string) []declaredStringMap {
	var declaredMaps []declaredStringMap
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			valSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, val := range valSpec.Values {
				comp, ok := val.(*ast.CompositeLit)
				if !ok || (!isStringKeyMapType(comp.Type) && !isStringKeyMapType(valSpec.Type)) {
					continue
				}
				if i >= len(valSpec.Names) || valSpec.Names[i].Name == "" {
					continue
				}
				keys := make(map[string]bool)
				for _, elt := range comp.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					if k, ok := extractConstOrLiteralString(kv.Key, constStrings); ok && k != "" {
						keys[k] = true
					}
				}
				if len(keys) >= 3 {
					declaredMaps = append(declaredMaps, declaredStringMap{
						name: valSpec.Names[i].Name,
						keys: keys,
					})
				}
			}
		}
	}
	return declaredMaps
}

func auditFuncMapKeyDrift(fset *token.FileSet, rel string, fn *ast.FuncDecl, m declaredStringMap, constStrings map[string]string) *Finding {
	indexesMap := false
	matchedEqKeys := make(map[string]bool)
	matchedReturnKeys := make(map[string]bool)

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		if id, ok := n.(*ast.Ident); ok && id.Name == m.name {
			indexesMap = true
		}
		if bin, ok := n.(*ast.BinaryExpr); ok && (bin.Op == token.EQL || bin.Op == token.NEQ) {
			if s, ok := extractConstOrLiteralString(bin.X, constStrings); ok && m.keys[s] {
				matchedEqKeys[s] = true
			}
			if s, ok := extractConstOrLiteralString(bin.Y, constStrings); ok && m.keys[s] {
				matchedEqKeys[s] = true
			}
		}
		if ret, ok := n.(*ast.ReturnStmt); ok {
			for _, res := range ret.Results {
				if s, ok := extractConstOrLiteralString(res, constStrings); ok && m.keys[s] {
					matchedReturnKeys[s] = true
				}
			}
		}
		return true
	})

	if indexesMap || (len(matchedEqKeys) < 2 && len(matchedReturnKeys) < 3) {
		return nil
	}

	var matched []string
	for k := range matchedEqKeys {
		matched = append(matched, k)
	}
	for k := range matchedReturnKeys {
		if !matchedEqKeys[k] {
			matched = append(matched, k)
		}
	}
	sort.Strings(matched)

	return &Finding{
		CheckID:  "hygiene/duplication",
		Suite:    "hygiene",
		File:     rel,
		Line:     fset.Position(fn.Pos()).Line,
		Severity: SeverityWarn,
		Message: fmt.Sprintf("function %s duplicates references to keys of map %s (%s); separate equality branches create drift opportunities, use map lookup or canonical table (DRY)",
			fn.Name.Name, m.name, strings.Join(matched, ", ")),
	}
}
