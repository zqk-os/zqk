package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// The expected strings spell every glyph as an escape so the pins hold the
// legacy output bytes independently of the strutil constants that render them.

const (
	gh3567r2Hook         = "pre-commit"
	gh3567r2HookTemplate = "#!/bin/sh\necho gh3567\n"
)

func gh3567r2Cmd() (*cobra.Command, *bytes.Buffer) {
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "gh3567"}
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	return cmd, &buf
}

func gh3567r2Write(t *testing.T, path, content string, perm fileutil.FileMode) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(path, []byte(content), perm))
}

type gh3567r2HookState func(t *testing.T, templatesDir, installDir string)

func gh3567r2HookStates() map[string]gh3567r2HookState {
	installed := func(content string, perm fileutil.FileMode) gh3567r2HookState {
		return func(t *testing.T, _, installDir string) {
			gh3567r2Write(t, filepath.Join(installDir, gh3567r2Hook), content, perm)
		}
	}
	return map[string]gh3567r2HookState{
		"not installed": func(*testing.T, string, string) {},
		"symlink": func(t *testing.T, _, installDir string) {
			target := filepath.Join(installDir, "elsewhere")
			gh3567r2Write(t, target, gh3567r2HookTemplate, paths.DirPerm755)
			require.NoError(t, fileutil.Symlink(target, filepath.Join(installDir, gh3567r2Hook)))
		},
		"differs":        installed("#!/bin/sh\necho stale\n", paths.DirPerm755),
		"not executable": installed(gh3567r2HookTemplate, paths.FilePerm644),
	}
}

func TestWave5SyncSingleHook_GH3567OutputIsByteIdentical(t *testing.T) {
	t.Parallel()
	cases := []struct {
		state  string
		dryRun bool
		want   string
	}{
		{"not installed", true, "\u26a0\ufe0f  Hook out of sync: pre-commit (not installed)\n"},
		{"not installed", false, "\u2705 Installed pre-commit hook from template\n"},
		{"symlink", true, "\u26a0\ufe0f  Hook out of sync: pre-commit (installed path is a symlink; would replace with regular file)\n"},
		{"symlink", false, "\u2705 Updated pre-commit hook from template (replaced symlink with regular file)\n"},
		{"differs", true, "\u26a0\ufe0f  Hook out of sync: pre-commit (template differs from installed)\n"},
		{"differs", false, "\u2705 Updated pre-commit hook from template (was out of sync)\n"},
		{"not executable", true, "\u26a0\ufe0f  Hook out of sync: pre-commit (installed but not executable; git ignores it)\n"},
		{"not executable", false, "\u2705 Repaired pre-commit hook permissions (was not executable, so git ignored it)\n"},
	}
	states := gh3567r2HookStates()
	for _, tc := range cases {
		t.Run(tc.state+"/dry-run="+strconv.FormatBool(tc.dryRun), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			templatesDir, installDir := filepath.Join(root, "templates"), filepath.Join(root, "hooks")
			gh3567r2Write(t, filepath.Join(templatesDir, gh3567r2Hook), gh3567r2HookTemplate, paths.DirPerm755)
			require.NoError(t, fileutil.MkdirAll(installDir, paths.DirPerm755))
			states[tc.state](t, templatesDir, installDir)

			cmd, buf := gh3567r2Cmd()
			updated, outOfSync, err := wave5SyncSingleHook(cmd, gh3567r2Hook, templatesDir, installDir, tc.dryRun)
			require.NoError(t, err)
			assert.Equal(t, tc.want, buf.String())
			assert.True(t, outOfSync)
			assert.Equal(t, !tc.dryRun, updated)
		})
	}
}

func TestWave5SyncHookTemplates_GH3567MissingDirOutputIsByteIdentical(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		makeTemplates bool
		want          string
	}{
		{"missing source", false, "\u26a0\ufe0f  Source templates directory not found: custom-src; skipping hook sync\n"},
		{"missing target", true, "\u26a0\ufe0f  Target hooks directory not found: custom-dst; skipping hook sync\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			templatesDir := filepath.Join(root, "templates")
			if tc.makeTemplates {
				require.NoError(t, fileutil.MkdirAll(templatesDir, paths.DirPerm755))
			}
			cmd := NewSyncGitHooksCmd()
			require.NoError(t, cmd.Flags().Set("source", "custom-src"))
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cfg := wave5SyncGitHooksFlags{sourceDir: "custom-src", targetDir: "custom-dst"}
			require.NoError(t, wave5SyncHookTemplates(cmd, cfg, templatesDir, filepath.Join(root, "missing-hooks")))
			assert.Equal(t, tc.want, buf.String())
		})
	}
}

