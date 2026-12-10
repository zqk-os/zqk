package system

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestResetTriggerQueueClearsResolvedProjectRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)

	triggersDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerSubdir, "triggers")
	if err := fileutil.MkdirAll(triggersDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir triggersDir: %v", err)
	}
	triggerFile := filepath.Join(triggersDir, "pending.json")
	if err := fileutil.WriteFile(triggerFile, []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write trigger: %v", err)
	}

	cmd := NewResetTriggerQueueCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("reset-trigger-queue failed: %v", err)
	}
	if _, err := fileutil.Stat(triggersDir); !fileutil.IsNotExist(err) {
		t.Fatalf("expected triggersDir to be removed, stat err=%v", err)
	}
}
