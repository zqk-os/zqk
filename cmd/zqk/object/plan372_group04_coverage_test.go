package object

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errP372Writer struct{}

func (errP372Writer) Write([]byte) (int, error) { return 0, errCov85Obj }

type p372G04Storage struct {
	*cov85ObjStorage
	listFn       func(storage.ListFilter) (*storage.QueryResult, error)
	neighborsRes []map[string]any
	neighborsErr error
}

func (s *p372G04Storage) List(ctx context.Context, sec *pkgctx.SecurityContext, stCtx *wave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(filter)
	}
	return s.cov85ObjStorage.List(ctx, sec, stCtx, filter)
}

func (s *p372G04Storage) GetNeighbors(_ context.Context, _ *pkgctx.SecurityContext, _, _ string) ([]map[string]any, error) {
	if s.neighborsErr != nil {
		return nil, s.neighborsErr
	}
	return s.neighborsRes, nil
}

func wireP372Cmd(t *testing.T, cmd *cobra.Command, st storage.ObjectStorageProvider, root, format string) *bytes.Buffer {
	t.Helper()
	if cmd.Flags().Lookup("format") == nil {
		cmd.Flags().String("format", format, "")
	}
	if format != "" {
		require.NoError(t, cmd.Flags().Set("format", format))
	}
	return attachCov85Proc(t, cmd, st, root).out
}

func assertP372Result(t *testing.T, err error, wantErr bool, out, wantSub string) {
	t.Helper()
	if wantErr {
		require.Error(t, err)
		return
	}
	require.NoError(t, err)
	if wantSub != "" {
		assert.Contains(t, out, wantSub)
	}
}

func TestPlan372G04_NeighborsFormatsAndErrors(t *testing.T) {
	t.Parallel()
	sample := []map[string]any{{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: pplanKindBacklogItem, objects.FieldKeyTitle: "Neighbor"}}
	cases := []struct {
		name, dir, format, wantOut string
		nbrErr                     error
		wantErr                    bool
	}{
		{name: "empty_dir_json", dir: "", format: "json", wantOut: "BLI-1"},
		{name: "outgoing_jsonl", dir: "outgoing", format: "jsonl", wantOut: "BLI-1"},
		{name: "incoming_yaml", dir: "incoming", format: "yaml", wantOut: "BLI-1"},
		{name: "both_table", dir: "both", format: "table", wantOut: "BLI-1"},
		{name: "default_format", dir: "both", format: "", wantOut: "BLI-1"},
		{name: "invalid_dir", dir: "sideways", format: "json", wantErr: true},
		{name: "storage_error", dir: "both", format: "json", nbrErr: errCov85Obj, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := &p372G04Storage{cov85ObjStorage: &cov85ObjStorage{}, neighborsRes: sample, neighborsErr: tc.nbrErr}
			cmd := NewNeighborsCmd()
			if cmd.Flags().Lookup("direction") == nil {
				cmd.Flags().String("direction", "", "")
			}
			require.NoError(t, cmd.Flags().Set("direction", tc.dir))
			out := wireP372Cmd(t, cmd, st, t.TempDir(), tc.format)
			assertP372Result(t, runNeighbors(cmd, []string{"GOAL-1"}), tc.wantErr, out.String(), tc.wantOut)
		})
	}
}

func TestPlan372G04_ExpandObjectIDArgs(t *testing.T) {
	t.Parallel()
	cmdNoFlag := &cobra.Command{Use: "test"}
	cmdUnchanged := &cobra.Command{Use: "test"}
	cmdUnchanged.Flags().String("ids", "", "")
	cmdChanged := &cobra.Command{Use: "test"}
	cmdChanged.Flags().String("ids", "", "")
	require.NoError(t, cmdChanged.Flags().Set("ids", "BLI-3,BLI-4"))
	cmdBadType := &cobra.Command{Use: "test"}
	cmdBadType.Flags().Int("ids", 0, "")
	require.NoError(t, cmdBadType.Flags().Set("ids", "7"))

	cases := []struct {
		name string
		cmd  *cobra.Command
		args []string
		want []string
	}{
		{name: "nil_cmd", cmd: nil, args: []string{"BLI-1,BLI-2"}, want: []string{"BLI-1", "BLI-2"}},
		{name: "no_ids_flag", cmd: cmdNoFlag, args: []string{"BLI-1"}, want: []string{"BLI-1"}},
		{name: "unchanged_ids_flag", cmd: cmdUnchanged, args: []string{"BLI-1"}, want: []string{"BLI-1"}},
		{name: "changed_ids_flag", cmd: cmdChanged, args: []string{"BLI-1"}, want: []string{"BLI-1", "BLI-3", "BLI-4"}},
		{name: "non_string_ids_flag", cmd: cmdBadType, args: []string{"BLI-1"}, want: []string{"BLI-1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, expandObjectIDArgs(tc.cmd, tc.args))
		})
	}
}

