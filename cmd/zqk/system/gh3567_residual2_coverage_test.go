package system

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/builders"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestRunHydrateGraph_GH3567EmptySnapshotNeedsNoGraphConnection(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	snap := filepath.Join(root, "empty.csnap")
	cs, err := storage.CreateCompressedSnapshot(nil, time.Now(), logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)))
	require.NoError(t, err)
	require.NoError(t, storage.WriteCompressedSnapshot(cs, snap))

	cmd := NewHydrateGraphCmd()
	out := bindWave2SystemCmd(cmd, root, "table")
	require.NoError(t, cmd.Flags().Set("input", snap))
	require.NoError(t, cmd.Flags().Set("graph-host", "127.0.0.1"))
	require.NoError(t, cmd.Flags().Set("graph-port", "1"))
	require.NoError(t, runHydrateGraph(cmd, nil))
	assert.Contains(t, out.String(), "\u2705 Graph Hydration complete. 0 objects written, 0 skipped.\n")
}

func TestRunSnapshot_GH3567ReportsCaptureOutcome(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, reason, script string
		wantErr, wantOut     string
	}{
		{name: "missing reason", wantErr: "--reason is required"},
		{name: "capture fails", reason: "gh3567", script: "#!/bin/sh\nexit 3\n", wantErr: "failed to generate snapshot"},
		{name: "capture succeeds", reason: "gh3567", script: "#!/bin/sh\nexit 0\n",
			wantOut: `^\n\x{2713} System state snapshotted to ` + regexp.QuoteMeta(filepath.Join(paths.ProjectStateDir, "snapshots")) +
				`/snap_\d+\.csnap\n\x{2713} Ready for transmission to core\.\n$`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if tc.script != "" {
				gh3567r2Write(t, filepath.Join(root, "bin", "zqk"), tc.script, paths.DirPerm755)
			}
			cmd := NewSnapshotCmd()
			out := bindWave2SystemCmd(cmd, root, "table")
			require.NoError(t, cmd.Flags().Set("reason", tc.reason))
			err := runSnapshot(cmd, nil)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Regexp(t, tc.wantOut, out.String())
		})
	}
}

func gh3567r2SwapStorageFactory(t *testing.T, sp storage.ObjectStorageProvider, err error) {
	t.Helper()
	orig := systemStorageProviderFactory
	t.Cleanup(func() { systemStorageProviderFactory = orig })
	systemStorageProviderFactory = func(context.Context, string) (storage.ObjectStorageProvider, error) { return sp, err }
}

func TestRunCompactJournal_GH3567EmptyWindowReportsCompaction(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	gh3567r2SwapStorageFactory(t, &systemWave2FuncStorage{}, nil)
	cmd := NewCompactJournalCmd()
	out := bindWave2SystemCmd(cmd, root, "table")
	require.NoError(t, runCompactJournal(cmd, 1, ""))
	assert.Equal(t, "\u2713 Compaction complete: 0 entries compacted into \n", out.String())
}

func TestRunCompactJournal_GH3567SetupFailures(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	factoryErr := errors.New("factory down")
	gh3567r2SwapStorageFactory(t, nil, factoryErr)
	cmd := NewCompactJournalCmd()
	bindWave2SystemCmd(cmd, root, "table")
	require.ErrorIs(t, runCompactJournal(cmd, 1, filepath.Join(root, "out")), factoryErr)

	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Chdir(t.TempDir())
	require.ErrorContains(t, runCompactJournal(cmd, 1, ""), "project root not found")
}

func TestCollectDraftObjectGhostRefIssues_GH3567ReportsOnlyMissingRefs(t *testing.T) {
	t.Parallel()
	sp := &systemWave2FuncStorage{existsFn: func(_ context.Context, _ *storage.SecurityContext, id string) (bool, error) {
		return id == "REQ-1798000000000000000-aaaaaaaa", nil
	}}
	props := map[string]any{
		"commit_refs": []any{"deadbeef"},
		objects.FieldKeyRequirementRefs: []any{
			"TBD",
			"REQ-1798000000000000000-aaaaaaaa",
			"REQ-1798000000000000000-bbbbbbbb",
			objects.KindAccount + ":" + pkgctx.SystemAccountID,
		},
	}
	issues := collectDraftObjectGhostRefIssues(t.Context(), pkgctx.NewSystemSecurityContext(), sp, parser.NewYAMLParser(), objects.KindBacklogItem, props)
	require.Len(t, issues, 1)
	assert.Equal(t, "GhostRef", issues[0].Category)
	assert.Contains(t, issues[0].Message, "REQ-1798000000000000000-bbbbbbbb (kind: requirement) in field requirement_refs does not exist")
}

