package closureevidence_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/closureevidence"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateEvidence_RejectsOutsidePathSymlinkAndDirectory(t *testing.T) {
	root := setupTestRepoWithHealth(t)
	outsideDir := t.TempDir()
	outsideLog := filepath.Join(outsideDir, "outside.log")
	if err := fileutil.WriteFile(outsideLog, []byte("PASS\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	appendHealthRecord(t, root, closureevidence.HealthRecord{
		BundleCommandFingerprint: "fp-sec-1",
		JobID:                    "SCH-sec-1",
		TestOutcome:              "pass",
		TestsFailed:              0,
	})

	// 1. Absolute path outside repoRoot must fail
	if err := closureevidence.ValidateEvidence(root, closureevidence.Evidence{
		JobID:       "SCH-sec-1",
		LogPath:     outsideLog,
		Fingerprint: "fp-sec-1",
	}); err == nil || !strings.Contains(err.Error(), "escapes repository root") {
		t.Fatalf("expected escapes repository root error for outside path, got: %v", err)
	}

	// 2. Symlink inside repoRoot pointing outside repoRoot must fail
	linkPath := filepath.Join(root, "escape.log")
	if err := fileutil.Symlink(outsideLog, linkPath); err != nil {
		t.Fatal(err)
	}
	if err := closureevidence.ValidateEvidence(root, closureevidence.Evidence{
		JobID:       "SCH-sec-1",
		LogPath:     "escape.log",
		Fingerprint: "fp-sec-1",
	}); err == nil || !strings.Contains(err.Error(), "escapes repository root") {
		t.Fatalf("expected escapes repository root error for symlink escape, got: %v", err)
	}

	// 3. Directory path must fail (even though stat.Size() > 0)
	if err := closureevidence.ValidateEvidence(root, closureevidence.Evidence{
		JobID:       "SCH-sec-1",
		LogPath:     ".",
		Fingerprint: "fp-sec-1",
	}); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("expected directory rejection error, got: %v", err)
	}
}
