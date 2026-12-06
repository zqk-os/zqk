package eval

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvaluateGoFileAST_POLCode006_FilesystemOnly(t *testing.T) {
	dir := t.TempDir()
	eng := &Engine{projectRoot: dir}

	cleanProcessFile := filepath.Join(dir, "process_calls.go")
	cleanSrc := `package sample

import "os"

func inspectProcess(err error) (int, []string, string, string, bool) {
	_, _ = os.UserHomeDir()
	_, _ = os.UserCacheDir()
	_, _ = os.Getwd()
	_, _ = os.Executable()
	return os.Getpid(), os.Environ(), os.Getenv("HOME"), os.TempDir(), os.IsNotExist(err) || os.IsExist(err) || os.IsPermission(err)
}
`
	if err := fileutil.WriteFile(cleanProcessFile, []byte(cleanSrc), 0o644); err != nil {
		t.Fatalf("write cleanProcessFile: %v", err)
	}
	if violations := eng.inspectFile("process_calls.go", nil); len(violations) != 0 {
		t.Fatalf("expected 0 POL-CODE-006 violations for non-filesystem os.* calls, got: %+v", violations)
	}

	fsViolationFile := filepath.Join(dir, "fs_calls.go")
	fsSrc := "package sample\n\nimport \"os\"\n\nfunc badFS(p string) ([]byte, error) {\n\t_, _ = os." + "Stat(p)\n\treturn os." + "ReadFile(p)\n}\n"
	if err := fileutil.WriteFile(fsViolationFile, []byte(fsSrc), 0o644); err != nil {
		t.Fatalf("write fsViolationFile: %v", err)
	}
	violations := eng.inspectFile("fs_calls.go", nil)
	if len(violations) != 2 {
		t.Fatalf("expected 2 POL-CODE-006 violations for os.Stat and os.ReadFile, got %d: %+v", len(violations), violations)
	}
}