func TestAppendDraftPlaneKindDanglingRefs_GH3567SkipsUnusableFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	draftsRoot := filepath.Join(root, paths.ProjectDataDir, paths.ObjectDraftsDir)
	kindDir := filepath.Join(draftsRoot, objects.KindBacklogItem)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(kindDir, "nested.yaml"), paths.DirPerm755))
	gh3567r2Write(t, filepath.Join(kindDir, "notes.txt"), "ignored", paths.FilePerm644)
	gh3567r2Write(t, filepath.Join(kindDir, "broken.yaml"), ":\n\t- [unclosed", paths.FilePerm644)
	gh3567r2Write(t, filepath.Join(kindDir, "BLI-clean.yaml"),
		"id: BLI-clean\nkind: backlog_item\nrequirement_refs: [REQ-1798000000000000000-aaaaaaaa]\n", paths.FilePerm644)
	gh3567r2Write(t, filepath.Join(kindDir, "BLI-noid.yaml"),
		"title: no id\nrequirement_refs: [REQ-1798000000000000000-bbbbbbbb]\n", paths.FilePerm644)
	sp := &systemWave2FuncStorage{existsFn: func(_ context.Context, _ *storage.SecurityContext, id string) (bool, error) {
		return id == "REQ-1798000000000000000-aaaaaaaa", nil
	}}
	secCtx, yp := pkgctx.NewSystemSecurityContext(), parser.NewYAMLParser()

	missing := appendDraftPlaneKindDanglingRefs(t.Context(), secCtx, sp, yp, root, draftsRoot, "no_such_kind", nil)
	assert.Empty(t, missing)

	results := appendDraftPlaneKindDanglingRefs(t.Context(), secCtx, sp, yp, root, draftsRoot, objects.KindBacklogItem, nil)
	require.Len(t, results, 1)
	assert.Equal(t, "BLI-noid", results[0].ObjectID)
	assert.Equal(t, objects.KindBacklogItem, results[0].ObjectKind)
	assert.Equal(t, filepath.Join(paths.ProjectDataDir, paths.ObjectDraftsDir, objects.KindBacklogItem, "BLI-noid.yaml"), results[0].FilePath)
	require.Len(t, results[0].Issues, 1)
}

func TestStateCommitKindsForProject_GH3567SkipsNonKindAndEphemeralDirs(t *testing.T) {
	t.Parallel()
	base, noSkips := stateCommitKindsForProject("")
	assert.Nil(t, noSkips)
	noProcess, noProcessSkips := stateCommitKindsForProject(t.TempDir())
	assert.Equal(t, base, noProcess)
	assert.Nil(t, noProcessSkips)

	root := t.TempDir()
	processDir := filepath.Join(root, paths.ProcessDir)
	gh3567r2Write(t, filepath.Join(processDir, "README.md"), "x", paths.FilePerm644)
	gh3567r2Write(t, filepath.Join(processDir, "_internal", "a.yaml"), "x", paths.FilePerm644)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(processDir, "only_subdirs", "child"), paths.DirPerm755))
	ephemeralDir := objects.GetDirectoryFromKind(objects.KindAuditEvent)
	gh3567r2Write(t, filepath.Join(processDir, ephemeralDir, "a.yml"), "x", paths.FilePerm644)
	gh3567r2Write(t, filepath.Join(processDir, ephemeralDir, "b.yaml"), "x", paths.FilePerm644)

	included, skipped := stateCommitKindsForProject(root)
	assert.Equal(t, []string{objects.KindAuditEvent}, skipped)
	assert.Equal(t, base, included[:len(base)])
	assert.NotContains(t, included, objects.KindAuditEvent)
	assert.False(t, dirHasYAMLFiles(filepath.Join(processDir, "missing")))
}

func TestStateCommitCSnapHelpers_GH3567HandleBadInputs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	empty, garbage := filepath.Join(dir, "empty.csnap"), filepath.Join(dir, "garbage.csnap")
	gh3567r2Write(t, empty, "", paths.FilePerm644)
	gh3567r2Write(t, garbage, "not a snapshot", paths.FilePerm644)
	for _, p := range []string{filepath.Join(dir, "missing.csnap"), empty, garbage} {
		count, sum, err := peekCSnapHeader(p)
		require.Error(t, err, p)
		assert.Zero(t, count)
		assert.Empty(t, sum)
	}

	backups := filepath.Join(dir, "backups")
	oldBackup := filepath.Join(backups, "prior_1000000000_1_aaaaaaaa.csnap")
	gh3567r2Write(t, oldBackup, "old", paths.FilePerm644)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(backups, "prior_dir.csnap"), paths.DirPerm755))
	dest, err := archivePriorCSnapExternal(backups, garbage, 4, "", 1)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(dest, "_4_nocheck.csnap"), dest)
	assert.False(t, fileutil.Exists(oldBackup))
	assert.True(t, fileutil.Exists(dest))

	_, err = archivePriorCSnapExternal(backups, filepath.Join(dir, "missing.csnap"), 1, "abc", 1)
	require.Error(t, err)
	_, err = archivePriorCSnapExternal(filepath.Join(empty, "under-file"), garbage, 1, "abc", 1)
	require.Error(t, err)
	require.NoError(t, rotateCSnapBackups(backups, 0))
	require.Error(t, rotateCSnapBackups(filepath.Join(dir, "missing"), 1))

	rel, keep := resolveStateCommitBackup(dir, "rel/backups", 0)
	assert.Equal(t, filepath.Join(dir, "rel", "backups"), rel)
	assert.Equal(t, defaultExternalCSnapBackupKeep, keep)
}