func TestPlan372G04_ObjectTestEnvironmentRoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	absRoot, err := setupObjectTestEnvironmentRoot(dir)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(absRoot, paths.ConfigDir, paths.ZqkTestConfigFileName))
	assert.DirExists(t, filepath.Join(absRoot, paths.ProcessInternalObjectSpecsDir))

	blockingFile := filepath.Join(dir, "blocker")
	require.NoError(t, fileutil.WriteSecureFile(blockingFile, []byte("x")))
	_, err = setupObjectTestEnvironmentRoot(blockingFile)
	require.Error(t, err)
	require.Error(t, writeMinimalTestSettingsYAMLObject(blockingFile))

	cfgBlockerDir := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(cfgBlockerDir, paths.ConfigDir), []byte("x")))
	_, err = setupObjectTestEnvironmentRoot(cfgBlockerDir)
	require.Error(t, err)
}

func TestPlan372G04_PPlanWithoutAlias(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, drop    string
		aliases, want []string
	}{
		{name: "empty", aliases: nil, drop: "plan", want: nil},
		{name: "drop_only", aliases: []string{"plan"}, drop: "plan", want: nil},
		{name: "drop_one", aliases: []string{"plan", "pp"}, drop: "plan", want: []string{"pp"}},
		{name: "keep_all", aliases: []string{"pp"}, drop: "other", want: []string{"pp"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, withoutAlias(tc.aliases, tc.drop))
		})
	}
	assert.Contains(t, NewPPlanCmd().Aliases, "plan")
	assert.NotContains(t, NewRootPPlanCmd().Aliases, "plan")
}

func pplanTestListFn(planID string, ao any, item map[string]any, planErr, itemErr error) func(storage.ListFilter) (*storage.QueryResult, error) {
	return func(f storage.ListFilter) (*storage.QueryResult, error) {
		if f.Kind == pplanKindPriorityPlan {
			if planErr != nil {
				return nil, planErr
			}
			if planID == "" {
				return &storage.QueryResult{}, nil
			}
			return &storage.QueryResult{Objects: []map[string]any{{
				objects.FieldKeyID:    planID,
				pplanFieldStatus:      pplanStatusInProgress,
				pplanFieldActiveOrder: ao,
				pplanFieldPlanDate:    "2026-01-01",
			}}}, nil
		}
		if itemErr != nil {
			return nil, itemErr
		}
		return &storage.QueryResult{Objects: []map[string]any{item}}, nil
	}
}

func runP372FindPlanCase(t *testing.T, listFn func(storage.ListFilter) (*storage.QueryResult, error), wantID string, wantOrder *int, wantErr bool) {
	t.Helper()
	st := &p372G04Storage{cov85ObjStorage: &cov85ObjStorage{}, listFn: listFn}
	got, err := findCurrentPriorityPlan(context.Background(), st)
	assertP372Result(t, err, wantErr, "", "")
	if !wantErr {
		assert.Equal(t, wantID, got.ID)
		assert.Equal(t, wantOrder, got.ActiveOrder)
	}
}

func TestPlan372G04_FindCurrentPriorityPlan_InProgress(t *testing.T) {
	t.Parallel()
	aoInt, aoFloat, one := 2, float64(1), 1
	cases := []struct {
		name      string
		listFn    func(storage.ListFilter) (*storage.QueryResult, error)
		wantID    string
		wantOrder *int
		wantErr   bool
	}{
		{name: "query_error", listFn: pplanTestListFn("", nil, nil, errCov85Obj, nil), wantErr: true},
		{name: "int_order", listFn: pplanTestListFn("PRI-1", aoInt, nil, nil, nil), wantID: "PRI-1", wantOrder: &aoInt},
		{name: "float_order", listFn: pplanTestListFn("PRI-2", aoFloat, nil, nil, nil), wantID: "PRI-2", wantOrder: &one},
		{name: "no_plans_found", listFn: pplanTestListFn("", nil, nil, nil, nil), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runP372FindPlanCase(t, tc.listFn, tc.wantID, tc.wantOrder, tc.wantErr)
		})
	}
}

