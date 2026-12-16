package refactor

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	polyglotPyTabWidth = 4
)

type polyglotSpec struct {
	language                string
	extensions              []string
	isBraceBlock            bool
	ignoreSingleQuotePrefix bool
	newSanitizer            func() search.LineSanitizer
	extractor               search.ASTExtractor
}

// PolyglotProvider implements LanguageProvider for non-Go languages backed by
// zero-dependency AST extractors and comment/string-aware lexical sanitization.
type PolyglotProvider struct {
	spec polyglotSpec
}

// NewTypeScriptJSProvider constructs the built-in TypeScript and JavaScript LanguageProvider.
func NewTypeScriptJSProvider() *PolyglotProvider {
	return &PolyglotProvider{
		spec: polyglotSpec{
			language:     LanguageTypeScript,
			extensions:   []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"},
			isBraceBlock: true,
			newSanitizer: search.NewTypeScriptJSLineSanitizer,
			extractor:    search.NewTypeScriptJSExtractor(),
		},
	}
}

// NewPythonProvider constructs the built-in Python LanguageProvider.
func NewPythonProvider() *PolyglotProvider {
	return &PolyglotProvider{
		spec: polyglotSpec{
			language:     LanguagePython,
			extensions:   []string{".py", ".pyi"},
			isBraceBlock: false,
			newSanitizer: search.NewPythonLineSanitizer,
			extractor:    search.NewPythonASTExtractor(),
		},
	}
}

// NewRustProvider constructs the built-in Rust LanguageProvider.
func NewRustProvider() *PolyglotProvider {
	return &PolyglotProvider{
		spec: polyglotSpec{
			language:                LanguageRust,
			extensions:              []string{".rs"},
			isBraceBlock:            true,
			ignoreSingleQuotePrefix: true,
			newSanitizer:            search.NewRustLineSanitizer,
			extractor:               search.NewRustASTExtractor(),
		},
	}
}

// Language returns the canonical language identifier handled by this provider.
func (p *PolyglotProvider) Language() string {
	return p.spec.language
}

// Extensions returns a copy of the file extensions supported by this provider.
func (p *PolyglotProvider) Extensions() []string {
	out := make([]string, len(p.spec.extensions))
	copy(out, p.spec.extensions)
	return out
}

// PlanRename computes a deterministic, comment- and string-safe rename plan across workspace files.
func (p *PolyglotProvider) PlanRename(ctx context.Context, req RenameRequest) (*Plan, error) {
	if strutil.IsBlank(req.Symbol) || strutil.IsBlank(req.NewName) {
		return nil, &RefactorError{
			Kind:    KindConflictError,
			Code:    CodeRenameSymbolRequired,
			Message: "rename requires both source symbol and new_name",
			Remediation: []string{
				"Provide both symbol and new_name parameters.",
			},
		}
	}
	root, files, decl, err := p.prepareTarget(ctx, req.Root, req.Symbol, req.DeclFile, req.SymbolKind, true)
	if err != nil {
		return nil, err
	}
	if decl.Line <= 0 {
		return nil, &RefactorError{
			Kind:    KindInternalInvariant,
			Code:    CodeRenameNoChanges,
			Message: "target declaration resolved without valid line location",
			Symbol:  req.Symbol,
		}
	}

	changes := make([]Change, 0)
	buffers := make(map[string][]byte)
	for _, absPath := range files {
		updated, count, err := p.rewriteFileSymbol(absPath, req.Symbol, req.NewName)
		if err != nil {
			return nil, err
		}
		if count == 0 {
			continue
		}
		rel := relToRoot(root, absPath)
		buffers[absPath] = updated
		changes = append(changes, Change{
			File:        rel,
			Kind:        OperationRename,
			Description: fmt.Sprintf("rename %s to %s (%d occurrences)", req.Symbol, req.NewName, count),
		})
	}
	if len(changes) == 0 {
		return nil, &RefactorError{
			Kind:    KindInternalInvariant,
			Code:    CodeRenameNoChanges,
			Message: "target symbol resolved but no writable occurrences found",
			Symbol:  req.Symbol,
		}
	}
	return &Plan{
		Language:  p.spec.language,
		Operation: OperationRename,
		Root:      root,
		DryRun:    true,
		Applied:   false,
		Changes:   changes,
		Buffers:   buffers,
	}, nil
}