func TestSetGitHookEnabled_GH3567OutputIsByteIdentical(t *testing.T) {
	t.Parallel()
	installDir := t.TempDir()
	gh3567r2Write(t, filepath.Join(installDir, gh3567r2Hook), gh3567r2HookTemplate, paths.DirPerm755)

	cmd, buf := gh3567r2Cmd()
	require.NoError(t, setGitHookEnabled(cmd, installDir, gh3567r2Hook, false))
	require.NoError(t, setGitHookEnabled(cmd, installDir, gh3567r2Hook, true))
	assert.Equal(t, "\u2705 Hook pre-commit disabled\n\u2705 Hook pre-commit enabled\n", buf.String())
}

func TestReconcileBuiltinPreCommitTemplate_GH3567OutputIsByteIdentical(t *testing.T) {
	t.Parallel()
	const sourceDir = "tools/git-hooks"
	display := sourceDir + "/" + gh3567r2Hook
	keystore := keystoreGuardPathMarker()
	cliName := paths.CLICommandName
	if cliName == emptyValue {
		cliName = paths.CLICommandNameDefault
	}
	const managed, custom = "#!/bin/sh\n# generated by zqk\n", "#!/bin/sh\necho custom\n"
	cases := []struct {
		name                       string
		existing                   string
		dryRun, force, fromBuiltin bool
		wantUpdated, wantOutOfSync bool
		want                       string
	}{
		{"missing not requested", "", false, false, false, false, false, ""},
		{"missing dry-run", "", true, false, true, false, true,
			"\u26a0\ufe0f  pre-commit template is missing \u2014 would install built-in zqk template at " + display + "\n"},
		{"missing install", "", false, false, true, true, false,
			"\u2705 Installed built-in pre-commit template at " + display + "\n"},
		{"custom preserved", custom, false, false, false, false, false,
			"\u26a0\ufe0f  Custom pre-commit hook detected at " + display + "; preserving hand-edited hook.\n" +
				"   WARNING: Custom hook is missing the " + keystore + "/ private key leak guard.\n" +
				"   Pass --force to replace it with the built-in zqk template, or add a guard blocking staged '" + keystore + "/' and 'auditor.priv' files.\n"},
		{"managed dry-run", managed, true, false, false, false, true,
			"\u26a0\ufe0f  pre-commit template is older than this " + cliName + " version (missing current built-in guards such as " + keystore + " protection) \u2014 would refresh " + display + "\n"},
		{"custom force dry-run", custom, true, true, false, false, true,
			"\u26a0\ufe0f  Custom pre-commit template differs from built-in template (--force set) \u2014 would overwrite " + display + "\n"},
		{"managed refresh", managed, false, false, false, true, false,
			"\u2705 Refreshed pre-commit template at " + display + " from built-in template\n"},
		{"custom force overwrite", custom, false, true, false, true, false,
			"\u2705 Overwrote custom pre-commit template at " + display + " with built-in template (--force)\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			templatesDir := filepath.Join(t.TempDir(), "templates")
			if tc.existing != "" {
				gh3567r2Write(t, filepath.Join(templatesDir, gh3567r2Hook), tc.existing, paths.DirPerm755)
			}
			cmd, buf := gh3567r2Cmd()
			updated, outOfSync, err := reconcileBuiltinPreCommitTemplate(cmd, templatesDir, sourceDir, tc.dryRun, tc.force, tc.fromBuiltin)
			require.NoError(t, err)
			assert.Equal(t, tc.want, buf.String())
			assert.Equal(t, tc.wantUpdated, updated)
			assert.Equal(t, tc.wantOutOfSync, outOfSync)
		})
	}
}

type gh3567r2FailingConn struct {
	provider.GraphConnection
	err error
}

func (c gh3567r2FailingConn) GetNode(context.Context, string, []string) (*provider.Node, error) {
	return nil, c.err
}

func (c gh3567r2FailingConn) CreateNode(context.Context, provider.Node) error { return c.err }

func (c gh3567r2FailingConn) UpdateNode(context.Context, string, provider.NodeUpdates) error {
	return c.err
}

type gh3567r2Pool struct {
	provider.ConnectionPool
	conn provider.GraphConnection
}

func (p gh3567r2Pool) GetConnection(context.Context) (provider.GraphConnection, error) {
	return p.conn, nil
}

func (p gh3567r2Pool) ReturnConnection(provider.GraphConnection) error { return nil }

func TestHydrateGraphNode_GH3567FailureOutputIsByteIdentical(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	cmd, buf := gh3567r2Cmd()
	pool := gh3567r2Pool{conn: gh3567r2FailingConn{err: boom}}
	err := hydrateGraphNode(t.Context(), cmd, pool, "goal", "GOAL-GH3567", map[string]any{"title": "t"})
	require.ErrorIs(t, err, boom)
	assert.Equal(t,
		"\u26a0\ufe0f  CreateNode failed for ID=GOAL-GH3567 Kind=goal: boom\n"+
			"\u274c Failed to update node ID=GOAL-GH3567 Kind=goal: boom\n"+
			"   key: title\n",
		buf.String())
}