func TestPlan372G04_FindCurrentPriorityPlan_ActiveFallback(t *testing.T) {
	t.Parallel()
	one := 1
	activeFn := func(objs []map[string]any, activeErr error) func(storage.ListFilter) (*storage.QueryResult, error) {
		return func(f storage.ListFilter) (*storage.QueryResult, error) {
			if f.Filters[pplanFieldStatus] == pplanStatusInProgress {
				return &storage.QueryResult{}, nil
			}
			if activeErr != nil {
				return nil, activeErr
			}
			return &storage.QueryResult{Objects: objs}, nil
		}
	}
	cases := []struct {
		name    string
		listFn  func(storage.ListFilter) (*storage.QueryResult, error)
		wantID  string
		wantErr bool
	}{
		{name: "active_query_error", listFn: activeFn(nil, errCov85Obj), wantErr: true},
		{name: "active_invalid_no_id", listFn: activeFn([]map[string]any{{pplanFieldStatus: pplanStatusActive}}, nil), wantErr: true},
		{
			name: "active_sorted",
			listFn: activeFn([]map[string]any{
				{objects.FieldKeyID: "PRI-B", pplanFieldStatus: pplanStatusActive, pplanFieldActiveOrder: 5},
				{objects.FieldKeyID: "PRI-A", pplanFieldStatus: pplanStatusActive, pplanFieldActiveOrder: 1},
			}, nil),
			wantID: "PRI-A",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runP372FindPlanCase(t, tc.listFn, tc.wantID, &one, tc.wantErr)
		})
	}
}

func TestPlan372G04_PPlanCurrentBranches(t *testing.T) {
	t.Parallel()
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteSecureFile(blocker, []byte("x")))
	badRootCmd := NewPPlanCurrentCmd()
	badRootCmd.SetContext(context.Background())
	cli.SetContext(badRootCmd, cli.ContextForProjectRoot(blocker))
	require.Error(t, runPPlanCurrent(badRootCmd, nil))

	item := map[string]any{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: pplanKindBacklogItem, objects.FieldKeyTitle: "Item"}
	cases := []struct {
		name, format, filter, sortBy string
		listFn                       func(storage.ListFilter) (*storage.QueryResult, error)
		wantErr                      bool
	}{
		{name: "plan_err", format: "json", listFn: pplanTestListFn("", nil, nil, errCov85Obj, nil), wantErr: true},
		{name: "bad_filter", format: "json", filter: "badfilter", listFn: pplanTestListFn("PRI-1", 1, item, nil, nil), wantErr: true},
		{name: "list_items_err", format: "json", listFn: pplanTestListFn("PRI-1", 1, item, nil, errCov85Obj), wantErr: true},
		{name: "json_filter_sort", format: "json", filter: "status=planned", sortBy: "id", listFn: pplanTestListFn("PRI-1", 1, item, nil, nil)},
		{name: "table_default", format: "table", listFn: pplanTestListFn("PRI-1", 1, item, nil, nil)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := &p372G04Storage{cov85ObjStorage: &cov85ObjStorage{}, listFn: tc.listFn}
			cmd := NewPPlanCurrentCmd()
			if tc.filter != "" {
				require.NoError(t, cmd.Flags().Set("filter", tc.filter))
			}
			if tc.sortBy != "" {
				require.NoError(t, cmd.Flags().Set("sort-by", tc.sortBy))
			}
			out := wireP372Cmd(t, cmd, st, t.TempDir(), tc.format)
			assertP372Result(t, runPPlanCurrent(cmd, nil), tc.wantErr, out.String(), "BLI-1")
		})
	}
}

