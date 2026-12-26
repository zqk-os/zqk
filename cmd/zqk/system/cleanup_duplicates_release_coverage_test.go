package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCleanupDuplicatesHelpers_IdentifyFilesAndObjectIDs(t *testing.T) {
	dir := t.TempDir()
	if got := buildHashFilePath(dir, "abc", ""); got != filepath.Join(dir, "abc.yaml") {
		t.Errorf("unbucketed path = %q", got)
	}
	if got := buildHashFilePath(dir, "abc", "b1"); got != filepath.Join(dir, "b1", "abc.yaml") {
		t.Errorf("bucketed path = %q", got)
	}

	hashName := strings.Repeat("a", 64) + ".yaml"
	for name, want := range map[string]bool{
		"BLI-001.yaml": true,
		"BLI-002.yml":  true,
		"notes.txt":    false,
		".hidden.yaml": false,
		hashName:       false,
	} {
		if got := isTraditionalYAMLFile(name, false); got != want {
			t.Errorf("isTraditionalYAMLFile(%q) = %v, want %v", name, got, want)
		}
	}
	if isTraditionalYAMLFile("BLI-001.yaml", true) {
		t.Error("directory should not be a traditional YAML file")
	}

	withID := filepath.Join(dir, strings.Repeat("b", 64)+".yaml")
	writeHelperFixture(t, withID, "kind: backlog_item\nid: \"BLI-DUP-001\"\ntitle: Duplicate\n")
	if id, err := extractObjectIDFromYAMLHead(withID, 4096); err != nil || id != "BLI-DUP-001" {
		t.Errorf("head ID = %q, %v", id, err)
	}
	if id, err := extractObjectIDFromYAMLHead(withID, 5); err != nil || id != "" {
		t.Errorf("truncated head ID = %q, %v", id, err)
	}
	if _, err := extractObjectIDFromYAMLHead(filepath.Join(dir, "missing.yaml"), 4096); err == nil {
		t.Error("missing file should fail")
	}

	late := filepath.Join(dir, strings.Repeat("c", 64)+".yaml")
	writeHelperFixture(t, late, strings.Repeat("# padding comment line\n", 400)+"id: BLI-DUP-LATE\n")
	logger := logging.GetLoggerFromProfile("system")
	if id, err := objectIDFromHashFile(late, true, logger); err != nil || id != "BLI-DUP-LATE" {
		t.Errorf("late ID = %q, %v", id, err)
	}
	invalid := filepath.Join(dir, strings.Repeat("d", 64)+".yaml")
	writeHelperFixture(t, invalid, "title: [unterminated\n")
	if _, err := objectIDFromHashFile(invalid, true, logger); err == nil {
		t.Error("invalid hash file should fail")
	}

	dupA := filepath.Join(dir, "bucket", strings.Repeat("e", 64)+".yaml")
	writeHelperFixture(t, dupA, "id: BLI-DUP-001\nkind: backlog_item\n")
	noID := filepath.Join(dir, strings.Repeat("f", 64)+".yaml")
	writeHelperFixture(t, noID, "kind: backlog_item\n")
	writeHelperFixture(t, filepath.Join(dir, "BLI-TRADITIONAL.yaml"), "id: BLI-TRADITIONAL\n")

	primary, duplicates := scanHashFiles(dir, true, logger)
	if primary["BLI-DUP-LATE"] != late {
		t.Errorf("primary late file = %q, want %q", primary["BLI-DUP-LATE"], late)
	}
	if len(duplicates["BLI-DUP-001"]) != 2 {
		t.Errorf("duplicates for BLI-DUP-001 = %v", duplicates["BLI-DUP-001"])
	}
	if _, ok := primary["BLI-TRADITIONAL"]; ok {
		t.Error("traditional YAML file should not be scanned as a hash file")
	}
}

func TestCleanupDuplicatesHelpers_QuarantineOrDeleteDuplicates(t *testing.T) {
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile("system")
	file := filepath.Join(root, strings.Repeat("1", 64)+".yaml")
	writeHelperFixture(t, file, "id: BLI-DUP-010\n")

	dry := &CleanupDuplicatesContext{ProjectRoot: root, DryRun: true, Logger: logger, DeleteHashDuplicates: true}
	if done, err := quarantineOrDeleteDuplicateHashFile(dry, "backlog_item", "BLI-DUP-010", file); err != nil || !done {
		t.Errorf("dry-run delete = %v, %v", done, err)
	}
	dry.DeleteHashDuplicates = false
	if done, err := quarantineOrDeleteDuplicateHashFile(dry, "backlog_item", "BLI-DUP-010", file); err != nil || !done {
		t.Errorf("dry-run quarantine = %v, %v", done, err)
	}
	if _, err := fileutil.Stat(file); err != nil {
		t.Errorf("dry run removed file: %v", err)
	}

	del := &CleanupDuplicatesContext{ProjectRoot: root, Logger: logger, DeleteHashDuplicatesForKinds: map[string]bool{"backlog_item": true}}
	if done, err := quarantineOrDeleteDuplicateHashFile(del, "backlog_item", "BLI-DUP-010", file); err != nil || !done {
		t.Errorf("delete = %v, %v", done, err)
	}
	if _, err := fileutil.Stat(file); err == nil {
		t.Error("duplicate file was not deleted")
	}
	if done, err := quarantineOrDeleteDuplicateHashFile(del, "backlog_item", "BLI-DUP-010", file); err != nil || !done {
		t.Errorf("deleting missing file = %v, %v", done, err)
	}

	quarantineFile := filepath.Join(root, strings.Repeat("2", 64)+".yaml")
	writeHelperFixture(t, quarantineFile, "id: BLI-DUP-011\n")
	qDir := filepath.Join(root, "quarantine")
	q := &CleanupDuplicatesContext{ProjectRoot: root, Logger: logger, QuarantineDir: qDir}
	if done, err := quarantineOrDeleteDuplicateHashFile(q, "backlog_item", "BLI-DUP-011", quarantineFile); err != nil || !done {
		t.Errorf("quarantine = %v, %v", done, err)
	}
	if _, err := fileutil.Stat(quarantineFile); err == nil {
		t.Error("quarantined file remains at its original path")
	}
}