func TestFindProjectRoot_GH3567WalksUpFromWorkingDirectory(t *testing.T) {
	t.Setenv(zqkenv.Root().Name(), "")

	withDataDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(withDataDir, paths.ProjectDataDir), paths.DirPerm755))
	t.Chdir(withDataDir)
	got, err := findProjectRoot()
	require.NoError(t, err)
	want, err := filepath.EvalSymlinks(withDataDir)
	require.NoError(t, err)
	gotReal, err := filepath.EvalSymlinks(got)
	require.NoError(t, err)
	assert.Equal(t, want, gotReal)

	goModOnly := t.TempDir()
	gh3567r2Write(t, filepath.Join(goModOnly, "go.mod"), "module x\n", paths.FilePerm644)
	t.Chdir(goModOnly)
	if found, findErr := findProjectRoot(); findErr == nil {
		foundReal, evalErr := filepath.EvalSymlinks(found)
		require.NoError(t, evalErr)
		goModReal, evalErr := filepath.EvalSymlinks(goModOnly)
		require.NoError(t, evalErr)
		assert.NotEqual(t, goModReal, foundReal, "go.mod without a kernel process dir is not a project root")
	}

	t.Setenv(zqkenv.Root().Name(), goModOnly)
	cmd := NewDetectSpecChangesCmd()
	mediumCommand(t, cmd, goModOnly)
	cmd.SetArgs(nil)
	require.ErrorContains(t, cmd.Execute(), "specs directory not found")
}

func TestGenerateNewBuilders_GH3567SkipsUnreadableSpec(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.Root().Name(), root)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	changes := []builders.SpecChange{{Ontology: "gh3567", Filepath: filepath.Join(root, "missing.yaml")}}
	require.NoError(t, generateNewBuilders(changes, "v9_9_9", false, logger, root))
	require.NoError(t, generateNewBuilders(changes, "", true, logger, root))
	assert.NoDirExists(t, filepath.Join(root, "pkg", "specbuilder", "builders"))
}

func TestGetHistoricalMetric_GH3567ReadsSecondNewestSample(t *testing.T) {
	t.Chdir(t.TempDir())
	_, err := getHistoricalMetric("pcs")
	require.Error(t, err)

	metricsDir := filepath.Join("docs", "reports", "metrics")
	for name, body := range map[string]string{
		"pcs-1.json": `{"pcs": 61.5}`, "pcs-2.json": `{"pcs": 70}`, "pcs-3.json": `{"pcs": 99}`, "pcs-4.txt": "x",
		"edd-1.json": `{"edd": 3.5}`, "edd-2.json": `{"edd": 9}`,
		"bad-1.json": "{", "bad-2.json": "{}",
		"solo-1.json": `{"pcs": 1}`,
	} {
		gh3567r2Write(t, filepath.Join(metricsDir, name), body, paths.FilePerm644)
	}
	require.NoError(t, fileutil.MkdirAll(filepath.Join(metricsDir, "gone-1.json"), paths.DirPerm755))
	gh3567r2Write(t, filepath.Join(metricsDir, "gone-2.json"), "{}", paths.FilePerm644)

	cases := []struct {
		metric  string
		want    float64
		wantErr bool
	}{
		{"pcs", 70, false},
		{"edd", 3.5, false},
		{"solo", 0, false},
		{"bad", 0, true},
		{"gone", 0, true},
	}
	for _, tc := range cases {
		got, err := getHistoricalMetric(tc.metric)
		if tc.wantErr {
			require.Error(t, err, tc.metric)
			continue
		}
		require.NoError(t, err, tc.metric)
		assert.InDelta(t, tc.want, got, 1e-9, tc.metric)
	}
}

func TestFormatSyncGitHooksRemediation_GH3567ListsEveryFlag(t *testing.T) {
	t.Parallel()
	got := formatSyncGitHooksRemediation(nil, "src", "dst", true, true)
	want := "Run '" + paths.CLIInvocation("system sync-git-hooks") + " --from-builtin --force --source src --target dst' to update hooks.\n"
	assert.Equal(t, want, got)
}
