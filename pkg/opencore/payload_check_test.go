package opencore

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runPayloadCheckWithFile(t *testing.T, name string, content []byte, opts PayloadCheckOptions) *PayloadReport {
	t.Helper()
	tmpDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(tmpDir, name), content, paths.FilePerm600); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	report, err := PayloadCheck(tmpDir, opts)
	if err != nil {
		t.Fatalf("PayloadCheck returned error: %v", err)
	}
	return report
}

func TestPayloadCheck_DetectsSensitivePatterns(t *testing.T) {
	sensitiveContent := []byte("api_key = \"sk-1234567890abcdef\"\npassword = \"secret123\"")
	report := runPayloadCheckWithFile(t, "config.env", sensitiveContent, PayloadCheckOptions{})
	if len(report.Violations) == 0 {
		t.Fatal("expected at least one violation for sensitive patterns, got none")
	}
}

func TestPayloadCheck_AllowsSafeContent(t *testing.T) {
	safeContent := []byte("name = \"MyProject\"\nversion = \"1.0.0\"\ndescription = \"A safe open-core project\"")
	report := runPayloadCheckWithFile(t, "README.md", safeContent, PayloadCheckOptions{})
	if len(report.Violations) > 0 {
		t.Errorf("expected no violations for safe content, got: %+v", report.Violations)
	}
}

func TestPayloadCheck_IgnoresExcludedFiles(t *testing.T) {
	sensitiveContent := []byte("api_key = \"sk-1234567890abcdef\"")
	report := runPayloadCheckWithFile(t, ".env", sensitiveContent, PayloadCheckOptions{
		ExcludedPatterns: []string{"*.env"},
	})
	for _, v := range report.Violations {
		if filepath.Base(v.Path) == ".env" {
			t.Errorf("expected .env to be excluded, but found violation in %s", v.Path)
		}
	}
}

func TestPayloadCheck_RejectsBinaryInRelease(t *testing.T) {
	// Write a file with binary content (null bytes)
	binaryContent := []byte{0x7f, 0x45, 0x4c, 0x46, 0x02, 0x01, 0x01, 0x00, 0x00}
	report := runPayloadCheckWithFile(t, "libfoo.so", binaryContent, PayloadCheckOptions{
		CheckBinaries: true,
	})

	foundBinaryViolation := false
	for _, v := range report.Violations {
		if v.Category == "binary-detect" {
			foundBinaryViolation = true
			break
		}
	}
	if !foundBinaryViolation {
		t.Error("expected binary-detect violation for .so file")
	}
}

func TestPayloadCheck_SummaryReturnsTotalCounts(t *testing.T) {
	sensitiveContent := []byte("api_key = \"sk-1234567890abcdef\"")
	report := runPayloadCheckWithFile(t, "config.env", sensitiveContent, PayloadCheckOptions{})
	if report.TotalViolations != 1 {
		t.Errorf("expected total violations = 1, got %d", report.TotalViolations)
	}
}

func TestPayloadCheck_EmptyDirReturnsCleanReport(t *testing.T) {
	tmpDir := t.TempDir()

	report, err := PayloadCheck(tmpDir, PayloadCheckOptions{})
	if err != nil {
		t.Fatalf("PayloadCheck returned error: %v", err)
	}

	if report.TotalViolations != 0 {
		t.Errorf("expected 0 violations for empty dir, got %d", report.TotalViolations)
	}
}
