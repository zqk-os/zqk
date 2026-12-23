package whatsnext

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvaluateLLMSpendWindow_ClampsNegativeAndSkipsSymlink(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-10 * time.Minute).Format(time.RFC3339)

	ledgerPath := paths.LLMUsageLedgerPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(ledgerPath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	content := `{"timestamp":"` + ts + `","model":"m1","total_tokens":-50,"cost_usd":-12.5}
{"timestamp":"` + ts + `","model":"m1","prompt_tokens":100,"completion_tokens":-20,"cost_usd":0.25}
`
	if err := fileutil.WriteFile(ledgerPath, []byte(content), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	summary := EvaluateLLMSpendWindow(root, 24*time.Hour, now)
	if summary == nil {
		t.Fatal("expected non-nil spend summary")
	}
	if summary.TotalTokens != 100 {
		t.Fatalf("expected negative tokens clamped to 0 (total 100), got %d", summary.TotalTokens)
	}
	if summary.TotalCostUSD != 0.25 {
		t.Fatalf("expected negative cost ignored (total 0.25), got %v", summary.TotalCostUSD)
	}

	// Symlink ledger must be ignored.
	symRoot := t.TempDir()
	symPath := paths.LLMUsageLedgerPath(symRoot)
	if err := fileutil.MkdirAll(filepath.Dir(symPath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	if err := os.Symlink(ledgerPath, symPath); err != nil {
		t.Fatalf("symlink creation failed: %v", err)
	}
	if got := EvaluateLLMSpendWindow(symRoot, 24*time.Hour, now); got != nil {
		t.Fatalf("expected symlink ledger to be ignored, got %+v", got)
	}
}

func TestLoadExternalIssuesSnapshot_SkipsSymlink(t *testing.T) {
	t.Parallel()

	outside := filepath.Join(t.TempDir(), "issues.json")
	if err := fileutil.WriteFile(outside, []byte(`{"open_count":99}`), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	cachePath := filepath.Join(root, paths.ProjectDataDir, ExternalIssuesLatestRelativePath)
	if err := fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	if err := os.Symlink(outside, cachePath); err != nil {
		t.Fatalf("symlink creation failed: %v", err)
	}
	if got := LoadExternalIssuesSnapshot(root); got != nil {
		t.Fatalf("expected symlinked external issues cache to be ignored, got %+v", got)
	}
}
