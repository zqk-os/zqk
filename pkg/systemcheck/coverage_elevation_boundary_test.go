package systemcheck

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runGitInDir(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := execwrap.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
}

func initTempSystemcheckGitRepo(t *testing.T) string {
	t.Helper()
	repoDir := t.TempDir()
	runGitInDir(t, repoDir, "init")
	runGitInDir(t, repoDir, "config", "user.email", "boundary@zqk.dev")
	runGitInDir(t, repoDir, "config", "user.name", "Boundary Tester")

	readmePath := filepath.Join(repoDir, "README.md")
	require.NoError(t, fileutil.WriteFile(readmePath, []byte("# Boundary Repo\n"), paths.FilePerm644))
	runGitInDir(t, repoDir, "add", "README.md")
	runGitInDir(t, repoDir, "commit", "-m", "initial commit")
	return repoDir
}

func writeHashedProcessYAML(t *testing.T, repoDir, kindDir string, content []byte) (string, string) {
	t.Helper()
	dir := filepath.Join(repoDir, paths.ProcessDir, kindDir)
	require.NoError(t, fileutil.EnsureDir(dir))
	hash := storage.CalculateSHA256Hash(content)
	relPath := filepath.ToSlash(filepath.Join(paths.ProcessDir, kindDir, hash+".yaml"))
	fullPath := filepath.Join(repoDir, relPath)
	require.NoError(t, fileutil.WriteFile(fullPath, content, paths.FilePerm644))
	return relPath, fullPath
}

func TestInferKindFromProcessPath_ShortPathBoundaries(t *testing.T) {
	cases := []struct {
		name string
		path string
		want string
	}{
		{name: "empty", path: "", want: ""},
		{name: "single_segment", path: ".zqk", want: ""},
		{name: "two_segments", path: ".zqk/process", want: ""},
		{name: "unknown_kind_dir", path: ".zqk/process/unmapped_kind/item.yaml", want: "unmapped_kind"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, InferKindFromProcessPath(tc.path))
		})
	}
}

func TestGetDirtyProcessFiles_UnstagedModifiedDeletedAndIndexFallback(t *testing.T) {
	// Empty projectRoot defaults cleanly to "." without error.
	_, _, emptyRootErr := GetDirtyProcessFiles("", true)
	require.NoError(t, emptyRootErr)

	repoDir := initTempSystemcheckGitRepo(t)

	itemAContent := []byte("id: BLI-MOD-001\nkind: backlog_item\ntitle: Original A\nstatus: planned\n")
	itemBContent := []byte("id: BLI-DEL-002\nkind: backlog_item\ntitle: Original B\nstatus: planned\n")
	relA, fullA := writeHashedProcessYAML(t, repoDir, "backlog_items", itemAContent)
	relB, fullB := writeHashedProcessYAML(t, repoDir, "backlog_items", itemBContent)

	runGitInDir(t, repoDir, "add", relA, relB)
	runGitInDir(t, repoDir, "commit", "-m", "add baseline process objects")

	// Unstaged modification on itemA and unstaged deletion on itemB.
	updatedA := []byte("id: BLI-MOD-001\nkind: backlog_item\ntitle: Modified A\nstatus: in_progress\n")
	require.NoError(t, fileutil.WriteFile(fullA, updatedA, paths.FilePerm644))
	require.NoError(t, fileutil.Remove(fullB))

	dirty, deleted, err := GetDirtyProcessFiles(repoDir, false)
	require.NoError(t, err)
	require.Len(t, dirty, 1)
	assert.Equal(t, relA, dirty[0].Path)
	assert.Equal(t, "BLI-MOD-001", dirty[0].ObjectID)
	assert.Equal(t, "in_progress", dirty[0].Status)
	assert.Contains(t, deleted, relB)

	// Stage itemA, then delete it from disk so index has itemA while working tree deletes it.
	runGitInDir(t, repoDir, "add", relA)
	require.NoError(t, fileutil.Remove(fullA))

	// stagedOnly=false sees relA in both activePaths and deletedSet, skipping it from dirty.
	dirtyBoth, deletedBoth, err := GetDirtyProcessFiles(repoDir, false)
	require.NoError(t, err)
	assert.Empty(t, dirtyBoth)
	assert.Contains(t, deletedBoth, relA)
	assert.Contains(t, deletedBoth, relB)

	// stagedOnly=true reads staged relA from git index fallback (git show :<relPath>).
	stagedFiles, _, err := GetDirtyProcessFiles(repoDir, true)
	require.NoError(t, err)
	require.Len(t, stagedFiles, 1)
	assert.Equal(t, relA, stagedFiles[0].Path)
	assert.Equal(t, "BLI-MOD-001", stagedFiles[0].ObjectID)
	assert.Equal(t, "in_progress", stagedFiles[0].Status)
	assert.True(t, stagedFiles[0].Staged)

	// Direct read of a nonexistent path hits git show failure branch cleanly.
	missingDF := readDirtyProcessFile(repoDir, ".zqk/process/backlog_items/nonexistent.yaml", true)
	assert.Nil(t, missingDF.Content)
	assert.Empty(t, missingDF.ObjectID)
}

