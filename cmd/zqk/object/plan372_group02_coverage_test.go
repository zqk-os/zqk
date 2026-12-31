package object

import (
	"bytes"
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type p372G02Storage struct {
	*cov85ObjStorage
	listByKindErr map[string]error
	bulkGetRes    *storage.BulkResult
	bulkGetErr    error
	countByKind   map[string]int
	countErr      map[string]error
}

func (s *p372G02Storage) List(ctx context.Context, sec *pkgctx.SecurityContext, sc *wave2StorageContext, f storage.ListFilter) (*storage.QueryResult, error) {
	if s.listByKindErr != nil {
		if err := s.listByKindErr[f.Kind]; err != nil {
			return nil, err
		}
	}
	return s.cov85ObjStorage.List(ctx, sec, sc, f)
}

func (s *p372G02Storage) BulkGet(_ context.Context, _ *pkgctx.SecurityContext, _ []string) (*storage.BulkResult, error) {
	if s.bulkGetErr != nil {
		return nil, s.bulkGetErr
	}
	if s.bulkGetRes != nil {
		return s.bulkGetRes, nil
	}
	return &storage.BulkResult{}, nil
}

func (s *p372G02Storage) Count(_ context.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (int, error) {
	if s.countErr != nil {
		if err := s.countErr[f.Kind]; err != nil {
			return 0, err
		}
	}
	if s.countByKind != nil {
		return s.countByKind[f.Kind], nil
	}
	return 0, nil
}

type p372G02FileEnv struct {
	root string
	st   storage.ObjectStorageProvider
	fs   *storage.FileObjectStorage
}

func newP372G02FileStorage(t *testing.T) p372G02FileEnv {
	t.Helper()
	root, cleanup := setupTestProject(t)
	t.Cleanup(cleanup)
	cmd := NewDaemonCmd()
	out := &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), out))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	st, err := cli.GetObjectStorageForCommand(cmd, root)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, root, st)
	fs := storage.UnwrapToFileObjectStorage(st)
	require.NotNil(t, fs)
	return p372G02FileEnv{root: root, st: st, fs: fs}
}

func restoreDaemonEnv(t *testing.T) {
	t.Helper()
	prev := zqkenv.IsDaemon().Get()
	t.Cleanup(func() {
		if err := zqkenv.IsDaemon().Set(prev); err != nil {
			t.Errorf("restore ZQK_IS_DAEMON: %v", err)
		}
	})
}

func TestPlan372G02_DaemonAdapter(t *testing.T) {
	env := newP372G02FileStorage(t)
	adapter := &daemonAdapter{fileStorage: env.fs}
	ctx := storage.WithCLIOperation(context.Background())
	payload1 := []byte("id: BLI-DMN-1\nkind: backlog_item\ntitle: Daemon Test\nstatus: exploring\n")
	payload2 := []byte("id: BLI-DMN-2\nkind: backlog_item\ntitle: Daemon Test\nstatus: exploring\n")

	require.NoError(t, adapter.WriteObject(ctx, "BLI-DMN-1", objects.KindBacklogItem, payload1, true))
	require.NoError(t, adapter.WriteObject(ctx, "BLI-DMN-2", objects.KindBacklogItem, payload2, false))
	if err := adapter.RenameObject(ctx, "BLI-DMN-2", "BLI-DMN-3", objects.KindBacklogItem); err != nil {
		require.ErrorContains(t, err, "not found")
		require.ErrorContains(t, adapter.DeleteObject(ctx, "BLI-DMN-2", objects.KindBacklogItem), "not found")
	} else {
		require.NoError(t, adapter.DeleteObject(ctx, "BLI-DMN-3", objects.KindBacklogItem))
	}
}