// PlanMove plans moving a top-level or member declaration from req.FromFile to req.ToFile.
func (p *PolyglotProvider) PlanMove(ctx context.Context, req MoveRequest) (*Plan, error) {
	root, srcAbs, srcRel, dstAbs, dstRel, err := resolveMoveTargets(ctx, req)
	if err != nil {
		return nil, err
	}
	return p.buildMovePlan(root, srcAbs, srcRel, dstAbs, dstRel, req.Symbol)
}

func resolveMoveTargets(ctx context.Context, req MoveRequest) (root, srcAbs, srcRel, dstAbs, dstRel string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", "", "", "", &RefactorError{
			Kind:    KindTimeoutError,
			Code:    CodeUnclassified,
			Message: "move planning cancelled",
			Cause:   err,
		}
	}
	if strutil.IsBlank(req.Symbol) || strutil.IsBlank(req.FromFile) || strutil.IsBlank(req.ToFile) {
		return "", "", "", "", "", &RefactorError{
			Kind:    KindConflictError,
			Code:    CodeMoveFilesRequired,
			Message: "move operation requires symbol, from_file, and to_file",
			Remediation: []string{
				"Provide symbol, from_file, and to_file parameters.",
			},
		}
	}
	root = defaultRoot(req.Root)
	srcAbs, srcRel, err = resolveContainedPath(root, req.FromFile)
	if err != nil {
		return "", "", "", "", "", err
	}
	dstAbs, dstRel, err = resolveContainedPath(root, req.ToFile)
	if err != nil {
		return "", "", "", "", "", err
	}
	return root, srcAbs, srcRel, dstAbs, dstRel, nil
}

func (p *PolyglotProvider) buildMovePlan(root, srcAbs, srcRel, dstAbs, dstRel, symbol string) (*Plan, error) {
	srcRaw, err := fileutil.ReadFile(srcAbs)
	if err != nil {
		return nil, &RefactorError{Kind: KindIOError, Code: CodeUnclassified, Message: "failed to read source file for move", File: srcRel, Cause: err}
	}
	dstRaw, err := fileutil.ReadFile(dstAbs)
	if err != nil {
		return nil, &RefactorError{Kind: KindIOError, Code: CodeUnclassified, Message: "failed to read destination file for move", File: dstRel, Cause: err}
	}
	dstMatches, err := p.spec.extractor.Extract(dstRel, dstRaw, search.SearchOptions{Mode: search.ModeAST})
	if err != nil {
		return nil, err
	}
	for _, m := range dstMatches {
		if m.SymbolName == symbol {
			return nil, &RefactorError{
				Kind:    KindConflictError,
				Code:    CodeMoveDestConflict,
				Message: "destination file already contains declaration with same symbol",
				Symbol:  symbol,
				File:    dstRel,
				Remediation: []string{
					"Choose a different destination file or rename the conflicting symbol first.",
				},
			}
		}
	}
	srcMatches, err := p.spec.extractor.Extract(srcRel, srcRaw, search.SearchOptions{Mode: search.ModeAST})
	if err != nil {
		return nil, err
	}
	decl, ok := firstSymbolMatch(srcMatches, symbol, "")
	if !ok {
		return nil, &RefactorError{
			Kind:    KindAmbiguousMatch,
			Code:    CodeMoveSymbolNotFound,
			Message: "symbol not found in source file",
			Symbol:  symbol,
			File:    srcRel,
			Remediation: []string{
				"Verify symbol and from_file pairing.",
				fmt.Sprintf("Use %s to locate the declaration file.", paths.CLIInvocation("grep --ast")),
			},
		}
	}
	srcOut, block := p.extractDeclarationBlock(srcRaw, decl.Line)
	dstOut := appendMovedBlock(dstRaw, block)
	return &Plan{
		Language:  p.spec.language,
		Operation: OperationMove,
		Root:      root,
		DryRun:    true,
		Applied:   false,
		Changes: []Change{
			{File: srcRel, Kind: OperationMove, Description: fmt.Sprintf("remove %s from %s", symbol, srcRel)},
			{File: dstRel, Kind: OperationMove, Description: fmt.Sprintf("append %s to %s", symbol, dstRel)},
		},
		Buffers: map[string][]byte{
			srcAbs: srcOut,
			dstAbs: dstOut,
		},
	}, nil
}

