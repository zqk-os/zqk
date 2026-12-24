package testdiscovery

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
)

// GoDiscoverer statically discovers tests in Go source files using AST parsing.
type GoDiscoverer struct{}

func NewGoDiscoverer() *GoDiscoverer {
	return &GoDiscoverer{}
}

func (d *GoDiscoverer) Language() string {
	return "go"
}

func (d *GoDiscoverer) CanHandle(relPath string) bool {
	return strings.HasSuffix(relPath, "_test.go")
}

var (
	critRegex = regexp.MustCompile(`(?i)(?:criteria|validates|crit):\s*([A-Za-z0-9_\-,\s]+)`)
	reqRegex  = regexp.MustCompile(`(?i)(?:requirement|req):\s*([A-Za-z0-9_\-,\s]+)`)
	tagRegex  = regexp.MustCompile(`(?i)(?:scenario|tag):\s*([^\n\r]+)`)
)

func (d *GoDiscoverer) Discover(ctx context.Context, projectRoot, relPath string, content []byte) ([]DiscoveredTarget, error) {
	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, filepath.Base(relPath), content, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	fileTags := extractGoBuildTags(node.Comments)
	pkgName := node.Name.Name
	pkgTarget := resolveGoPackageTarget(relPath)

	var targets []DiscoveredTarget
	for _, decl := range node.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name == nil {
			continue
		}

		name := fn.Name.Name
		isTest := strings.HasPrefix(name, "Test")
		isBenchmark := strings.HasPrefix(name, "Benchmark")
		isExample := strings.HasPrefix(name, "Example")
		if !isTest && !isBenchmark && !isExample {
			continue
		}

		criteriaRefs, reqRefs, fnTags := extractGoFuncMetadata(fn.Doc, fileTags)
		execCmd := fmt.Sprintf("go test -run '^%s$' %s", name, pkgTarget)
		if isBenchmark {
			execCmd = fmt.Sprintf("go test -bench '^%s$' -run '^$' %s", name, pkgTarget)
		}

		targets = append(targets, DiscoveredTarget{
			Path:             relPath,
			Language:         "go",
			Package:          pkgName,
			Function:         name,
			Line:             fset.Position(fn.Pos()).Line,
			Tags:             fnTags,
			CriteriaRefs:     criteriaRefs,
			RequirementRefs:  reqRefs,
			ExecutionCommand: execCmd,
		})
	}

	return targets, nil
}

func resolveGoPackageTarget(relPath string) string {
	relDir := filepath.Dir(relPath)
	if relDir == "." || relDir == "" {
		return "."
	}
	return "./" + relDir
}

func extractGoBuildTags(comments []*ast.CommentGroup) []string {
	var fileTags []string
	for _, commentGroup := range comments {
		for _, c := range commentGroup.List {
			text := strings.TrimSpace(c.Text)
			if strings.HasPrefix(text, "//go:build ") {
				tags := strings.TrimSpace(strings.TrimPrefix(text, "//go:build "))
				fileTags = append(fileTags, strings.Fields(tags)...)
			} else if strings.HasPrefix(text, "// +build ") {
				tags := strings.TrimSpace(strings.TrimPrefix(text, "// +build "))
				fileTags = append(fileTags, strings.Fields(tags)...)
			}
		}
	}
	return fileTags
}

func extractGoFuncMetadata(doc *ast.CommentGroup, fileTags []string) ([]string, []string, []string) {
	var criteriaRefs []string
	var reqRefs []string
	fnTags := append([]string(nil), fileTags...)

	if doc == nil {
		return criteriaRefs, reqRefs, fnTags
	}
	for _, comment := range doc.List {
		txt := comment.Text
		criteriaRefs = appendCommaSeparatedMatches(criteriaRefs, critRegex, txt)
		reqRefs = appendCommaSeparatedMatches(reqRefs, reqRegex, txt)
		if m := tagRegex.FindStringSubmatch(txt); len(m) > 1 {
			fnTags = append(fnTags, strings.TrimSpace(m[1]))
		}
	}
	return criteriaRefs, reqRefs, fnTags
}

func appendCommaSeparatedMatches(dst []string, re *regexp.Regexp, txt string) []string {
	m := re.FindStringSubmatch(txt)
	if len(m) <= 1 {
		return dst
	}
	for _, p := range strings.Split(m[1], ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			dst = append(dst, p)
		}
	}
	return dst
}