func TestPlan372G02_DaemonCmdErrorsAndAlreadyRunning(t *testing.T) {
	restoreDaemonEnv(t)
	env := newP372G02FileStorage(t)

	badCmd := NewDaemonCmd()
	attachCov85Proc(t, badCmd, &cov85ObjStorage{}, env.root)
	err := badCmd.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "could not resolve underlying file storage")

	release, err := singleton.Guard(env.root, "privileged-writer")
	require.NoError(t, err)
	defer release()

	dupCmd := NewDaemonCmd()
	h := attachCov85Proc(t, dupCmd, env.st, env.root)
	require.NoError(t, dupCmd.Execute())
	require.Contains(t, h.out.String(), "already running")
	release()

	sockDir := storage.ProjectScopedPrivilegedWriterSocketPath(env.root)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(sockDir, "keep"), paths.DirPerm755))
	t.Cleanup(func() {
		if rErr := fileutil.RemoveAll(sockDir); rErr != nil {
			t.Errorf("cleanup sockDir: %v", rErr)
		}
	})
	failSockCmd := NewDaemonCmd()
	attachCov85Proc(t, failSockCmd, env.st, env.root)
	require.ErrorContains(t, failSockCmd.Execute(), "failed to start daemon")
}

func TestPlan372G02_DaemonCmdSocketError(t *testing.T) {
	restoreDaemonEnv(t)
	env := newP372G02FileStorage(t)
	sockPath := storage.ProjectScopedPrivilegedWriterSocketPath(env.root)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(sockPath, "keep"), paths.DirPerm755))
	t.Cleanup(func() {
		if err := fileutil.RemoveAll(sockPath); err != nil {
			t.Errorf("cleanup sockPath: %v", err)
		}
	})

	cmd := NewDaemonCmd()
	attachCov85Proc(t, cmd, env.st, env.root)
	require.ErrorContains(t, cmd.Execute(), "failed to start daemon")
}

func TestPlan372G02_DaemonCmdLifecycle(t *testing.T) {
	restoreDaemonEnv(t)
	env := newP372G02FileStorage(t)

	guardCh := make(chan os.Signal, 1)
	signal.Notify(guardCh, syscall.SIGTERM)
	defer signal.Stop(guardCh)

	cmd := NewDaemonCmd()
	attachCov85Proc(t, cmd, env.st, env.root)
	done := make(chan error, 1)
	goroutinelabels.NewGoroutine("p372_daemon_test", "run daemon command in test").StartSimple(func() {
		done <- cmd.Execute()
	})

	sockPath := storage.ProjectScopedPrivilegedWriterSocketPath(env.root)
	testkit.Eventually(t, 5*time.Second, 10*time.Millisecond, func() bool {
		_, err := fileutil.Stat(sockPath)
		return err == nil
	})
	testkit.Eventually(t, 5*time.Second, 20*time.Millisecond, func() bool {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			return false
		}
		select {
		case runErr := <-done:
			require.NoError(t, runErr)
			return true
		default:
			return false
		}
	})
}

