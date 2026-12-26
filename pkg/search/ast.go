package search

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"

	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	goExt = ".go"
)

// GoASTExtractor is the built-in ASTExtractor adapter for Go source files using go/parser.
type GoASTExtractor struct{}

// NewGoASTExtractor constructs the built-in Go ASTExtractor adapter.
func NewGoASTExtractor() *GoASTExtractor {
	return &GoASTExtractor{}
}

// Language returns the canonical language identifier ("go").
func (e *GoASTExtractor) Language() string {
	return astLangGo
}

// Extensions returns the Go file extensions handled by this adapter.
func (e *GoASTExtractor) Extensions() []string {
	return []string{goExt}
}

// receiverTypeName extracts clean receiver type name from AST FieldList.
func receiverTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	t := recv.List[0].Type
	for {
		if star, ok := t.(*ast.StarExpr); ok {
			t = star.X
		} else {
			break
		}
	}
	if ident, ok := t.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

// ASTSearchFile inspects a supported source file via DefaultASTRegistry
// and returns matching structural declarations.
func ASTSearchFile(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if len(data) == 0 {
		var err error
		data, err = fileutil.ReadFile(filePath)
		if err != nil {
			return nil, err
		}
	}
	if isUnsafeASTInput(data) {
		return nil, nil
	}

	extractor, ok := DefaultASTRegistry().ForPath(filePath)
	if !ok {
		return nil, nil
	}
	return extractor.Extract(filePath, data, opts)
}

// Extract parses Go source data using go/parser and returns matching structural declarations.
func (e *GoASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTInput(data) {
		return nil, nil
	}

	fset := token.NewFileSet()
	fileNode, err := parser.ParseFile(fset, filePath, data, parser.ParseComments)
	if err != nil {
		// Non-fatal parse errors (e.g. template go files or partial syntax)
		logging.LogSwallowedError(err)
		return nil, nil
	}

	queryRegex, err := compileASTQueryRegex(opts)
	if err != nil {
		return nil, err
	}

	lines := bytes.Split(data, []byte("\n"))
	var matches []Match

	for _, decl := range fileNode.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if m, ok := extractGoFuncDecl(fset, filePath, lines, d, opts, queryRegex); ok {
				matches = append(matches, m)
			}
		case *ast.GenDecl:
			if opts.ASTReceiver != "" {
				continue
			}
			matches = append(matches, extractGoGenDecl(fset, filePath, lines, d, opts, queryRegex)...)
		}
	}

	sortMatchesDeterministically(matches)
	return matches, nil
}

func astLineAt(lines [][]byte, line int) string {
	lineIdx := line - 1
	if lineIdx >= 0 && lineIdx < len(lines) {
		return string(lines[lineIdx])
	}
	return ""
}

func extractGoFuncDecl(fset *token.FileSet, filePath string, lines [][]byte, d *ast.FuncDecl, opts SearchOptions, queryRegex *regexp.Regexp) (Match, bool) {
	recv := receiverTypeName(d.Recv)
	kind := "func"
	if recv != "" {
		kind = "method"
	}

	if !matchASTKind(opts.ASTKind, kind) {
		return Match{}, false
	}
	if opts.ASTReceiver != "" && (recv == "" || !matchASTReceiver(opts.ASTReceiver, recv, opts.CaseInsensitive)) {
		return Match{}, false
	}
	if !matchASTName(opts.Query, d.Name.Name, queryRegex, opts.CaseInsensitive) {
		return Match{}, false
	}

	startPos := fset.Position(d.Pos())
	endPos := fset.Position(d.End())
	lineIdx := startPos.Line - 1
	before, after := collectASTContext(lines, lineIdx, opts.ContextLines)

	return Match{
		File:          filePath,
		Line:          startPos.Line,
		Column:        startPos.Column,
		EndLine:       endPos.Line,
		LineContent:   astLineAt(lines, startPos.Line),
		ContextBefore: before,
		ContextAfter:  after,
		SymbolKind:    kind,
		SymbolName:    d.Name.Name,
		Receiver:      recv,
	}, true
}

func extractGoGenDecl(fset *token.FileSet, filePath string, lines [][]byte, d *ast.GenDecl, opts SearchOptions, queryRegex *regexp.Regexp) []Match {
	switch d.Tok {
	case token.TYPE:
		return extractGoTypeDecls(fset, filePath, lines, d, opts, queryRegex)
	case token.VAR, token.CONST:
		return extractGoValueDecls(fset, filePath, lines, d, opts, queryRegex)
	default:
		return nil
	}
}

func extractGoTypeDecls(fset *token.FileSet, filePath string, lines [][]byte, d *ast.GenDecl, opts SearchOptions, queryRegex *regexp.Regexp) []Match {
	var matches []Match
	for _, spec := range d.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok {
			continue
		}
		kind := "type"
		switch ts.Type.(type) {
		case *ast.StructType:
			kind = "struct"
		case *ast.InterfaceType:
			kind = "interface"
		}
		if !matchASTKind(opts.ASTKind, kind) || !matchASTName(opts.Query, ts.Name.Name, queryRegex, opts.CaseInsensitive) {
			continue
		}
		startPos := fset.Position(ts.Pos())
		endPos := fset.Position(ts.End())
		matches = append(matches, Match{
			File:        filePath,
			Line:        startPos.Line,
			Column:      startPos.Column,
			EndLine:     endPos.Line,
			LineContent: astLineAt(lines, startPos.Line),
			SymbolKind:  kind,
			SymbolName:  ts.Name.Name,
		})
	}
	return matches
}

func extractGoValueDecls(fset *token.FileSet, filePath string, lines [][]byte, d *ast.GenDecl, opts SearchOptions, queryRegex *regexp.Regexp) []Match {
	kind := "var"
	if d.Tok == token.CONST {
		kind = "const"
	}
	if !matchASTKind(opts.ASTKind, kind) {
		return nil
	}

	var matches []Match
	for _, spec := range d.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for _, nameIdent := range vs.Names {
			if !matchASTName(opts.Query, nameIdent.Name, queryRegex, opts.CaseInsensitive) {
				continue
			}
			startPos := fset.Position(nameIdent.Pos())
			endPos := fset.Position(vs.End())
			matches = append(matches, Match{
				File:        filePath,
				Line:        startPos.Line,
				Column:      startPos.Column,
				EndLine:     endPos.Line,
				LineContent: astLineAt(lines, startPos.Line),
				SymbolKind:  kind,
				SymbolName:  nameIdent.Name,
			})
		}
	}
	return matches
}