func TestAuditBufferCommands_GH3567OutputIsByteIdentical(t *testing.T) {
	cases := []struct {
		name string
		run  func(*cobra.Command, []string) error
		want string
	}{
		{"flush", runAuditBufferFlush, "\u2705 Buffer flushed successfully.\n"},
		{"enable", runAuditBufferEnable, "\u2705 Audit event aggregation buffer enabled.\n"},
		{"disable", runAuditBufferDisable, "\u2705 Audit event aggregation buffer disabled (buffer flushed).\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewAuditBufferStatsCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetContext(pkgctx.WithCommandOutputWriter(t.Context(), &buf))
			require.NoError(t, tc.run(cmd, nil))
			assert.Equal(t, tc.want, buf.String())
		})
	}
}

type gh3567r2BulkDeleteStorage struct {
	systemWave2FuncStorage
	deleted []string
}

func (s *gh3567r2BulkDeleteStorage) BulkDelete(_ context.Context, _ *storage.SecurityContext, ids []string, _ bool) (*storage.BulkResult, error) {
	s.deleted = append(s.deleted, ids...)
	return &storage.BulkResult{SuccessCount: len(ids), TotalCount: len(ids)}, nil
}

func TestAggregateChangeJournalStages_GH3567OutputIsByteIdentical(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cmd := &cobra.Command{Use: "gh3567"}
	out := bindWave2SystemCmd(cmd, root, "table")
	sp := &gh3567r2BulkDeleteStorage{}
	payload := &aggregateChangeJournalPipelinePayload{
		cmd:             cmd,
		service:         storage.NewChangeJournalAggregationService(sp),
		secCtx:          pkgctx.NewSystemSecurityContext(),
		deleteRequested: true,
		result:          &storage.ChangeJournalAggregationResult{EntriesProcessed: []string{"CJE-1", "CJE-2"}},
	}
	pctx := pipeline.NewContext(t.Context())
	got, err := commitAggregateChangeJournalStage(pctx, payload)
	require.NoError(t, err)
	assert.Same(t, payload, got)
	assert.Equal(t, []string{"CJE-1", "CJE-2"}, sp.deleted)
	assert.Equal(t, true, pctx.Outcome[aggChangeJournalOutcomeKeyCleanupCompleted])
	assert.Equal(t,
		"\n\u26a0\ufe0f  Deleting processed entries...\n  - Processing 2 entry ID(s)\n"+
			"  \u2705 Entries deleted: 2\n",
		out.String())
}

func TestWriteObjectDraftPlaneSummary_GH3567BacklogWarningIsByteIdentical(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for i := 0; i < objectDraftPlaneWarnTotal; i++ {
		id := fmt.Sprintf("DOC-gh3567-draft-%02d", i)
		gh3567r2Write(t, storage.ObjectDraftPlanePath(root, "doc_entry", id), "id: "+id+"\n", paths.FilePerm644)
	}
	var buf strings.Builder
	writeObjectDraftPlaneSummary(&buf, root)
	assert.Contains(t, buf.String(), "\n\u26a0\ufe0f  50 object(s) awaiting crossing: backlog is growing.\n")
	assert.NotContains(t, buf.String(), "Dual-plane split-brain")
}

func TestRenderDashboardVariancePillar_GH3567NoPlanOutputIsByteIdentical(t *testing.T) {
	_, _, proc := newSystemWave2CmdWithProc(t, t.TempDir(), "table", &systemWave2FuncStorage{})
	plain := func(a ...any) string { return fmt.Sprint(a...) }
	colors := ConsoleColors{Bold: plain, Cyan: plain, Green: plain, Yellow: plain, Red: plain, Dim: plain}
	var buf strings.Builder
	renderDashboardVariancePillar(&buf, t.Context(), proc, colors)
	assert.Equal(t,
		"PILLAR 2: VARIANCE RADAR (Realization Delta)\n"+
			"  \u2139 No active priority plan found. Kernel is operating in autonomous mode.\n\n",
		buf.String())
}

func TestStateCommit_GH3567SuccessLineIsByteIdentical(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tmpDir, nil)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProcessDir), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755))
	snapshotFile := filepath.Join(tmpDir, "gh3567.csnap")

	cmd := NewStateCommitCmd()
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(tmpDir))
	cmd.SetArgs([]string{"--snapshot-file", snapshotFile, "--backup-dir", filepath.Join(tmpDir, "backups")})
	require.NoError(t, cmd.Execute())

	count, checksum, err := peekCSnapHeader(snapshotFile)
	require.NoError(t, err)
	want := fmt.Sprintf("\u2705 State committed to %s (Checksum: %s, objects: %d)\n", snapshotFile, checksum, count)
	assert.Contains(t, buf.String(), want)
}