func TestPlan372G02_ActivateErrorsAndBranches(t *testing.T) {
	root, cleanup := setupTestProject(t)
	defer cleanup()

	badArgsCmd := NewActivateCmd()
	attachCov85Proc(t, badArgsCmd, &cov85ObjStorage{}, root)
	require.ErrorContains(t, runActivate(badArgsCmd, nil), "requires exactly one object id")

	noFlagCmd := newCov85BareCmd("json", nil, nil)
	attachCov85Proc(t, noFlagCmd, &cov85ObjStorage{}, root)
	require.Error(t, runActivate(noFlagCmd, []string{"VIS-1"}))

	vis := map[string]any{objects.FieldKeyID: "VIS-1", objects.FieldKeyKind: objects.KindVision, objects.FieldKeyStatus: "draft"}
	goal := map[string]any{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "proposed"}

	cases := []struct {
		name string
		id   string
		st   *p372G02Storage
	}{
		{"mission_list_err", "VIS-1", &p372G02Storage{cov85ObjStorage: &cov85ObjStorage{objs: map[string]map[string]any{"VIS-1": vis}}, listByKindErr: map[string]error{objects.KindMission: errCov85Obj}}},
		{"goal_list_err", "VIS-1", &p372G02Storage{cov85ObjStorage: &cov85ObjStorage{objs: map[string]map[string]any{"VIS-1": vis}}, listByKindErr: map[string]error{objects.KindGoal: errCov85Obj}}},
		{"vision_list_err", "VIS-1", &p372G02Storage{cov85ObjStorage: &cov85ObjStorage{objs: map[string]map[string]any{"VIS-1": vis}}, listByKindErr: map[string]error{objects.KindVision: errCov85Obj}}},
		{"update_err", "GOAL-1", &p372G02Storage{cov85ObjStorage: &cov85ObjStorage{objs: map[string]map[string]any{"GOAL-1": goal}, updateErr: errCov85Obj}}},
		{"reread_err", "VIS-1", &p372G02Storage{cov85ObjStorage: &cov85ObjStorage{objs: map[string]map[string]any{"VIS-1": vis}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewActivateCmd()
			setCov85Flags(t, cmd, "switch", "true")
			h := attachCov85Proc(t, cmd, tc.st, root)
			if tc.name == "reread_err" {
				_, err := cascadeActivatedVision(h.proc.OperationContext(), h.proc.SecurityContext(), h.proc, "VIS-MISSING")
				require.Error(t, err)
				return
			}
			require.Error(t, runActivate(cmd, []string{tc.id}))
		})
	}
}

func TestPlan372G02_BulkGetBranches(t *testing.T) {
	root, cleanup := setupTestProject(t)
	defer cleanup()

	badFlagsCmd := newCov85BareCmd("json", nil, nil)
	attachCov85Proc(t, badFlagsCmd, &cov85ObjStorage{}, root)
	require.Error(t, runBulkGet(badFlagsCmd, nil))

	cmd := NewBulkGetCmd()
	h := attachCov85Proc(t, cmd, &p372G02Storage{cov85ObjStorage: &cov85ObjStorage{}}, root)
	require.Error(t, executeBulkGet(cmd, []string{""}, h.proc))

	badViewCmd := newCov85BareCmd("json", nil, []string{"view"})
	setCov85Flags(t, badViewCmd, "view", "not-a-valid-view")
	hView := attachCov85Proc(t, badViewCmd, &p372G02Storage{cov85ObjStorage: &cov85ObjStorage{}}, root)
	require.Error(t, executeBulkGet(badViewCmd, []string{"BLI-1"}, hView.proc))

	errSt := &p372G02Storage{cov85ObjStorage: &cov85ObjStorage{}, bulkGetErr: errCov85Obj}
	hErr := attachCov85Proc(t, NewBulkGetCmd(), errSt, root)
	require.ErrorContains(t, executeBulkGet(hErr.cmd, []string{"BLI-1"}, hErr.proc), "bulk get failed")

	okSt := &p372G02Storage{
		cov85ObjStorage: &cov85ObjStorage{},
		bulkGetRes: &storage.BulkResult{
			Results: []map[string]any{{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Item 1"}},
		},
	}
	hOK := attachCov85Proc(t, NewBulkGetCmd(), okSt, root)
	setCov85Flags(t, hOK.cmd, "ids", "BLI-1", "format", "json")
	require.NoError(t, runBulkGet(hOK.cmd, nil))
	require.Contains(t, hOK.out.String(), "BLI-1")
}

func TestPlan372G02_BulkUpdateRunAndResolveErrors(t *testing.T) {
	logger := logging.GetLoggerFromContext(context.Background())

	cmd1 := NewBulkUpdateCmd()
	cmd1.SetContext(context.Background())
	setCov85Flags(t, cmd1, "file", "x.yaml", "set", "title=a")
	require.ErrorContains(t, runBulkUpdate(cmd1, []string{"backlog_item"}), "cannot be combined")

	cmd2 := NewBulkUpdateCmd()
	cmd2.SetContext(context.Background())
	setCov85Flags(t, cmd2, "file", "x.yaml", "relaxed", "true")
	require.ErrorContains(t, runBulkUpdate(cmd2, nil), "kind is required")

	resolveCases := []struct {
		name    string
		args    []string
		kind    string
		filters []string
		want    string
	}{
		{"empty_arg", []string{""}, "", nil, "kind must be specified"},
		{"no_kind_no_filter", nil, "", nil, "kind must be specified"},
		{"infer_fail", nil, "", []string{"status=active"}, "could not infer kind"},
		{"invalid_filter", nil, "backlog_item", []string{"badfilter"}, "invalid filter format"},
		{"kind_conflict", []string{"goal"}, "goal", []string{"kind=backlog_item"}, "conflicts with kind in filter"},
	}
	for _, tc := range resolveCases {
		_, _, err := resolveBulkUpdateKindAndFilters(logger, tc.args, tc.kind, tc.filters)
		require.ErrorContains(t, err, tc.want, tc.name)
	}
	k, fm, err := resolveBulkUpdateKindAndFilters(logger, nil, "", []string{"id=bli"})
	require.NoError(t, err)
	require.Equal(t, objects.KindBacklogItem, k)
	require.Equal(t, objects.KindBacklogItem, fm[objects.FieldKeyKind])

	for _, sets := range [][]string{nil, {"badset"}, {"status=done"}, {"goal_refs=GOAL-1"}, {"created_at=now"}} {
		_, err := parseBulkUpdateSetMap(cmd1, logger, objects.KindBacklogItem, sets)
		require.Error(t, err)
	}
}

func TestPlan372G02_BulkUpdateFilterBranches(t *testing.T) {
	root, cleanup := setupTestProject(t)
	defer cleanup()

	errCmd := NewBulkUpdateCmd()
	setCov85Flags(t, errCmd, "set", "title=Updated")
	attachCov85Proc(t, errCmd, &cov85ObjStorage{listErr: errCov85Obj}, root)
	require.ErrorContains(t, runBulkUpdate(errCmd, []string{objects.KindBacklogItem}), "failed to list objects")

	emptyCmd := NewBulkUpdateCmd()
	setCov85Flags(t, emptyCmd, "set", "title=Updated")
	hEmpty := attachCov85Proc(t, emptyCmd, &cov85ObjStorage{listRes: &storage.QueryResult{}}, root)
	require.NoError(t, runBulkUpdate(emptyCmd, []string{objects.KindBacklogItem}))
	require.Contains(t, hEmpty.out.String(), "No objects found")

	logger := logging.GetLoggerFromContext(context.Background())
	sec := pkgctx.NewSystemSecurityContext()
	objs := []map[string]any{
		{objects.FieldKeyKind: objects.KindBacklogItem},
		{objects.FieldKeyID: "BLI-1"},
		{objects.FieldKeyID: "BLI-2", objects.FieldKeyKind: objects.KindBacklogItem, "legacy_unknown": "x"},
	}
	st := &cov85ObjStorage{updateErr: errCov85Obj}
	upd, mapsOut, errs := applyBulkUpdateFilterObjects(errCmd, logger, sec, st, objects.KindBacklogItem, objs, map[string]any{"title": "T"}, true)
	require.Equal(t, 1, upd)
	require.Len(t, mapsOut, 1)
	require.Len(t, errs, 2)

	upd2, _, errs2 := applyBulkUpdateFilterObjects(errCmd, logger, sec, st, objects.KindBacklogItem, objs[2:], map[string]any{"title": "T"}, false)
	require.Equal(t, 0, upd2)
	require.Len(t, errs2, 1)
	require.ErrorContains(t, finalizeBulkUpdateExecution(errCmd, cli.GetContext(errCmd), logger, st, root, objects.KindBacklogItem, "op", "lbl", 1, 0, nil, errs2, false), "failed with 1 errors")
	require.NoError(t, finalizeBulkUpdateExecution(errCmd, cli.GetContext(errCmd), logger, st, root, objects.KindBacklogItem, "op", "lbl", 0, 0, nil, nil, true))

	okCmd := NewBulkUpdateCmd()
	setCov85Flags(t, okCmd, "set", "title=Updated")
	okSt := &cov85ObjStorage{listRes: &storage.QueryResult{Objects: objs[2:]}}
	hOK := attachCov85Proc(t, okCmd, okSt, root)
	require.NoError(t, runBulkUpdate(okCmd, []string{objects.KindBacklogItem}))
	require.Contains(t, hOK.out.String(), "Success:  1")
}

func TestPlan372G02_BulkUpdateFromFileBranches(t *testing.T) {
	root, cleanup := setupTestProject(t)
	defer cleanup()

	badCmd := NewBulkUpdateCmd()
	setCov85Flags(t, badCmd, "file", filepath.Join(root, "missing.yaml"))
	attachCov85Proc(t, badCmd, &cov85ObjStorage{}, root)
	require.ErrorContains(t, runBulkUpdate(badCmd, []string{objects.KindBacklogItem}), "failed to read file")

	badYAML := filepath.Join(root, "bad.yaml")
	require.NoError(t, fileutil.WriteFile(badYAML, []byte(":::not_yaml"), paths.FilePerm600))
	setCov85Flags(t, badCmd, "file", badYAML)
	require.ErrorContains(t, runBulkUpdate(badCmd, []string{objects.KindBacklogItem}), "failed to parse YAML")

	emptyYAML := filepath.Join(root, "empty.yaml")
	require.NoError(t, fileutil.WriteFile(emptyYAML, []byte("[]\n"), paths.FilePerm600))
	hEmpty := attachCov85Proc(t, badCmd, &cov85ObjStorage{}, root)
	setCov85Flags(t, badCmd, "file", emptyYAML)
	require.NoError(t, runBulkUpdate(badCmd, []string{objects.KindBacklogItem}))
	require.Contains(t, hEmpty.out.String(), "No entries in file")

	entriesYAML := filepath.Join(root, "entries.yaml")
	content := "- id: \"\"\n  updates:\n    title: a\n- id: BLI-1\n- id: BLI-404\n  updates:\n    title: a\n- id: GOAL-1\n  updates:\n    title: a\n- id: BLI-2\n  unset:\n    - description\n  updates:\n    title: New\n    priority: <UNSET>\n"
	require.NoError(t, fileutil.WriteFile(entriesYAML, []byte(content), paths.FilePerm600))

	st := &cov85ObjStorage{
		objs: map[string]map[string]any{
			"GOAL-1": {objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal},
			"BLI-2":  {objects.FieldKeyID: "BLI-2", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Old"},
		},
		updateErr: errCov85Obj,
	}
	cmdDry := NewBulkUpdateCmd()
	setCov85Flags(t, cmdDry, "file", entriesYAML, "dry-run", "true")
	attachCov85Proc(t, cmdDry, st, root)
	require.ErrorContains(t, runBulkUpdate(cmdDry, []string{objects.KindBacklogItem}), "failed with 4 errors")

	entriesOK := filepath.Join(root, "ok.yaml")
	require.NoError(t, fileutil.WriteFile(entriesOK, []byte("- id: BLI-2\n  updates:\n    title: New\n"), paths.FilePerm600))
	cmdFailUpd := NewBulkUpdateCmd()
	setCov85Flags(t, cmdFailUpd, "file", entriesOK)
	attachCov85Proc(t, cmdFailUpd, st, root)
	require.ErrorContains(t, runBulkUpdate(cmdFailUpd, []string{objects.KindBacklogItem}), "failed with 1 errors")

	st.updateErr = nil
	cmdOK := NewBulkUpdateCmd()
	setCov85Flags(t, cmdOK, "file", entriesOK)
	hFileOK := attachCov85Proc(t, cmdOK, st, root)
	require.NoError(t, runBulkUpdate(cmdOK, []string{objects.KindBacklogItem}))
	require.Contains(t, hFileOK.out.String(), "Success:  1")
}

func TestPlan372G02_BulkUpdateSuccessPaths(t *testing.T) {
	root, cleanup := setupTestProject(t)
	defer cleanup()

	bli := map[string]any{objects.FieldKeyID: "BLI-2", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Old"}
	st := &cov85ObjStorage{
		objs:    map[string]map[string]any{"BLI-2": bli},
		listRes: &storage.QueryResult{Objects: []map[string]any{bli}},
	}
	filterCmd := NewBulkUpdateCmd()
	setCov85Flags(t, filterCmd, "set", "title=New", "relaxed", "true")
	hFilter := attachCov85Proc(t, filterCmd, st, root)
	require.NoError(t, runBulkUpdate(filterCmd, []string{objects.KindBacklogItem}))
	require.Contains(t, hFilter.out.String(), "Success:  1")

	entriesOK := filepath.Join(root, "ok.yaml")
	require.NoError(t, fileutil.WriteFile(entriesOK, []byte("- id: BLI-2\n  updates:\n    title: Newer\n"), paths.FilePerm600))
	fileCmd := NewBulkUpdateCmd()
	setCov85Flags(t, fileCmd, "file", entriesOK)
	hFile := attachCov85Proc(t, fileCmd, st, root)
	require.NoError(t, runBulkUpdate(fileCmd, []string{objects.KindBacklogItem}))
	require.Contains(t, hFile.out.String(), "Success:  1")

	logger := logging.GetLoggerFromContext(context.Background())
	sec := pkgctx.NewSystemSecurityContext()
	for _, upd := range []map[string]any{{"status": "done"}, {"goal_refs": "GOAL-1"}, {"created_at": "now"}} {
		_, _, _, gerr := prepareBulkUpdateFileEntry(fileCmd, logger, sec, st, objects.KindBacklogItem, bulkUpdateFileEntry{ID: "BLI-2", Updates: upd})
		require.Error(t, gerr)
	}
}

func TestPlan372G02_CountCommandBranches(t *testing.T) {
	root, cleanup := setupTestProject(t)
	defer cleanup()

	st := &p372G02Storage{cov85ObjStorage: &cov85ObjStorage{listRes: &storage.QueryResult{Meta: map[string]any{"total_count": 2}}}, countByKind: map[string]int{objects.KindBacklogItem: 2}}
	badFlagCmd := newCov85BareCmd("json", nil, nil)
	attachCov85Proc(t, badFlagCmd, st, root)
	require.Error(t, runCount(badFlagCmd, nil))

	for _, tc := range []struct {
		args  []string
		flags []string
		want  string
	}{
		{[]string{"bad_kind_xyz"}, nil, "unknown"},
		{[]string{"backlog_item,bad_kind_xyz"}, nil, "unknown"},
		{[]string{"backlog_item"}, []string{"filter", "badfilter"}, ""},
		{[]string{"backlog_item"}, []string{"filter", "nonexistent_field_xyz=1"}, ""},
	} {
		cmd := NewCountCmd()
		setCov85Flags(t, cmd, tc.flags...)
		attachCov85Proc(t, cmd, st, root)
		err := runCount(cmd, tc.args)
		require.Error(t, err)
		if tc.want != "" {
			require.ErrorContains(t, err, tc.want)
		}
	}

	for _, tc := range []struct {
		args  []string
		flags []string
	}{
		{nil, []string{"kind", "backlog_item"}},
		{nil, nil},
		{[]string{"backlog_item,goal"}, nil},
		{[]string{"backlog_item"}, []string{"group-by", "status"}},
	} {
		cmd := NewCountCmd()
		setCov85Flags(t, cmd, tc.flags...)
		attachCov85Proc(t, cmd, st, root)
		require.NoError(t, runCount(cmd, tc.args))
	}

	hOut := attachCov85Proc(t, NewCountCmd(), st, root)
	require.NoError(t, outputAllKindsCount(hOut.cmd, map[string]int{"a": 1}, "text", "note", NamespaceQueryScope{}))
	require.Contains(t, hOut.out.String(), "Total objects: 1")
}

func TestPlan372G02_CountHelpersBranches(t *testing.T) {
	root, cleanup := setupTestProject(t)
	defer cleanup()

	st := &p372G02Storage{
		cov85ObjStorage: &cov85ObjStorage{listErr: errCov85Obj},
		countErr:        map[string]error{objects.KindGoal: errCov85Obj},
	}
	cmd := NewCountCmd()
	h := attachCov85Proc(t, cmd, st, root)

	require.ErrorContains(t, countAllKinds(cmd, h.proc, nil, "status", false, NamespaceQueryScope{}), "--group-by can only be used")
	require.NoError(t, countAllKinds(cmd, h.proc, nil, "kind", true, NamespaceQueryScope{}))
	require.NoError(t, countMultipleKinds(cmd, h.proc, []string{objects.KindGoal, objects.KindBacklogItem}, nil, false, NamespaceQueryScope{}))
	require.Error(t, countSingleKindWithGrouping(cmd, h.proc, objects.KindBacklogItem, nil, "status", NamespaceQueryScope{}))
	require.Error(t, countSingleKindWithoutGrouping(cmd, h.proc, objects.KindGoal, nil, NamespaceQueryScope{}))

	_, err := countSingleKind(h.proc, objects.KindBacklogItem, nil, true)
	require.Error(t, err)
	st.listErr = nil
	st.listRes = &storage.QueryResult{Objects: []map[string]any{{"id": "1"}}}
	n, err := countSingleKind(h.proc, objects.KindBacklogItem, nil, true)
	require.NoError(t, err)
	require.Equal(t, 1, n)

	require.Equal(t, hvInventoryRollup{}, rollupHighVolumeInventory(nil))
	require.Equal(t, 0, countProcessDirYAMLFiles("", objects.KindBacklogItem))
	bliDir := filepath.Join(root, paths.ProcessDir, objects.GetDirectoryFromKind(objects.KindBacklogItem))
	require.NoError(t, fileutil.MkdirAll(bliDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(bliDir, "a.yaml"), []byte("id: A\n"), paths.FilePerm600))
	require.GreaterOrEqual(t, countProcessDirYAMLFiles(root, objects.KindBacklogItem), 1)

	many := make([]string, 85)
	meta := buildAllKindsCountMeta(NamespaceQueryScope{}, true, 90, many, []string{"goal"}, 0, true, hvInventoryRollup{})
	require.Equal(t, "elevated_includes_internal", meta["visibility_scope"])
	require.NotNil(t, meta["skipped_internal_kinds_sample"])
	require.NotNil(t, meta["kinds_skipped_on_count_error"])
}

func TestPlan372G02_CreateInteractiveAndDefaults(t *testing.T) {
	root, cleanup := setupTestProject(t)
	defer cleanup()

	require.Equal(t, []string{"-c", `vi "$1"`, "--", "f.yaml"}, buildInteractiveEditorShellArgs("", "f.yaml"))
	require.Equal(t, []string{"-c", `nano "$1"`, "--", "f.yaml"}, buildInteractiveEditorShellArgs("nano", "f.yaml"))

	st := &cov85ObjStorage{
		objs: map[string]map[string]any{
			"SCN-1": {"objects": map[string]any{"scenarios": []any{map[string]any{"title": "FromScn", "existing": "No"}}}},
			"SCN-2": {"objects": map[string]any{"policies": []any{"not-a-map"}}},
			"SCN-3": {"no_objects": true},
		},
	}
	cmd := NewCreateCmd()
	h := attachCov85Proc(t, cmd, st, root)

	dst := map[string]any{"existing": "Keep"}
	loadInteractiveScenarioDefaults(cmd, "scenario", "SCN-MISSING", dst, h.proc)
	loadInteractiveScenarioDefaults(cmd, "scenario", "SCN-3", dst, h.proc)
	loadInteractiveScenarioDefaults(cmd, "policy", "SCN-2", dst, h.proc)
	loadInteractiveScenarioDefaults(cmd, "scenario", "SCN-1", dst, h.proc)
	require.Equal(t, "FromScn", dst["title"])
	require.Equal(t, "Keep", dst["existing"])

	cmd.SetIn(strings.NewReader("\n"))
	require.ErrorContains(t, runInteractiveWizard(cmd, "unknown_kind_xyz", map[string]any{}, h.proc), "failed to generate template")

	t.Setenv("EDITOR", "false")
	cmd.SetIn(strings.NewReader("SCN-1\n"))
	require.ErrorContains(t, runInteractiveWizard(cmd, objects.KindBacklogItem, map[string]any{}, h.proc), "editor exited with error")

	t.Setenv("EDITOR", "true")
	cmd.SetIn(strings.NewReader("\n"))
	wizardData := map[string]any{"title": "{title}"}
	require.NoError(t, runInteractiveWizard(cmd, objects.KindBacklogItem, wizardData, h.proc))

	t.Setenv("EDITOR", "printf ': [broken' >")
	cmd.SetIn(strings.NewReader(""))
	require.ErrorContains(t, runInteractiveWizard(cmd, objects.KindBacklogItem, map[string]any{}, h.proc), "invalid YAML in editor")
}

func TestPlan372G02_CreateRunErrors(t *testing.T) {
	root, cleanup := setupTestProject(t)
	defer cleanup()

	cmd := NewCreateCmd()
	attachCov85Proc(t, cmd, &cov85ObjStorage{}, root)
	require.Error(t, runCreate(cmd, nil))

	bareCmd := newCov85BareCmd("json", nil, []string{"file"})
	attachCov85Proc(t, bareCmd, &cov85ObjStorage{}, root)
	fPath := filepath.Join(root, "obj.yaml")
	require.NoError(t, fileutil.WriteFile(fPath, []byte("title: Hi\n"), paths.FilePerm600))
	setCov85Flags(t, bareCmd, "file", fPath)
	require.Error(t, runCreate(bareCmd, []string{objects.KindBacklogItem}))

	cmdFile := NewCreateCmd()
	setCov85Flags(t, cmdFile, "file", filepath.Join(root, "missing.yaml"))
	attachCov85Proc(t, cmdFile, &cov85ObjStorage{}, root)
	require.Error(t, runCreate(cmdFile, []string{objects.KindBacklogItem}))

	statusFile := filepath.Join(root, "status.yaml")
	require.NoError(t, fileutil.WriteFile(statusFile, []byte("title: T\nstatus: completed\n"), paths.FilePerm600))
	cmdStatus := NewCreateCmd()
	setCov85Flags(t, cmdStatus, "file", statusFile)
	attachCov85Proc(t, cmdStatus, &cov85ObjStorage{}, root)
	require.Error(t, runCreate(cmdStatus, []string{objects.KindBacklogItem}))
}

func TestPlan372G02_DynamicTestHelpers(t *testing.T) {
	for _, tc := range []struct {
		kind, prefix, status string
	}{
		{pplanKindBacklogItem, "BLI", objectStatusExploring},
		{"goal", "GOAL", objectStatusActive},
		{"criteria", "CRIT", objects.ObjectStatusAwaitingVerification},
		{"requirement", "REQ", objects.ObjectStatusProposed},
		{"other", "TEST", objectStatusActive},
	} {
		require.Equal(t, tc.prefix, getPrefixForKind(tc.kind))
		require.Equal(t, tc.status, getInitialStatus(tc.kind))
		require.True(t, strings.HasPrefix(generateTestID(tc.kind), tc.prefix+"-"))
	}

	require.Equal(t, "", casLeaveStatus(objectStatusExploring))
	require.Equal(t, "", casLeaveStatus(objectStatusNotStarted))
	require.Equal(t, "", casLeaveStatus(objects.ObjectStatusAwaitingVerification))
	require.Equal(t, "", casLeaveStatus(""))
	require.Equal(t, objectStatusActive, casLeaveStatus(objectStatusActive))

	st := &cov85ObjStorage{
		failReads: 1,
		objs:      map[string]map[string]any{"BLI-1": {objects.FieldKeyID: "BLI-1"}},
	}
	obj, err := readTestObjectWithRetry(st, pkgctx.NewSystemSecurityContext(), "BLI-1")
	require.NoError(t, err)
	require.Equal(t, "BLI-1", obj[objects.FieldKeyID])
}