// PlanEdit plans structured replace/append edits across contained workspace files.
func (p *PolyglotProvider) PlanEdit(ctx context.Context, req EditRequest) (*Plan, error) {
	return planStructuredEdits(p.spec.language, ctx, req)
}

// AnalyzeImpact resolves a symbol declaration and collects comment-safe references and call sites.
func (p *PolyglotProvider) AnalyzeImpact(ctx context.Context, req ImpactRequest) (*ImpactResult, error) {
	if strutil.IsBlank(req.Symbol) {
		return nil, &RefactorError{
			Kind:    KindConflictError,
			Code:    CodeImpactSymbolRequired,
			Message: "impact analysis requires a non-blank symbol name",
			Remediation: []string{
				"Provide a symbol name to analyze.",
			},
		}
	}
	root, files, decl, err := p.prepareTarget(ctx, req.Root, req.Symbol, req.DeclPath, "", false)
	if err != nil {
		return nil, err
	}
	refs, calls, err := p.scanSymbolImpact(root, files, req.Symbol, decl)
	if err != nil {
		return nil, err
	}
	sortPolyglotMatches(refs)
	sortPolyglotMatches(calls)
	return &ImpactResult{
		Language:     p.spec.language,
		Symbol:       req.Symbol,
		Declarations: []Match{decl},
		References:   refs,
		CallSites:    calls,
	}, nil
}

