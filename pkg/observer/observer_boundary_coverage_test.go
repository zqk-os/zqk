package observer

import (
	"context"
	"go/ast"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestObserver_TypeStringComplexityAndParamsBoundaries(t *testing.T) {
	t.Parallel()

	// Exercise all typeString AST expression types and calculateComplexity branches.
	src := `package sample

import "context"

type Handler func(ctx context.Context, items []string, m map[string]*int, cb func(int), s struct{ A int }, i interface{})

func ComplexControl(ctx context.Context, ch chan int, xs []int) int {
	total := 0
	if len(xs) > 0 && ctx != nil || total == 0 {
		for i := 0; i < len(xs); i++ {
			total += xs[i]
		}
		for _, v := range xs {
			switch v {
			case 1:
				total++
			default:
				total--
			}
		}
		select {
		case v := <-ch:
			total += v
		default:
		}
	}
	return total
}
`
	dir := t.TempDir()
	goPath := filepath.Join(dir, "sample.go")
	if err := fileutil.WriteFile(goPath, []byte(src), paths.FilePerm644); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}

	ext := &GoExtractor{}
	entities, err := ext.ExtractFile(context.Background(), goPath, []byte(src))
	if err != nil {
		t.Fatalf("ExtractFile failed: %v", err)
	}
	if len(entities) < 2 {
		t.Fatalf("expected at least 2 entities, got %d", len(entities))
	}

	// Direct unit assertions for default/nil branches.
	if got := typeString(&ast.ChanType{Value: ast.NewIdent("int")}); !strings.Contains(got, "ChanType") {
		t.Fatalf("expected fallback ChanType string, got %q", got)
	}
	if got := paramsString(nil); got != "()" {
		t.Fatalf("expected empty parens for nil FuncType, got %q", got)
	}
	if calls, deps := collectDependencies(nil); len(calls) != 0 || len(deps) != 0 {
		t.Fatalf("expected empty deps for nil node, got %v %v", calls, deps)
	}
}

func TestObserver_CollectQueryFilesAndExtractFromDirBoundaries(t *testing.T) {
	t.Parallel()

	// 1. Canceled context on ExtractFromDir and collectSourceFiles.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ExtractFromDir(canceledCtx, nil, t.TempDir(), []Extractor{&GoExtractor{}}); err == nil {
		t.Fatal("expected error for canceled ExtractFromDir context")
	}
	if _, err := collectSourceFiles(canceledCtx, nil, ".", nil); err == nil {
		t.Fatal("expected error for canceled collectSourceFiles context")
	}

	// 2. Non-standard root layout (no pkg/cmd/internal) with root .go, subdir .go, hidden dir, and vendor dir.
	root := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(root, "root.go"), []byte("package main\nfunc RootFn() {}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write root.go: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, "custom"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir custom: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "custom", "sub.go"), []byte("package custom\nfunc SubFn() {}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write sub.go: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, ".hidden"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .hidden: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, ".hidden", "skip.go"), []byte("package hidden\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write skip.go: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, "vendor"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir vendor: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "vendor", "dep.go"), []byte("package dep\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write dep.go: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "README.md"), []byte("# docs\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}

	files, err := collectQueryFiles(context.Background(), root, "")
	if err != nil {
		t.Fatalf("collectQueryFiles root fallback failed: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 Go files (root.go + custom/sub.go), got %d: %v", len(files), files)
	}

	// Single Go file relPath succeeds.
	single, err := collectQueryFiles(context.Background(), root, "root.go")
	if err != nil || len(single) != 1 {
		t.Fatalf("expected 1 file for root.go, got %v, err=%v", single, err)
	}

	// Non-Go file relPath fails.
	if _, err := collectQueryFiles(context.Background(), root, "README.md"); err == nil {
		t.Fatal("expected error for non-Go relPath")
	}

	// Escaping relPath fails.
	if _, err := collectQueryFiles(context.Background(), root, "../outside.go"); err == nil {
		t.Fatal("expected error for escaping relPath")
	}

	// Missing relPath fails.
	if _, err := collectQueryFiles(context.Background(), root, "does-not-exist.go"); err == nil {
		t.Fatal("expected error for missing relPath")
	}

	// ExtractFromDir with nil fsys walks root and skips hidden/vendor dirs.
	res, err := ExtractFromDir(context.Background(), nil, root, []Extractor{&GoExtractor{}})
	if err != nil {
		t.Fatalf("ExtractFromDir failed: %v", err)
	}
	if res == nil || len(res.Entities) < 2 {
		t.Fatalf("expected >=2 extracted entities, got %+v", res)
	}
}

func TestObserver_SemanticEnhancerNilClientAndEmptyResult(t *testing.T) {
	t.Parallel()

	enhancer := NewSemanticEnhancer(context.Background(), nil, nil)
	if enhancer == nil || enhancer.client == nil {
		t.Fatal("expected NewSemanticEnhancer with nil client to initialize default client")
	}
	if err := enhancer.Enhance(context.Background(), nil); err != nil {
		t.Fatalf("expected nil error for nil ExtractResult, got %v", err)
	}
	if err := enhancer.Enhance(context.Background(), &ExtractResult{}); err != nil {
		t.Fatalf("expected nil error for empty ExtractResult, got %v", err)
	}
}
