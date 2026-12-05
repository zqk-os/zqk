package quality

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMatrixBackupAndFilterHelpers(t *testing.T) {
	// resolveBackupDest all branches
	var nilOpts *MatrixWriteOpts
	if dest, ok := nilOpts.resolveBackupDest("/tmp/a.csv"); ok || dest != "" {
		t.Fatalf("nil opts expected (\"\", false), got (%q, %v)", dest, ok)
	}
	if dest, ok := (&MatrixWriteOpts{}).resolveBackupDest("/tmp/a.csv"); ok || dest != "" {
		t.Fatalf("empty opts expected (\"\", false), got (%q, %v)", dest, ok)
	}
	if dest, ok := (&MatrixWriteOpts{Backup: true}).resolveBackupDest("/tmp/a.csv"); !ok || dest != "/tmp/a.csv.bak" {
		t.Fatalf("Backup=true expected /tmp/a.csv.bak, got (%q, %v)", dest, ok)
	}
	if dest, ok := (&MatrixWriteOpts{BackupPath: " /tmp/custom.bak "}).resolveBackupDest("/tmp/a.csv"); !ok || dest != "/tmp/custom.bak" {
		t.Fatalf("BackupPath expected /tmp/custom.bak, got (%q, %v)", dest, ok)
	}

	// copyFileForBackup errors & success
	tmpDir := t.TempDir()
	csvPath := filepath.Join(tmpDir, "matrix.csv")
	if err := copyFileForBackup(csvPath, csvPath); err == nil {
		t.Fatal("expected error when src == dst")
	}
	if err := copyFileForBackup(csvPath, csvPath+".bak"); err == nil {
		t.Fatal("expected error for missing src file")
	}
	if err := fileutil.WriteFile(csvPath, []byte("col1,col2\na,b\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	written, err := maybeBackupCSV(csvPath, &MatrixWriteOpts{Backup: true})
	if err != nil || written != csvPath+".bak" {
		t.Fatalf("maybeBackupCSV failed: written=%q err=%v", written, err)
	}
	if _, err := maybeBackupCSV(csvPath, &MatrixWriteOpts{BackupPath: csvPath}); err == nil {
		t.Fatal("expected maybeBackupCSV error when backup path equals csvPath")
	}

	// normalizePathMatch & rowMatchesFilters
	if got := normalizePathMatch("   "); got != "" {
		t.Fatalf("expected empty normalizePathMatch, got %q", got)
	}
	if got := normalizePathMatch("./pkg//quality/a.go"); got != "pkg/quality/a.go" {
		t.Fatalf("unexpected normalizePathMatch: %q", got)
	}

	colIdx := map[string]int{"file_path": 0, "status": 1}
	rec := []string{"./pkg/a.go", "done"}
	if rowMatchesFilters(rec, colIdx, map[string]string{"nonexistent": "x"}) {
		t.Fatal("expected false for unknown filter column")
	}
	if rowMatchesFilters(rec, colIdx, map[string]string{"file_path": "pkg/other.go"}) {
		t.Fatal("expected false for mismatched file_path")
	}
	if !rowMatchesFilters(rec, colIdx, map[string]string{"file_path": "pkg/a.go", "status": "done"}) {
		t.Fatal("expected true for matching file_path and status")
	}
	if rowMatchesFilters(rec, colIdx, map[string]string{"status": "pending"}) {
		t.Fatal("expected false for mismatched status")
	}
}

func TestFormatMatrixGetResultCSV_And_QueryMatrixCSVErrors(t *testing.T) {
	if _, err := FormatMatrixGetResultCSV(nil); err == nil {
		t.Fatal("expected error for nil MatrixGetResult")
	}

	out, err := FormatMatrixGetResultCSV(&MatrixGetResult{
		Header:   []string{"id", "status"},
		Rows:     []map[string]string{{"id": "1", "status": "ok"}},
		RowCount: 1,
	})
	if err != nil {
		t.Fatalf("FormatMatrixGetResultCSV failed: %v", err)
	}
	if !strings.Contains(string(out), "id,status\n1,ok\n") {
		t.Fatalf("unexpected CSV output: %q", string(out))
	}

	// Missing CSV file
	tmpDir := t.TempDir()
	if _, err := QueryMatrixCSV(filepath.Join(tmpDir, "missing.csv"), "", "m", nil, "", false, "", "", 0, nil); err == nil {
		t.Fatal("expected error for missing CSV")
	}

	// CSV without file_path column exercises goOnly, glob, and cvsID error guards
	noPathCSV := filepath.Join(tmpDir, "nopath.csv")
	if err := fileutil.WriteFile(noPathCSV, []byte("id,status\n1,done\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := QueryMatrixCSV(noPathCSV, "", "m", nil, "", true, "", "", 0, nil); err == nil {
		t.Fatal("expected error for --go-only without file_path column")
	}
	if _, err := QueryMatrixCSV(noPathCSV, "", "m", nil, "*.go", false, "", "", 0, nil); err == nil {
		t.Fatal("expected error for --glob without file_path column")
	}
	if _, err := QueryMatrixCSV(noPathCSV, "", "m", nil, "", false, "CVS-1", "", 0, nil); err == nil {
		t.Fatal("expected error for --cvs-id without sessionRefCol")
	}
	if _, err := QueryMatrixCSV(noPathCSV, "", "m", nil, "", false, "CVS-1", "missing_col", 0, nil); err == nil {
		t.Fatal("expected error for --cvs-id with nonexistent sessionRefCol")
	}
}

func TestSentinelPipeline_ValidationErrors(t *testing.T) {
	if _, err := toSentinelPayload("not-a-sentinel-payload"); err == nil {
		t.Fatal("expected type assertion error from toSentinelPayload")
	}

	p := BuildSentinelPipeline(nil, nil)
	if _, err := p.Run(&pipeline.Context{}, "bad-payload"); err == nil {
		t.Fatal("expected pipeline failure for wrong payload type")
	}
	if _, err := p.Run(&pipeline.Context{}, &SentinelPayload{}); err == nil || !strings.Contains(err.Error(), "video URL is empty") {
		t.Fatalf("expected empty video URL error, got %v", err)
	}
}
