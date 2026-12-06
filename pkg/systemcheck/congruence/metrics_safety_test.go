package congruence

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPruneObjectVolumeChunks_LargeRetentionOverflowAndSymlinkSkip(t *testing.T) {
	dir := t.TempDir()
	chunkPath := filepath.Join(dir, "recent.chunk")
	if err := fileutil.WriteFile(chunkPath, []byte("ok"), paths.FilePerm600); err != nil {
		t.Fatalf("write chunk: %v", err)
	}

	// Huge retentionDays (exceeds time.Duration int64 max of ~106751 days) must NOT overflow into future cutoff.
	PruneObjectVolumeChunks(dir, 200000, nil)
	if _, err := fileutil.Stat(chunkPath); err != nil {
		t.Fatalf("expected recent.chunk to survive huge retentionDays without int64 overflow: %v", err)
	}

	// Symlink pointing to an old file must be skipped by PruneObjectVolumeChunks.
	outside := filepath.Join(t.TempDir(), "outside.chunk")
	if err := fileutil.WriteFile(outside, []byte("ext"), paths.FilePerm600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	oldTime := time.Now().UTC().AddDate(0, 0, -30)
	if err := os.Chtimes(outside, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes outside: %v", err)
	}
	linkPath := filepath.Join(dir, "link.chunk")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	PruneObjectVolumeChunks(dir, 7, nil)
	if _, err := os.Lstat(linkPath); err != nil {
		t.Fatalf("expected symlink link.chunk to be skipped: %v", err)
	}
}
