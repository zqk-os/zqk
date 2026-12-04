package ambient

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAmbientDaemon_ForeignLockNotRunningAndNeverSignaled(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// Write a live PID (os.Getpid()) into both ambient.lock (with foreign project_root)
	// and ambient/daemon.pid to simulate a copied project directory.
	lockPath := singleton.LockFilePath(tmpDir, "ambient")
	if err := fileutil.EnsureDir(filepath.Dir(lockPath)); err != nil {
		t.Fatalf("EnsureDir lock dir failed: %v", err)
	}
	foreignLock := fmt.Sprintf("pid: %d\ndaemon: ambient\nproject_root: /some/other/project\n", os.Getpid())
	if err := fileutil.WriteFile(lockPath, []byte(foreignLock), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile lock failed: %v", err)
	}

	pidPath := ambientPIDFilePath(tmpDir)
	if err := fileutil.EnsureDir(filepath.Dir(pidPath)); err != nil {
		t.Fatalf("EnsureDir pid dir failed: %v", err)
	}
	if err := fileutil.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile pid failed: %v", err)
	}

	// Status MUST report not running.
	if pid, running := readAmbientPID(tmpDir); running || pid != 0 {
		t.Fatalf("expected foreign ambient lock to report not running, got running=%v pid=%d", running, pid)
	}
	if pids := findRunningAmbientPIDs(tmpDir); len(pids) != 0 {
		t.Fatalf("expected no running ambient PIDs for foreign lock, got %v", pids)
	}

	// Stop MUST NOT signal os.Getpid() and should safely clean up the foreign lock file.
	var out bytes.Buffer
	if err := StopDaemonWithOutput(tmpDir, &out); err != nil {
		t.Fatalf("StopDaemonWithOutput failed: %v", err)
	}
	if !strings.Contains(out.String(), "not running") {
		t.Fatalf("expected 'not running' output, got %q", out.String())
	}
	if _, err := fileutil.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("expected foreign ambient lock to be cleaned up on stop, stat err=%v", err)
	}
}
