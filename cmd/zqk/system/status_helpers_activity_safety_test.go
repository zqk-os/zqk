package system

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	storageaudit "github.com/zqk-os/zqk/pkg/storage/audit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGetRecentActivity_SkipsAppleDoubleSidecars(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	auditDir := storageaudit.MonthlyDir(root, time.Now().UTC())
	if err := fileutil.MkdirAll(auditDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	for _, name := range []string{"01.yaml", "._01.yaml", "02.yaml", "._02.yaml"} {
		if err := fileutil.WriteFile(filepath.Join(auditDir, name), []byte("ok"), paths.FilePerm600); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}

	got := getRecentActivity(root)
	if len(got) != 2 || got[0] != "01.yaml" || got[1] != "02.yaml" {
		t.Fatalf("expected [01.yaml 02.yaml] without AppleDouble sidecars, got %v", got)
	}
}