func TestPlan372G04_RootFieldsBranches(t *testing.T) {
	t.Parallel()
	doerSec := &pkgctx.SecurityContext{AccountID: "ACC-DOER", Roles: []string{"doer"}}
	cases := []struct {
		name                string
		listKinds, allKinds bool
		sec                 *pkgctx.SecurityContext
		root, format        string
		wantOut             string
		wantErr             bool
	}{
		{name: "bogus_format_fallback", listKinds: true, format: "bogus", wantOut: "Kinds (discovery_lane="},
		{name: "missing_list_kinds", listKinds: false, format: "table", wantErr: true},
		{name: "table_seat_scoped", listKinds: true, allKinds: false, sec: doerSec, format: "table", wantOut: "Kinds (discovery_lane="},
		{name: "json_all_kinds", listKinds: true, allKinds: true, format: objectFormatJSON, wantOut: "discovery_lane"},
		{name: "yaml_all_kinds_empty_root", listKinds: true, allKinds: true, root: "", format: objectFormatYAML, wantOut: "discovery_lane"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := &p372G04Storage{cov85ObjStorage: &cov85ObjStorage{}}
			cmd := NewObjectRootFieldsCmd()
			if tc.listKinds {
				require.NoError(t, cmd.Flags().Set("list-kinds", "true"))
			}
			if tc.allKinds {
				require.NoError(t, cmd.Flags().Set(FlagAllKinds, "true"))
			}
			root := tc.root
			if tc.name != "yaml_all_kinds_empty_root" {
				root = t.TempDir()
			}
			out := wireP372Cmd(t, cmd, st, root, tc.format)
			if tc.sec != nil {
				cmd.SetContext(pkgctx.WithSecurityContext(cmd.Context(), tc.sec))
			}
			assertP372Result(t, runObjectRootFields(cmd, nil), tc.wantErr, out.String(), tc.wantOut)
		})
	}
	cmd := newCov85BareCmd("table", nil, nil)
	out := wireP372Cmd(t, cmd, &cov85ObjStorage{}, t.TempDir(), "table")
	require.Error(t, runObjectRootFields(cmd, nil))
	require.NoError(t, outputKindsTable(cmd, []string{pplanKindBacklogItem}, authcred.DiscoveryLane("doer"), false))
	assert.Contains(t, out.String(), "--all-kinds")

	repoCmd := NewObjectRootFieldsCmd()
	require.NoError(t, repoCmd.Flags().Set("list-kinds", "true"))
	wireP372Cmd(t, repoCmd, &cov85ObjStorage{}, "/tmp/wt-plan372-g04", objectFormatJSON)
	repoCmd.SetOut(errP372Writer{})
	repoCmd.SetContext(pkgctx.WithCommandOutputWriter(repoCmd.Context(), errP372Writer{}))
	require.Error(t, runObjectRootFields(repoCmd, nil))
}

func TestPlan372G04_ShowSingletonOrFirstObject(t *testing.T) {
	t.Parallel()
	doerSec := &pkgctx.SecurityContext{AccountID: "ACC-DOER", Roles: []string{"doer"}}
	cases := []struct {
		name    string
		args    []string
		st      *cov85ObjStorage
		sec     *pkgctx.SecurityContext
		wantErr bool
		wantOut string
	}{
		{name: "list_error", st: &cov85ObjStorage{listErr: errCov85Obj}, wantErr: true},
		{name: "empty_list", st: &cov85ObjStorage{listRes: &storage.QueryResult{}}, wantErr: true},
		{name: "missing_id", st: &cov85ObjStorage{listRes: &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyTitle: "x"}}}}, wantErr: true},
		{name: "read_error", args: []string{"VIS-1"}, st: &cov85ObjStorage{readErr: errCov85Obj, failReads: 1}, wantErr: true},
		{
			name: "first_object_with_acl",
			sec:  doerSec,
			st: &cov85ObjStorage{
				listRes: &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "VIS-1"}}},
				objs:    map[string]map[string]any{"VIS-1": {objects.FieldKeyID: "VIS-1", objects.FieldKeyKind: "vision", objects.FieldKeyTitle: "V"}},
			},
			wantOut: "VIS-1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := newCov85BareCmd(objectFormatJSON, nil, nil)
			h := attachCov85Proc(t, cmd, tc.st, t.TempDir())
			if tc.sec != nil {
				cmd.SetContext(pkgctx.WithSecurityContext(cmd.Context(), tc.sec))
				var err error
				h.proc, err = cli.NewProcessor(cmd)
				require.NoError(t, err)
			}
			err := showSingletonOrFirstObject(cmd, h.proc, tc.args, "vision", "vision", "visions")
			assertP372Result(t, err, tc.wantErr, h.out.String(), tc.wantOut)
		})
	}
}