func TestVerifyMembraneInvariants_DetectsCoverageAndLegacyViolations(t *testing.T) {
	tmpRoot := t.TempDir()

	// Create the anchor mutator file without kernelcas.Run so MembraneCoverageGate reports gaps.
	createFile := filepath.Join(tmpRoot, "pkg", "storage", "object_storage_file_create.go")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(createFile)))
	require.NoError(t, fileutil.WriteFile(createFile, []byte("package storage\nfunc CreateObject() {}\n"), paths.FilePerm644))

	// Create the forbidden legacy custom rules file so LegacyCustomRulesGate fails.
	legacyFile := filepath.Join(tmpRoot, "pkg", "validation", "go_validator_custom_rules.go")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(legacyFile)))
	require.NoError(t, fileutil.WriteFile(legacyFile, []byte("package validation\n"), paths.FilePerm644))

	issues, err := VerifyMembraneInvariants(tmpRoot)
	require.NoError(t, err)
	require.NotEmpty(t, issues)

	var foundCoverageGap, foundLegacyViolation bool
	for _, iss := range issues {
		assert.Equal(t, 1, iss.Tier)
		assert.Equal(t, "integrity", iss.Category)
		if strings.Contains(iss.Message, "CAS Membrane coverage gap") {
			foundCoverageGap = true
		}
		if strings.Contains(iss.Message, "CAS Membrane violation") {
			foundLegacyViolation = true
		}
	}
	assert.True(t, foundCoverageGap, "expected membrane coverage gap issue")
	assert.True(t, foundLegacyViolation, "expected legacy custom rules violation issue")
}

func TestVerifyDirtyCASMembrane_EmptyMalformedAndOrphanDeletionBoundaries(t *testing.T) {
	// 1. Empty content and malformed YAML checks.
	dirty := []DirtyProcessFile{
		{
			Path:     ".zqk/process/backlog_items/empty.yaml",
			Kind:     "backlog_item",
			ObjectID: "BLI-EMPTY-1",
			Content:  nil,
		},
		{
			Path:     ".zqk/process/backlog_items/bad.yaml",
			Kind:     "backlog_item",
			ObjectID: "BLI-BAD-1",
			Content:  []byte("id: [unterminated\n"),
		},
	}

	results := VerifyDirtyCASMembrane(".", dirty, nil)
	require.Len(t, results, 2)
	assert.Contains(t, results[0].Issues[0].Message, "File is empty or cannot be read")
	assert.Contains(t, results[1].Issues[0].Message, "Malformed YAML")

	// 2. Staged deletion leaving an orphan reference in a surviving staged object.
	repoDir := initTempSystemcheckGitRepo(t)
	goalContent := []byte("id: GOAL-ORPHAN-900\nkind: goal\ntitle: Target Goal\nstatus: active\n")
	bliContent := []byte("id: BLI-ORPHAN-REF-900\nkind: backlog_item\ntitle: Referrer\nstatus: planned\ngoal_refs:\n  - GOAL-ORPHAN-900\n")

	goalRel, _ := writeHashedProcessYAML(t, repoDir, "goals", goalContent)
	bliRel, _ := writeHashedProcessYAML(t, repoDir, "backlog_items", bliContent)

	runGitInDir(t, repoDir, "add", goalRel, bliRel)
	runGitInDir(t, repoDir, "commit", "-m", "commit goal and referrer")
	runGitInDir(t, repoDir, "rm", goalRel)

	orphanResults := VerifyDirtyCASMembrane(repoDir, nil, []string{goalRel})
	require.Len(t, orphanResults, 1)
	assert.Equal(t, "GOAL-ORPHAN-900", orphanResults[0].ObjectID)
	assert.Equal(t, "orphan_reference", orphanResults[0].ObjectKind)
	require.Len(t, orphanResults[0].Issues, 1)
	assert.Contains(t, orphanResults[0].Issues[0].Message, "still referenced by surviving objects")
	assert.Contains(t, orphanResults[0].Issues[0].Message, bliRel)
}
