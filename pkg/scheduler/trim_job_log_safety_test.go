package scheduler

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestTrimJobLogFileIfNeeded_LargeLinesAndAtomic0600(t *testing.T) {
	t.Parallel()

	logPath := filepath.Join(t.TempDir(), "events.jsonl")
	line1 := `{"id":"1","msg":"` + strings.Repeat("a", 80*1024) + `"}`
	line2 := `{"id":"2","msg":"` + strings.Repeat("b", 80*1024) + `"}`
	line3 := `{"id":"3","msg":"` + strings.Repeat("c", 80*1024) + `"}`

	initial := strings.Join([]string{line1, line2, line3}, "\n") + "\n"
	if err := fileutil.WriteStandardFile(logPath, []byte(initial)); err != nil {
		t.Fatalf("write initial log: %v", err)
	}

	trimJobLogFileIfNeeded(logPath, 2)

	got, err := fileutil.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read trimmed log: %v", err)
	}
	want := line2 + "\n" + line3 + "\n"
	if string(got) != want {
		t.Fatalf("trimmed content mismatch: got len %d, want len %d", len(got), len(want))
	}

	info, err := fileutil.Stat(logPath)
	if err != nil {
		t.Fatalf("stat trimmed log: %v", err)
	}
	if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
		t.Fatalf("expected 0600 perms after atomic trim, got %o", perm)
	}
}
