package vet

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckCLIBuilders_ReturnsBuilderParseError(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "pkg", "cli", "bldr_cli_cmd_v1")
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "broken.go"), []byte("package bldr_cli_cmd_v1\nfunc (\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := CheckCLIBuilders(root, DefaultConfig(), nil); err == nil {
		t.Fatal("CheckCLIBuilders returned nil for an unparseable builder file")
	}
}
