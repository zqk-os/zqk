package vet

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckSecurityGuards_PythonOverlyPermissiveChmod(t *testing.T) {
	root := t.TempDir()
	scriptDir := filepath.Join(root, "scripts")
	if err := fileutil.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	badPy := "import os\nos.chmod('/tmp/foo', 0o644)\nos.chmod('/tmp/bar', 0o755)\n"
	if err := fileutil.WriteFile(filepath.Join(scriptDir, "bad.py"), []byte(badPy), 0o600); err != nil {
		t.Fatalf("write bad.py: %v", err)
	}
	goodPy := "import os\nos.chmod('/tmp/foo', 0o600)\nos.chmod('/tmp/bar', 0o700)\n"
	if err := fileutil.WriteFile(filepath.Join(scriptDir, "good.py"), []byte(goodPy), 0o600); err != nil {
		t.Fatalf("write good.py: %v", err)
	}

	findings, err := CheckSecurityGuards(root, DefaultConfig())
	if err != nil {
		t.Fatalf("CheckSecurityGuards: %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("expected 2 findings for bad.py, got %d: %+v", len(findings), findings)
	}
	for _, f := range findings {
		if f.CheckID != "security/overly_permissive_chmod_py" || f.Severity != SeverityError {
			t.Errorf("unexpected finding: %+v", f)
		}
	}
}

func TestCheckSecurityGuards_GoWeakHashAndWorldWritableChmod(t *testing.T) {
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg", "sample")
	if err := fileutil.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	badGo := `package sample

import (
	"crypto/md5"
	"os"
)

func f() {
	_ = md5.New()
	_ = os.Chmod("/tmp/x", 0o777)
}
`
	if err := fileutil.WriteFile(filepath.Join(pkgDir, "bad.go"), []byte(badGo), 0o600); err != nil {
		t.Fatalf("write bad.go: %v", err)
	}

	findings, err := CheckSecurityGuards(root, DefaultConfig())
	if err != nil {
		t.Fatalf("CheckSecurityGuards: %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("expected 2 Go security findings, got %d: %+v", len(findings), findings)
	}
}