func (p *PolyglotProvider) collectFiles(ctx context.Context, root string) ([]string, error) {
	extSet := make(map[string]bool, len(p.spec.extensions))
	for _, ext := range p.spec.extensions {
		extSet[ext] = true
	}
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if d.IsDir() {
			if shouldSkipPolyglotDir(d.Name()) && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		if extSet[strings.ToLower(filepath.Ext(d.Name()))] {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(out)
	return out, nil
}

func shouldSkipPolyglotDir(name string) bool {
	switch name {
	case gitDirPrefix, paths.ProjectDataDir, "node_modules", "dist", "build", "target", "__pycache__", ".venv", "venv", "vendor":
		return true
	default:
		return strings.HasPrefix(name, ".") && len(name) > 1
	}
}

func (p *PolyglotProvider) prepareTarget(ctx context.Context, rawRoot, symbol, fileHint, symKind string, isRename bool) (string, []string, Match, error) {
	root := defaultRoot(rawRoot)
	files, err := p.collectFiles(ctx, root)
	if err != nil {
		return "", nil, Match{}, err
	}
	decl, err := p.selectSingleDecl(root, files, symbol, fileHint, symKind, isRename)
	if err != nil {
		return "", nil, Match{}, err
	}
	return root, files, decl, nil
}

func (p *PolyglotProvider) selectSingleDecl(root string, files []string, symbol, fileHint, symKind string, isRename bool) (Match, error) {
	normHint := filepath.ToSlash(strings.TrimPrefix(filepath.Clean(fileHint), "./"))
	var found []Match
	for _, absPath := range files {
		rel := relToRoot(root, absPath)
		if fileHint != "" && rel != normHint && absPath != fileHint {
			continue
		}
		raw, err := fileutil.ReadFile(absPath)
		if err != nil {
			return Match{}, err
		}
		matches, err := p.spec.extractor.Extract(rel, raw, search.SearchOptions{Mode: search.ModeAST})
		if err != nil {
			return Match{}, err
		}
		for _, m := range matches {
			if m.SymbolName != symbol {
				continue
			}
			if symKind != "" && !strings.EqualFold(m.SymbolKind, symKind) {
				continue
			}
			found = append(found, Match{
				File:    rel,
				Line:    m.Line,
				Column:  m.Column,
				Content: declLabelPrefix + m.SymbolName,
			})
		}
	}
	return validateSingleDeclMatch(found, symbol, fileHint, isRename)
}

func validateSingleDeclMatch(found []Match, symbol, fileHint string, isRename bool) (Match, error) {
	if len(found) == 0 {
		code := CodeImpactNoDecl
		msg := "could not find symbol declaration for impact analysis"
		rem := fmt.Sprintf("Use %s to find the declaration name and file path.", paths.CLIInvocation("grep --ast"))
		if isRename {
			code = CodeRenameNoMatch
			msg = "no matching declaration found to rename"
			rem = fmt.Sprintf("Use %s to inspect exact symbol name and declaration file.", paths.CLIInvocation("grep --ast"))
		}
		return Match{}, &RefactorError{
			Kind:        KindAmbiguousMatch,
			Code:        code,
			Message:     msg,
			Symbol:      symbol,
			File:        fileHint,
			Remediation: []string{rem},
		}
	}
	if len(found) > 1 {
		code := CodeImpactAmbiguous
		msg := "multiple declarations match impact symbol"
		rem := "Provide decl_path (--path) to disambiguate the declaration file."
		if isRename {
			code = CodeRenameAmbiguous
			msg = "multiple declarations match symbol; pass decl_file (--decl-file) or --kind to disambiguate"
			rem = "Provide --decl-file to narrow the declaration target."
		}
		return Match{}, &RefactorError{
			Kind:        KindAmbiguousMatch,
			Code:        code,
			Message:     msg,
			Symbol:      symbol,
			Evidence:    fmt.Sprintf("matched declarations: %d", len(found)),
			Remediation: []string{rem},
		}
	}
	return found[0], nil
}

func (p *PolyglotProvider) rewriteFileSymbol(absPath, symbol, newName string) ([]byte, int, error) {
	raw, err := fileutil.ReadFile(absPath)
	if err != nil {
		return nil, 0, err
	}
	lines := bytes.Split(raw, []byte("\n"))
	sanitizer := p.spec.newSanitizer()
	total := 0
	for i, lineBytes := range lines {
		sanitized := sanitizer.SanitizeLine(lineBytes)
		cols := findIdentifierColumns(sanitized, symbol, p.spec.ignoreSingleQuotePrefix)
		if len(cols) == 0 {
			continue
		}
		lines[i] = replaceLineColumns(lineBytes, cols, len(symbol), newName)
		total += len(cols)
	}
	if total == 0 {
		return nil, 0, nil
	}
	return bytes.Join(lines, []byte("\n")), total, nil
}

func (p *PolyglotProvider) scanSymbolImpact(root string, files []string, symbol string, decl Match) ([]Match, []Match, error) {
	var refs []Match
	var calls []Match
	for _, absPath := range files {
		raw, err := fileutil.ReadFile(absPath)
		if err != nil {
			return nil, nil, err
		}
		rel := relToRoot(root, absPath)
		lines := bytes.Split(raw, []byte("\n"))
		sanitizer := p.spec.newSanitizer()
		for i, lineBytes := range lines {
			lineNo := i + 1
			sanitized := sanitizer.SanitizeLine(lineBytes)
			cols := findIdentifierColumns(sanitized, symbol, p.spec.ignoreSingleQuotePrefix)
			for _, col := range cols {
				col1 := col + 1
				if rel == decl.File && lineNo == decl.Line && col1 == decl.Column {
					continue
				}
				refs = append(refs, Match{File: rel, Line: lineNo, Column: col1, Content: refLabelPrefix + symbol})
				if isCallOccurrence(sanitized, col+len(symbol)) {
					calls = append(calls, Match{File: rel, Line: lineNo, Column: col1, Content: callLabelPrefix + symbol})
				}
			}
		}
	}
	return refs, calls, nil
}

func (p *PolyglotProvider) extractDeclarationBlock(srcRaw []byte, startLine int) ([]byte, string) {
	lines := strings.Split(string(srcRaw), newlineSuffix)
	startIdx := startLine - 1
	if startIdx < 0 || startIdx >= len(lines) {
		return srcRaw, ""
	}
	sanitizer := p.spec.newSanitizer()
	sanitized := make([]string, len(lines))
	for i, l := range lines {
		sanitized[i] = sanitizer.SanitizeLine([]byte(l))
	}
	endIdx := startIdx
	if p.spec.isBraceBlock {
		endIdx = findBraceBlockEnd(sanitized, startIdx)
	} else {
		endIdx = findIndentBlockEnd(sanitized, startIdx)
	}
	block := strings.Join(lines[startIdx:endIdx+1], newlineSuffix)
	remaining := append([]string{}, lines[:startIdx]...)
	remaining = append(remaining, lines[endIdx+1:]...)
	return []byte(strings.Join(remaining, newlineSuffix)), block
}

func findBraceBlockEnd(sanitized []string, startIdx int) int {
	depth := 0
	sawBrace := false
	for i := startIdx; i < len(sanitized); i++ {
		opens := strings.Count(sanitized[i], "{")
		closes := strings.Count(sanitized[i], "}")
		if opens > 0 {
			sawBrace = true
		}
		depth += opens - closes
		if sawBrace && depth <= 0 {
			return i
		}
		if !sawBrace && strings.Contains(sanitized[i], ";") {
			return i
		}
	}
	return startIdx
}

func findIndentBlockEnd(sanitized []string, startIdx int) int {
	baseIndent := measureIndentWidth(sanitized[startIdx])
	lastContent := startIdx
	for i := startIdx + 1; i < len(sanitized); i++ {
		if strings.TrimSpace(sanitized[i]) == "" {
			continue
		}
		if measureIndentWidth(sanitized[i]) <= baseIndent {
			break
		}
		lastContent = i
	}
	return lastContent
}

func measureIndentWidth(line string) int {
	width := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			width++
		case '\t':
			width += polyglotPyTabWidth
		default:
			return width
		}
	}
	return width
}

