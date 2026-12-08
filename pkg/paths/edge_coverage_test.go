package paths

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPaths_ProductCLIAndMCPServeEdges(t *testing.T) {
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "custom-zqk")
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\n"), FilePerm755); err != nil {
		t.Fatalf("write fakeBin: %v", err)
	}

	// ZQK_BIN override.
	t.Setenv(zqkenv.Bin().Name(), fakeBin)
	if got := resolveProductCLI(dir); got != fakeBin {
		t.Fatalf("resolveProductCLI(ZQK_BIN) = %q, want %q", got, fakeBin)
	}

	// ZQK_STABLE_BINARY_PATH override when ZQK_BIN is empty.
	t.Setenv(zqkenv.Bin().Name(), "")
	t.Setenv(zqkenv.StableBinaryPath().Name(), fakeBin)
	if got := resolveProductCLI(dir); got != fakeBin {
		t.Fatalf("resolveProductCLI(STABLE) = %q, want %q", got, fakeBin)
	}

	// Candidate on disk under projectRoot/bin/<exe>.
	t.Setenv(zqkenv.StableBinaryPath().Name(), "")
	binDir := filepath.Join(dir, RepoBinDir)
	if err := fileutil.MkdirAll(binDir, DirPerm755); err != nil {
		t.Fatalf("mkdir binDir: %v", err)
	}
	repoBin := filepath.Join(binDir, BrandExecutableName())
	if err := fileutil.WriteFile(repoBin, []byte("#!/bin/sh\n"), FilePerm755); err != nil {
		t.Fatalf("write repoBin: %v", err)
	}
	if got := resolveProductCLI(dir); got != repoBin {
		t.Fatalf("resolveProductCLI(candidate) = %q, want %q", got, repoBin)
	}

	// Fallback when projectRoot has no binary on disk.
	emptyRoot := t.TempDir()
	if got := resolveProductCLI(emptyRoot); got == "" {
		t.Fatal("expected non-empty fallback from resolveProductCLI")
	}

	// MCPServeCommandLine single-token (no args), multi-token, and default.
	if got := MCPServeCommandLine("/usr/local/bin/custom-mcp", dir); got != "/usr/local/bin/custom-mcp" {
		t.Fatalf("MCPServeCommandLine(single) = %q", got)
	}
	if got := MCPServeCommandLine("/usr/local/bin/custom-mcp serve --stdio", dir); got != "/usr/local/bin/custom-mcp serve --stdio" {
		t.Fatalf("MCPServeCommandLine(multi) = %q", got)
	}
	if got := MCPServeCommandLine("", dir); !strings.Contains(got, "mcp serve") {
		t.Fatalf("MCPServeCommandLine(default) = %q, want mcp serve", got)
	}

	// existingFile edge cases.
	if existingFile("   ") {
		t.Fatal("expected existingFile(whitespace) == false")
	}
	if existingFile(dir) {
		t.Fatal("expected existingFile(dir) == false")
	}
}

func TestPaths_ProjectPathAndModuleRootEdges(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "sub", "file.txt")
	if !UnderProjectRoot(dir, child) {
		t.Fatal("expected child to be under project root")
	}
	if UnderProjectRoot(dir, dir+"-sibling/file.txt") {
		t.Fatal("expected sibling prefix not to be under project root")
	}
	if UnderProjectRoot("", child) || UnderProjectRoot(dir, "") {
		t.Fatal("expected empty root or path to return false")
	}
	if got, err := ProjectPath(dir, "a", "b"); err != nil || got != filepath.Join(dir, "a", "b") {
		t.Fatalf("ProjectPath = (%q, %v)", got, err)
	}
	if _, err := ProjectPath("", "a"); err == nil {
		t.Fatal("expected ProjectPath(empty root) error")
	}

	// ModuleRootFromPath & ModuleImportPath with valid go.mod and missing go.mod.
	modDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/testmod\n\ngo 1.24\n"), FilePerm644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	nested := filepath.Join(modDir, "pkg", "sub")
	if err := fileutil.MkdirAll(nested, DirPerm755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if got, err := ModuleRootFromPath(nested); err != nil || got != modDir {
		t.Fatalf("ModuleRootFromPath = (%q, %v), want %q", got, err, modDir)
	}
	if got, err := ModuleImportPath(modDir); err != nil || got != "example.com/testmod" {
		t.Fatalf("ModuleImportPath = (%q, %v), want example.com/testmod", got, err)
	}
	if _, err := ModuleImportPath(""); err == nil {
		t.Fatal("expected ModuleImportPath(empty) error")
	}
	if _, err := ModuleImportPath(t.TempDir()); err == nil {
		t.Fatal("expected ModuleImportPath(missing) error")
	}
}

func TestPaths_CLIInvocationAndUsageEdges(t *testing.T) {
	if got := CLIInvocation("   "); got != "" {
		t.Fatalf("CLIInvocation(blank) = %q", got)
	}
	if got := CLIInvocation("git status && zqk system check"); !strings.Contains(got, "git status &&") {
		t.Fatalf("CLIInvocation(compound) = %q", got)
	}
	if got := CLIUsage("system", " ", "doctor"); !strings.HasSuffix(got, "system doctor") {
		t.Fatalf("CLIUsage = %q", got)
	}
}
