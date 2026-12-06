package opencore

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPathToRegexp_EscapesRegexMetacharactersAndSupportsQuestionMark(t *testing.T) {
	if got := pathToRegexp("file?.env"); got != `file.\.env` {
		t.Fatalf("pathToRegexp(file?.env)=%q, want %q", got, `file.\.env`)
	}
	if got := pathToRegexp("notes(1)+v2.txt"); got != `notes\(1\)\+v2\.txt` {
		t.Fatalf("pathToRegexp metachars=%q", got)
	}
}

func TestPayloadCheckAndGate_EdgeCasesAndGlobEscaping(t *testing.T) {
	dir := t.TempDir()

	// File with regex metacharacters in name; must not panic when excluded via glob.
	metaFile := filepath.Join(dir, "secret(1).env")
	if err := fileutil.WriteFile(metaFile, []byte("api_key=ABCDEFGHIJ123456\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write metaFile: %v", err)
	}
	// File whose name would falsely match unescaped "*.env" (has "Xenv", not ".env").
	nonEnvFile := filepath.Join(dir, "leakXenv")
	if err := fileutil.WriteFile(nonEnvFile, []byte("token=XYZ1234567890\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write nonEnvFile: %v", err)
	}
	// 2-byte PE binary ("MZ") exercises min(4, len(data)) returning len(data) < 4.
	shortBin := filepath.Join(dir, "tiny.exe")
	if err := fileutil.WriteFile(shortBin, []byte("MZ"), paths.FilePerm644); err != nil {
		t.Fatalf("write shortBin: %v", err)
	}

	rep, err := PayloadCheck(dir, PayloadCheckOptions{
		ExcludedPatterns: []string{"secret(1).env", "*.env"},
		CheckBinaries:    true,
	})
	if err != nil {
		t.Fatalf("PayloadCheck failed: %v", err)
	}
	// leakXenv must NOT be excluded by "*.env", and tiny.exe must trigger binary-detect.
	var sawLeak, sawBin bool
	for _, v := range rep.Violations {
		if v.Path == "leakXenv" && v.Category == CategorySensitivePattern {
			sawLeak = true
		}
		if v.Path == "tiny.exe" && v.Category == CategoryBinaryDetect {
			sawBin = true
		}
	}
	if !sawLeak || !sawBin {
		t.Fatalf("expected leakXenv sensitive + tiny.exe binary violations, got %#v", rep.Violations)
	}

	// Non-existent root triggers walk error in both PayloadCheck and RunExportGate.
	missingRoot := filepath.Join(dir, "does-not-exist")
	if _, err := PayloadCheck(missingRoot, PayloadCheckOptions{}); err == nil {
		t.Fatalf("expected error for missing root in PayloadCheck")
	}
	if _, err := RunExportGate(missingRoot, GateOptions{}); err == nil || !strings.Contains(err.Error(), reasonPayloadCheck) {
		t.Fatalf("expected payload check error from RunExportGate, got %v", err)
	}

	// Invalid glob in RunExportGate returns invalid exclusion error.
	if _, err := RunExportGate(dir, GateOptions{ExcludedPatterns: []string{"["}}); err == nil || !strings.Contains(err.Error(), errInvalidExclusion) {
		t.Fatalf("expected invalid exclusion error from RunExportGate, got %v", err)
	}
}
