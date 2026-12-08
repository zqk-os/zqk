package opencore

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPayloadCheck_QuestionMarkGlobShortFileAndMissingRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// Short (<4 byte) text file exercises min(4, len(data)) returning len(data).
	if err := fileutil.WriteFile(filepath.Join(root, "ok.txt"), []byte("hi"), paths.FilePerm600); err != nil {
		t.Fatalf("write ok.txt: %v", err)
	}
	// Excluded via '?' glob wildcard exercises pathToRegexp '?' branch.
	if err := fileutil.WriteFile(filepath.Join(root, "skip1.env"), []byte("API_KEY=secret1234567890123456\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write skip1.env: %v", err)
	}

	report, err := PayloadCheck(root, PayloadCheckOptions{
		ExcludedPatterns: []string{"skip?.env"},
		CheckBinaries:    true,
	})
	if err != nil {
		t.Fatalf("PayloadCheck returned error: %v", err)
	}
	if report.TotalViolations != 0 {
		t.Fatalf("expected 0 violations with skip?.env excluded, got %d: %+v", report.TotalViolations, report.Violations)
	}

	// Non-existent root exercises WalkDir error return path in PayloadCheck and RunExportGate.
	missingRoot := filepath.Join(root, "does-not-exist")
	if _, err := PayloadCheck(missingRoot, PayloadCheckOptions{CheckBinaries: true}); err == nil {
		t.Fatal("expected PayloadCheck error for missing root")
	}
	if _, err := RunExportGate(missingRoot, GateOptions{DenyOnBinary: true}); err == nil || !strings.Contains(err.Error(), reasonPayloadCheck) {
		t.Fatalf("expected RunExportGate payload check error for missing root, got %v", err)
	}
}