func appendMovedBlock(dstRaw []byte, block string) []byte {
	dstStr := string(dstRaw)
	if dstStr != "" && !strings.HasSuffix(dstStr, newlineSuffix) {
		dstStr += newlineSuffix
	}
	if dstStr != "" && !strings.HasSuffix(dstStr, newlineSuffix+newlineSuffix) {
		dstStr += newlineSuffix
	}
	dstStr += block
	if !strings.HasSuffix(dstStr, newlineSuffix) {
		dstStr += newlineSuffix
	}
	return []byte(dstStr)
}

func findIdentifierColumns(line, ident string, ignoreSingleQuotePrefix bool) []int {
	if ident == "" || len(line) < len(ident) {
		return nil
	}
	var cols []int
	offset := 0
	for offset <= len(line)-len(ident) {
		idx := strings.Index(line[offset:], ident)
		if idx < 0 {
			break
		}
		start := offset + idx
		end := start + len(ident)
		if isIdentBoundary(line, start, end, ignoreSingleQuotePrefix) {
			cols = append(cols, start)
		}
		offset = end
	}
	return cols
}

func isIdentBoundary(line string, start, end int, ignoreSingleQuotePrefix bool) bool {
	if start > 0 {
		prev := rune(line[start-1])
		if isIdentChar(prev) || (ignoreSingleQuotePrefix && prev == '\'') {
			return false
		}
	}
	if end < len(line) && isIdentChar(rune(line[end])) {
		return false
	}
	return true
}

func isIdentChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

func replaceLineColumns(raw []byte, cols []int, symLen int, newName string) []byte {
	var buf bytes.Buffer
	cursor := 0
	for _, col := range cols {
		if col < cursor || col+symLen > len(raw) {
			continue
		}
		buf.Write(raw[cursor:col])
		buf.WriteString(newName)
		cursor = col + symLen
	}
	buf.Write(raw[cursor:])
	return buf.Bytes()
}

func isCallOccurrence(sanitized string, afterEnd int) bool {
	for i := afterEnd; i < len(sanitized); i++ {
		ch := sanitized[i]
		if ch == ' ' || ch == '\t' {
			continue
		}
		return ch == '('
	}
	return false
}

func firstSymbolMatch(matches []search.Match, symbol, kind string) (search.Match, bool) {
	for _, m := range matches {
		if m.SymbolName != symbol {
			continue
		}
		if kind != "" && !strings.EqualFold(m.SymbolKind, kind) {
			continue
		}
		return m, true
	}
	return search.Match{}, false
}

func sortPolyglotMatches(ms []Match) {
	slices.SortFunc(ms, func(a, b Match) int {
		if c := cmp.Compare(a.File, b.File); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}
		return cmp.Compare(a.Column, b.Column)
	})
}
