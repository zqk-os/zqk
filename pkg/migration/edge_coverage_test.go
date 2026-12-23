package migration

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGetObjectTypeAbbreviationAndMinEdges(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"xy_item", "XY"},
		{"foobar_item", "FOO"},
		{"cpu_usage_metric", "CPU"},
		{"short_thing", "SHO"},
		{"verylongprefix_thing", "VER"},
		{"ab_metric", "AB"},
	}
	for _, tc := range cases {
		if got := getObjectTypeAbbreviation(tc.input); got != tc.want {
			t.Errorf("getObjectTypeAbbreviation(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
	if min(2, 5) != 2 || min(5, 2) != 2 {
		t.Fatalf("unexpected min results")
	}
}

func TestHistoryAndUUIDPrefixEdgePaths(t *testing.T) {
	// RecordSuccess empty guards
	if err := RecordSuccess("", "MIG-1"); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}
	if err := RecordSuccess(t.TempDir(), ""); err == nil {
		t.Fatal("expected error for empty migrationID")
	}

	// LoadHistory when history path is a directory (read error)
	rootDirErr := t.TempDir()
	histDir := historyFilePath(rootDirErr)
	if err := fileutil.MkdirAll(histDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir history path as dir: %v", err)
	}
	if _, err := LoadHistory(rootDirErr); err == nil {
		t.Fatal("expected LoadHistory error when history file is a directory")
	}
	if _, err := HasRun(rootDirErr, "MIG-1"); err == nil {
		t.Fatal("expected HasRun error when LoadHistory fails")
	}
	if err := RecordSuccess(rootDirErr, "MIG-1"); err == nil {
		t.Fatal("expected RecordSuccess error when LoadHistory fails")
	}

	// LoadHistory with invalid JSON
	rootBadJSON := t.TempDir()
	stateDir := filepath.Join(rootBadJSON, paths.ProjectDataDir, paths.StateDir)
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	if err := fileutil.WriteFile(historyFilePath(rootBadJSON), []byte("{invalid"), paths.FilePerm644); err != nil {
		t.Fatalf("write invalid json: %v", err)
	}
	if _, err := LoadHistory(rootBadJSON); err == nil {
		t.Fatal("expected JSON parse error")
	}

	// RecordSuccess when .zqk/state is blocked by a regular file
	rootBlocked := t.TempDir()
	zqkDir := filepath.Join(rootBlocked, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDir, paths.StateDir), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocking state file: %v", err)
	}
	if err := RecordSuccess(rootBlocked, "MIG-1"); err == nil {
		t.Fatal("expected RecordSuccess error when state dir is a file")
	}

	// extractPrefixFromID fallback branches
	h := &uuidMigrationHelper{}
	if pref, err := h.extractPrefixFromID("foo-bar-123"); err != nil || pref != "foo-bar" {
		t.Fatalf("expected fallback prefix foo-bar, got %q err=%v", pref, err)
	}
	if _, err := h.extractPrefixFromID("NO_DASH"); err == nil {
		t.Fatal("expected error for ID without dash")
	}
	if _, err := h.extractPrefixFromID("foo-abc"); err == nil {
		t.Fatal("expected error for non-numeric suffix")
	}
	if isAllDigits("") || isAllDigits("12a") || !isAllDigits("12345") {
		t.Fatal("unexpected isAllDigits behavior")
	}
}

func TestMigrationEventTrackerDrainAllAndCount(t *testing.T) {
	tr := newMigrationEventTracker()
	if tr.count("") != 0 {
		t.Fatal("expected 0 count for empty root")
	}
	root := t.TempDir()
	tr.add(root)
	if tr.count(root) != 1 {
		t.Fatalf("expected count 1, got %d", tr.count(root))
	}

	started := make(chan struct{})
	goroutinelabels.NewGoroutine("migration", "tracker-test-done").StartSimple(func() {
		<-started
		runtime.Gosched()
		tr.done(root)
	})
	close(started)
	tr.drainAll()
	if tr.count(root) != 0 {
		t.Fatalf("expected count 0 after drainAll, got %d", tr.count(root))
	}
}
