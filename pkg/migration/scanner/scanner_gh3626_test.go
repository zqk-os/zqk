package scanner

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// An agent_task whose sorted description block ends at byte 4088 put "id: ATK-"
// exactly at the 4096-byte inspect window, and the object-id cache recorded "ATK-".
func TestGH3626_ScanCASAgentTask_IDAtInspectWindowEdge(t *testing.T) {
	t.Parallel()
	const wantID = "ATK-1798389906206474000-5d5777ca"
	const idOffset = 4088
	header := "description: |\n"
	pad := idOffset - len(header) - len("    \n")
	content := header + "    " + strings.Repeat("x", pad) + "\n" +
		"id: " + wantID + "\nkind: agent_task\nstatus: implemented\n"
	if got := strings.Index(content, "\nid: ") + 1; got != idOffset {
		t.Fatalf("fixture id offset = %d, want %d", got, idOffset)
	}

	root := t.TempDir()
	casFile := filepath.Join(root, "agent_tasks", strings.Repeat("c4", 32)+".yaml")
	if err := fileutil.MkdirAll(filepath.Dir(casFile), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(casFile, []byte(content), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	files, err := NewYAMLScanner(root).Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("Scan returned %d files, want 1", len(files))
	}
	if files[0].ObjectID != wantID || files[0].Kind != objects.KindAgentTask {
		t.Fatalf("scanned id=%q kind=%q, want %q %q", files[0].ObjectID, files[0].Kind, wantID, objects.KindAgentTask)
	}
}
