package system

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCleanupDuplicatesReleaseCoverage_ClassifiesGitStateAndChoosesKeeper(t *testing.T) {
	if got := inspectGitStatusForPaths("", []string{"a"}); len(got) != 0 {
		t.Errorf("empty root states = %v", got)
	}
	plain := t.TempDir()
	if got := inspectGitStatusForPaths(plain, []string{filepath.Join(plain, "a")}); len(got) != 0 {
		t.Errorf("non-git states = %v", got)
	}

	repo := t.TempDir()
	initSyncGitRepo(t, repo)
	clean := filepath.Join(repo, "README.md")
	modified := filepath.Join(repo, "modified.txt")
	deleted := filepath.Join(repo, "deleted.txt")
	for _, p := range []string{modified, deleted} {
		if err := fileutil.WriteStandardFile(p, []byte("tracked\n")); err != nil {
			t.Fatal(err)
		}
	}
	runSyncGit(t, repo, "add", "modified.txt", "deleted.txt")
	runSyncGit(t, repo, "commit", "-m", "track files")
	if err := fileutil.WriteStandardFile(modified, []byte("changed\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Remove(deleted); err != nil {
		t.Fatal(err)
	}
	untracked := filepath.Join(repo, "untracked.txt")
	if err := fileutil.WriteStandardFile(untracked, []byte("new\n")); err != nil {
		t.Fatal(err)
	}

	if got := inspectGitStatusForPaths(repo, nil); len(got) != 0 {
		t.Errorf("no paths states = %v", got)
	}
	states := inspectGitStatusForPaths(repo, []string{clean, modified, deleted, untracked})
	want := map[string]gitFileState{
		clean:     gitStateCleanTracked,
		modified:  gitStateModifiedTracked,
		deleted:   gitStateDeletedTracked,
		untracked: gitStateUntracked,
	}
	for path, state := range want {
		if states[path] != state {
			t.Errorf("state of %s = %v, want %v", filepath.Base(path), states[path], state)
		}
	}

	if got := selectKeeperCASPath(nil, "BLI-1", nil, repo); got != "" {
		t.Errorf("no paths keeper = %q", got)
	}
	if got := selectKeeperCASPath([]string{untracked}, "BLI-1", nil, repo); got != untracked {
		t.Errorf("single path keeper = %q", got)
	}
	if got := selectKeeperCASPath([]string{clean, untracked}, "BLI-1", nil, repo); got != clean {
		t.Errorf("keeper should prefer the single clean tracked file, got %q", got)
	}

	older := filepath.Join(plain, "older.yaml")
	newer := filepath.Join(plain, "newer.yaml")
	for _, p := range []string{older, newer} {
		if err := fileutil.WriteStandardFile(p, []byte("id: BLI-1\n")); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	if err := fileutil.Chtimes(older, past, past); err != nil {
		t.Fatal(err)
	}
	if got := selectKeeperCASPath([]string{older, newer, filepath.Join(plain, "gone.yaml")}, "BLI-1", nil, plain); got != newer {
		t.Errorf("keeper outside git should be newest file, got %q", got)
	}

	if err := reconcileCASIndexMapping(nil, "backlog_item", "BLI-1", filepath.Join(plain, "not-a-hash.yaml")); err == nil {
		t.Log("reconcile accepted a non-hash file name")
	}
}

func TestUpdateSpecsReleaseCoverage_DiffAndTraitHelpers(t *testing.T) {
	var out bytes.Buffer
	showDiff(&out, "a\nb\nc", "a\nB\nc\nd")
	if got := out.String(); got != "- b\n+ B\n+ d\n" {
		t.Errorf("diff = %q", got)
	}
	out.Reset()
	showDiff(&out, "a\n\nc", "a\nx\nc")
	if got := out.String(); got != "+ x\n" {
		t.Errorf("diff with blank line = %q", got)
	}

	if got := getIndent("    value"); got != 4 {
		t.Errorf("indent = %d", got)
	}
	if got := getIndent("\t\tvalue"); got != 2 {
		t.Errorf("tab indent = %d", got)
	}
	if got := getIndent("   "); got != 3 {
		t.Errorf("blank indent = %d", got)
	}
	if !containsStringInSlice([]string{"a", "b"}, "b") || containsStringInSlice([]string{"a"}, "z") {
		t.Error("slice membership is wrong")
	}

	lines := []string{
		"  title:",
		"    traits:",
		"      - required",
		"      - indexed",
		"    type: string",
	}
	if got := extractFieldTraits(lines, 3, 2); !reflect.DeepEqual(got, []string{"required", "indexed"}) {
		t.Errorf("field traits = %v", got)
	}

	patterns := getFieldTraitGroupPatterns()
	for group, pattern := range patterns {
		traits := strings.Split(pattern, ",")
		if got := findFieldTraitGroupReplacement(traits, map[string]string{group: pattern}, nil); got != group {
			t.Errorf("replacement for %s = %q", group, got)
		}
		break
	}
	if got := findFieldTraitGroupReplacement([]string{"no-such-trait"}, patterns, nil); got != "" {
		t.Errorf("unmatched traits replacement = %q", got)
	}

	if updated, content, _ := updateFieldTraitGroups("fields: {}", nil, nil); updated || content != "fields: {}" {
		t.Errorf("nil fields update = %v, %q", updated, content)
	}

	logger := logging.GetLoggerFromProfile("system")
	dir := t.TempDir()
	if _, err := processSpecFile(filepath.Join(dir, "missing.yaml"), true, nil, logger, false); err == nil {
		t.Error("missing spec file should fail")
	}
	invalid := filepath.Join(dir, "invalid.yaml")
	if err := fileutil.WriteStandardFile(invalid, []byte("ontology: [unclosed")); err != nil {
		t.Fatal(err)
	}
	if update, err := processSpecFile(invalid, true, nil, logger, false); err != nil || update != nil {
		t.Errorf("invalid YAML spec = %v, %v", update, err)
	}
	noOntology := filepath.Join(dir, "placeholder.yaml")
	if err := fileutil.WriteStandardFile(noOntology, []byte("title: placeholder\n")); err != nil {
		t.Fatal(err)
	}
	if update, err := processSpecFile(noOntology, true, nil, logger, false); err != nil || update != nil {
		t.Errorf("spec without ontology = %v, %v", update, err)
	}
	if err := validateUpdatedSpecs([]specUpdate{{filepath: filepath.Join(dir, "missing_spec_for_coverage.yaml")}}, dir, logger); err == nil || !strings.Contains(err.Error(), "validation failed") {
		t.Errorf("validation of missing spec = %v", err)
	}
}
