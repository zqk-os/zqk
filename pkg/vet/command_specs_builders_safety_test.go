package vet

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckCommandSpecsHandlesWhitespaceOnlyNameWithoutPanic(t *testing.T) {
	root := t.TempDir()
	specsDir := filepath.Join(root, paths.ProjectDataDir, paths.CLISpecsDir)
	if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specsDir: %v", err)
	}
	specContent := "name: \"   \"\nshort: \"whitespace name spec\"\n"
	if err := fileutil.WriteFile(filepath.Join(specsDir, "blank_command.yaml"), []byte(specContent), paths.FilePerm600); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	findings, err := CheckCommandSpecs(root, nil, nil)
	if err != nil {
		t.Fatalf("CheckCommandSpecs returned unexpected error: %v", err)
	}
	if len(findings) == 0 {
		t.Fatal("expected schema validation finding for whitespace-only spec name")
	}
}

func TestCheckCLIBuildersHandlesWhitespaceOnlyUseWithoutPanic(t *testing.T) {
	root := t.TempDir()
	cmdSubdir := filepath.Join(root, "cmd", "zqk", "demo")
	if err := fileutil.MkdirAll(cmdSubdir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cmdSubdir: %v", err)
	}
	goSrc := `package demo

import "github.com/spf13/cobra"

func NewBlankCmd() *cobra.Command {
	return &cobra.Command{Use: "   "}
}
`
	if err := fileutil.WriteFile(filepath.Join(cmdSubdir, "blank.go"), []byte(goSrc), paths.FilePerm600); err != nil {
		t.Fatalf("write blank.go: %v", err)
	}

	if _, err := CheckCLIBuilders(root, nil, nil); err != nil {
		t.Fatalf("CheckCLIBuilders returned unexpected error: %v", err)
	}
}
