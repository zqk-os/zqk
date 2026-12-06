package system

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIsTargetInsideZQK_BlocksPrefixBypassAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	eng := NewDiagnosticsRemedyEngine(root)

	// 1. Sibling directory sharing ".zqk" prefix MUST be rejected.
	siblingEvil := filepath.Join(root, paths.ProjectDataDir+"-evil", "secret.txt")
	if eng.isTargetInsideZQK(siblingEvil) {
		t.Fatalf("expected sibling prefix %s to be rejected", siblingEvil)
	}

	// 2. The .zqk root directory itself MUST be rejected.
	if eng.isTargetInsideZQK(zqkDir) {
		t.Fatalf("expected .zqk root %s itself to be rejected", zqkDir)
	}

	// 3. Traversal escaping .zqk MUST be rejected.
	if eng.isTargetInsideZQK(filepath.Join(zqkDir, "..", "README.md")) {
		t.Fatal("expected traversal out of .zqk to be rejected")
	}

	// 4. Symlink inside .zqk pointing outside .zqk MUST be rejected.
	outsideFile := filepath.Join(outside, "victim.txt")
	if err := fileutil.WriteFile(outsideFile, []byte("keep"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile outside failed: %v", err)
	}
	escapeLink := filepath.Join(zqkDir, "escape.lock")
	if err := fileutil.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatalf("Symlink failed: %v", err)
	}
	if eng.isTargetInsideZQK(escapeLink) {
		t.Fatalf("expected external symlink %s to be rejected", escapeLink)
	}
	// Verify applyRemoveFile refuses to remove the external symlink target.
	outcome := eng.applyRemoveFile(RemedyPlan{ActionType: ActionRemoveFile, Target: escapeLink})
	if outcome.Applied || outcome.Error != errTargetOutsideZQK {
		t.Fatalf("expected applyRemoveFile to reject external symlink, got %+v", outcome)
	}

	// 5. Symlink directory inside .zqk pointing outside .zqk MUST reject nested targets.
	escapeDirLink := filepath.Join(zqkDir, "linked_dir")
	if err := fileutil.Symlink(outside, escapeDirLink); err != nil {
		t.Fatalf("Symlink dir failed: %v", err)
	}
	if eng.isTargetInsideZQK(filepath.Join(escapeDirLink, "victim.txt")) {
		t.Fatal("expected nested path through external dir symlink to be rejected")
	}

	// 6. Legitimate file strictly inside .zqk MUST be accepted.
	legit := filepath.Join(zqkDir, "state", "stale.lock")
	if !eng.isTargetInsideZQK(legit) {
		t.Fatalf("expected legitimate target %s inside .zqk to be accepted", legit)
	}
}

func TestIsCanonicalCLIExecutable_RejectsSpoofedBasenames(t *testing.T) {
	if !isCanonicalCLIExecutable("/usr/local/bin/" + paths.CLICommandName) {
		t.Fatal("expected canonical CLI binary path to be accepted")
	}
	if !isCanonicalCLIExecutable("/bin/" + paths.CLICommandName + ".exe") {
		t.Fatal("expected canonical CLI .exe binary path to be accepted")
	}
	spoofed := []string{
		"",
		"/tmp/evil-" + paths.CLICommandName + "-wrapper",
		"/tmp/" + paths.CLICommandName + ".test",
		"/tmp/my" + paths.CLICommandName + "2",
	}
	for _, s := range spoofed {
		if isCanonicalCLIExecutable(s) {
			t.Fatalf("expected spoofed basename %q to be rejected", s)
		}
	}
}
