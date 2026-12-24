package internal

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type queryCtxAlias = pkgctx.StorageContext

type stubInternalStorage struct {
	storage.ObjectStorageProvider
	listResult     *storage.QueryResult
	listErr        error
	countErr       error
	bulkCreateErr  error
	bulkUpdateErr  error
	bulkDeleteErr  error
	deleteErr      error
	readObj        map[string]any
	readErr        error
	bulkDeleteSeen bool
}

func (s *stubInternalStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *queryCtxAlias, _ storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.listResult != nil {
		cp := &storage.QueryResult{
			Objects: append([]map[string]any{}, s.listResult.Objects...),
			Meta:    map[string]any{},
		}
		for k, v := range s.listResult.Meta {
			cp.Meta[k] = v
		}
		return cp, nil
	}
	return &storage.QueryResult{Objects: []map[string]any{}, Meta: map[string]any{}}, nil
}

func (s *stubInternalStorage) BulkDelete(_ context.Context, _ *pkgctx.SecurityContext, _ []string, _ bool) (*storage.BulkResult, error) {
	s.bulkDeleteSeen = true
	if s.bulkDeleteErr != nil {
		return nil, s.bulkDeleteErr
	}
	return &storage.BulkResult{}, nil
}

func (s *stubInternalStorage) Count(_ context.Context, _ *pkgctx.SecurityContext, _ storage.ListFilter) (int, error) {
	if s.countErr != nil {
		return 0, s.countErr
	}
	return 0, nil
}

func (s *stubInternalStorage) BulkCreate(_ context.Context, _ *pkgctx.SecurityContext, _ []map[string]any) (*storage.BulkResult, error) {
	if s.bulkCreateErr != nil {
		return nil, s.bulkCreateErr
	}
	return &storage.BulkResult{}, nil
}

func (s *stubInternalStorage) BulkUpdate(_ context.Context, _ *pkgctx.SecurityContext, _ []storage.BulkUpdateItem) (*storage.BulkResult, error) {
	if s.bulkUpdateErr != nil {
		return nil, s.bulkUpdateErr
	}
	return &storage.BulkResult{}, nil
}

func (s *stubInternalStorage) Delete(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ bool) error {
	return s.deleteErr
}

func (s *stubInternalStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	if s.readObj != nil {
		return s.readObj, nil
	}
	return map[string]any{}, nil
}

type failingWriter struct{}

func (failingWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("write failed")
}

func writeTestYAMLFile(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm750); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := fileutil.WriteFile(path, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func setFlagValue(t *testing.T, cmd *cobra.Command, name, value string) {
	t.Helper()
	if err := cmd.Flags().Set(name, value); err != nil {
		t.Fatalf("set flag %s=%s: %v", name, value, err)
	}
}

func newProcessorForStub(t *testing.T, root string, sp storage.ObjectStorageProvider, format cli.OutputFormat) (*cobra.Command, *cli.Processor) {
	t.Helper()
	cmd := NewInternalListCmd()
	wireCommandWithStub(t, cmd, root, sp, format)
	proc, err := newInternalProcessor(cmd)
	if err != nil {
		t.Fatalf("newInternalProcessor failed: %v", err)
	}
	return cmd, proc
}

func wireCommandWithStub(t *testing.T, cmd *cobra.Command, root string, sp storage.ObjectStorageProvider, format cli.OutputFormat) *bytes.Buffer {
	t.Helper()
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmdCtx := pkgctx.NewSystemContext()
	cmdCtx = pkgctx.WithCommandOutputWriter(cmdCtx, out)
	cmd.SetContext(cli.WithStorageProvider(cmdCtx, sp))
	cliCtx := cli.ContextForProjectRoot(root)
	cliCtx.Format = format
	cli.SetContext(cmd, cliCtx)
	return out
}

func TestListObjectSpecs_StorageAndFileBoundaries(t *testing.T) {
	root := t.TempDir()
	emptyRes, err := ScanObjectSpecsFromFiles(root)
	if err != nil || len(emptyRes.Objects) != 0 {
		t.Fatalf("missing specs dir failed: res=%+v err=%v", emptyRes, err)
	}

	specsDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	longDesc := strings.Repeat("a", 95) + "\n  second line"
	writeTestYAMLFile(t, filepath.Join(specsDir, "built-in", "builtin_spec.yaml"),
		"ontology: builtin_obj\nschema_version: '1.0'\nvisibility: public\ndescription: |\n  "+longDesc+"\n")
	writeTestYAMLFile(t, filepath.Join(specsDir, "internal_spec.yaml"),
		"ontology: internal_obj\nvisibility: internal\ndescription: Internal summary\n")
	writeTestYAMLFile(t, filepath.Join(specsDir, "public_spec.yml"),
		"ontology: public_obj\nvisibility: public\n")
	writeTestYAMLFile(t, filepath.Join(specsDir, "_hidden.yaml"), "ontology: hidden\n")
	writeTestYAMLFile(t, filepath.Join(specsDir, "notes.txt"), "not yaml")
	writeTestYAMLFile(t, filepath.Join(specsDir, "malformed.yaml"), ":::\t[bad")
	writeTestYAMLFile(t, filepath.Join(specsDir, "no_ontology.yaml"), "visibility: public\n")

	spEmpty := &stubInternalStorage{}
	cmd, proc := newProcessorForStub(t, root, spEmpty, cli.FormatJSON)

	resAll, err := listObjectSpecsForAll(cmd, proc, spEmpty, root, false, false, true)
	if err != nil || len(resAll.Objects) != 3 {
		t.Fatalf("file fallback all specs: got=%d err=%v", len(resAll.Objects), err)
	}
	resBuiltIn, err := listObjectSpecsForAll(cmd, proc, spEmpty, root, true, false, false)
	if err != nil || len(resBuiltIn.Objects) != 1 {
		t.Fatalf("file fallback built-in specs: got=%d err=%v", len(resBuiltIn.Objects), err)
	}
	resInternal, err := listObjectSpecsForAll(cmd, proc, spEmpty, root, false, true, false)
	if err != nil || len(resInternal.Objects) != 1 {
		t.Fatalf("file fallback internal specs: got=%d err=%v", len(resInternal.Objects), err)
	}

	spGraph := &stubInternalStorage{
		listResult: &storage.QueryResult{
			Objects: []map[string]any{
				{objects.FieldKeyID: "s1", objects.FieldKeyKind: internalKindObjectSpec, objects.FieldKeyMetadata: map[string]any{"built_in": true}},
				{objects.FieldKeyID: "s2", objects.FieldKeyKind: internalKindObjectSpec},
			},
			Meta: map[string]any{},
		},
	}
	for _, tc := range []struct {
		builtIn, internal, all bool
		want                   int
	}{
		{false, false, true, 2},
		{true, false, false, 1},
		{false, true, false, 2},
		{false, false, false, 2},
	} {
		got, gerr := listObjectSpecsForAll(cmd, proc, spGraph, root, tc.builtIn, tc.internal, tc.all)
		if gerr != nil || len(got.Objects) != tc.want {
			t.Fatalf("graph specs filter (%v,%v,%v) got=%d err=%v", tc.builtIn, tc.internal, tc.all, len(got.Objects), gerr)
		}
	}

	if err := listObjectSpecs(cmd, proc, spEmpty, root, false, false, true, internalSourceType, false); err != nil {
		t.Fatalf("listObjectSpecs grouped failed: %v", err)
	}
}

func TestListLifecycleDefinitions_StorageAndFileBoundaries(t *testing.T) {
	root := t.TempDir()
	lifecyclesDir := filepath.Join(root, paths.ProcessInternalLifecyclesDir)
	empty, err := scanLifecycleDirectory(lifecyclesDir, false, false, true)
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing lifecycles dir failed: got=%d err=%v", len(empty), err)
	}

	writeTestYAMLFile(t, filepath.Join(lifecyclesDir, "built-in", "goal_lifecycle.yaml"),
		"object_type: goal\nschema_version: '1.0'\n")
	writeTestYAMLFile(t, filepath.Join(lifecyclesDir, "custom_lifecycle.yaml"),
		"object_type: custom\n")
	writeTestYAMLFile(t, filepath.Join(lifecyclesDir, "bad_lifecycle.yaml"), ":::\t[bad")
	writeTestYAMLFile(t, filepath.Join(lifecyclesDir, "missing_type_lifecycle.yaml"), "schema_version: '1.0'\n")
	writeTestYAMLFile(t, filepath.Join(lifecyclesDir, "readme.txt"), "skip")

	spEmpty := &stubInternalStorage{}
	cmd, proc := newProcessorForStub(t, root, spEmpty, cli.FormatJSON)
	resFile, err := listLifecycleDefinitionsForAll(cmd, proc, spEmpty, root, true, false, false)
	if err != nil || len(resFile.Objects) != 1 {
		t.Fatalf("file lifecycle built-in filter: got=%d err=%v", len(resFile.Objects), err)
	}

	spGraph := &stubInternalStorage{
		listResult: &storage.QueryResult{
			Objects: []map[string]any{
				{objects.FieldKeyID: "goal_lifecycle", objects.FieldKeyKind: internalKindLifecycle, objects.FieldKeyMetadata: map[string]any{"built_in": true}},
				{objects.FieldKeyID: "custom_lifecycle", objects.FieldKeyKind: internalKindLifecycle},
			},
			Meta: map[string]any{},
		},
	}
	resGraph, err := listLifecycleDefinitionsForAll(cmd, proc, spGraph, root, false, true, false)
	if err != nil || len(resGraph.Objects) != 2 {
		t.Fatalf("graph lifecycle filter failed: got=%d err=%v", len(resGraph.Objects), err)
	}
	if err := listLifecycleDefinitions(cmd, proc, spGraph, root, false, false, true, internalSourceType, false); err != nil {
		t.Fatalf("listLifecycleDefinitions grouped failed: %v", err)
	}
}

func TestGetLifecycleAndObjectSpec_Boundaries(t *testing.T) {
	h := newCycle243Harness(t)
	lcDir := filepath.Join(h.root, paths.ProcessInternalLifecyclesDir)
	writeTestYAMLFile(t, filepath.Join(lcDir, "built-in", "built_lifecycle.yaml"),
		"object_type: goal\nschema_version: '1.0'\nmetadata:\n  owner: sys\n")
	writeTestYAMLFile(t, filepath.Join(lcDir, "local_lifecycle.yaml"), "object_type: task\n")
	writeTestYAMLFile(t, filepath.Join(lcDir, "bad_lifecycle.yaml"), ":::\t[bad")
	writeTestYAMLFile(t, filepath.Join(lcDir, "notype_lifecycle.yaml"), "schema_version: '1.0'\n")

	spDir := filepath.Join(h.root, paths.ProcessInternalObjectSpecsDir)
	writeTestYAMLFile(t, filepath.Join(spDir, "built-in", "b_spec.yaml"),
		"ontology: b_spec\nschema_version: '1.0'\nvisibility: public\n")
	writeTestYAMLFile(t, filepath.Join(spDir, "i_spec.yaml"),
		"ontology: i_spec\nvisibility: internal\n")
	writeTestYAMLFile(t, filepath.Join(spDir, "p_spec.yaml"),
		"ontology: p_spec\nvisibility: public\n")
	writeTestYAMLFile(t, filepath.Join(spDir, "bad_spec.yaml"), ":::\t[bad")
	writeTestYAMLFile(t, filepath.Join(spDir, "noont_spec.yaml"), "visibility: public\n")

	cmd := NewInternalGetCmd()
	h.wireCommandWithFormat(cmd, string(cli.FormatJSON))
	proc, err := newInternalProcessor(cmd)
	if err != nil {
		t.Fatalf("newInternalProcessor failed: %v", err)
	}

	for _, id := range []string{"built_lifecycle", "local_lifecycle"} {
		if err := getLifecycleDefinition(cmd, proc, h.root, id); err != nil {
			t.Fatalf("getLifecycleDefinition(%s) failed: %v", id, err)
		}
	}
	for _, badID := range []string{"missing_lifecycle", "bad_lifecycle", "notype_lifecycle"} {
		if err := getLifecycleDefinition(cmd, proc, h.root, badID); err == nil {
			t.Fatalf("expected error for lifecycle %s", badID)
		}
	}

	for _, id := range []string{"b_spec", "i_spec", "p_spec"} {
		if err := getObjectSpec(cmd, proc, h.root, id); err != nil {
			t.Fatalf("getObjectSpec(%s) failed: %v", id, err)
		}
	}
	for _, badID := range []string{"missing_spec", "bad_spec", "noont_spec"} {
		if err := getObjectSpec(cmd, proc, h.root, badID); err == nil {
			t.Fatalf("expected error for spec %s", badID)
		}
	}

	if err := runInternalGet(cmd, []string{"NONEXISTENT-9999"}); err == nil {
		t.Fatal("expected error when reading nonexistent regular object")
	}
	if err := runInternalGet(&cobra.Command{}, []string{"ANY"}); err == nil {
		t.Fatal("expected error when CLI context is missing on runInternalGet")
	}
}

func TestInternalListHelpersAndRootFields_Boundaries(t *testing.T) {
	if isInternalObject(map[string]any{}) {
		t.Fatal("empty kind must not be internal")
	}
	if !isInternalObject(map[string]any{objects.FieldKeyKind: "custom", objects.FieldKeyMetadata: map[string]any{objects.FieldKeyVisibility: internalSourceInternal}}) {
		t.Fatal("metadata visibility=internal must be internal")
	}
	if !isInternalObject(map[string]any{objects.FieldKeyKind: "custom", objects.FieldKeyMetadata: map[string]any{"internal": true}}) {
		t.Fatal("metadata internal=true must be internal")
	}

	if err := requireAdminRole(nil, nil); err == nil {
		t.Fatal("expected error for nil command")
	}
	if err := runInternalPersistentPreRunE(nil, nil); err == nil {
		t.Fatal("expected error for nil command in pre-run")
	}

	h := newCycle243Harness(t)
	rootFieldsCmd := NewInternalRootFieldsCmd()
	h.wireCommand(rootFieldsCmd)
	if err := runInternalRootFields(rootFieldsCmd, nil); err == nil {
		t.Fatal("expected error when --list-kinds is false")
	}
	if err := rootFieldsCmd.Flags().Set("list-kinds", "true"); err != nil {
		t.Fatalf("set list-kinds: %v", err)
	}
	if err := runInternalRootFields(rootFieldsCmd, nil); err != nil {
		t.Fatalf("runInternalRootFields table failed: %v", err)
	}
	h.wireCommandWithFormat(rootFieldsCmd, string(cli.FormatJSON))
	if err := runInternalRootFields(rootFieldsCmd, nil); err != nil {
		t.Fatalf("runInternalRootFields json failed: %v", err)
	}

	errCmd := NewInternalListCmd()
	errCtx := pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), failingWriter{})
	errCmd.SetContext(errCtx)
	errCLICtx := cli.ContextForProjectRoot(h.root)
	errCLICtx.Format = cli.FormatJSON
	cli.SetContext(errCmd, errCLICtx)
	outputListStructured(errCmd, &storage.QueryResult{Objects: []map[string]any{{"id": "1"}}}, "goal")

	spErr := &stubInternalStorage{listErr: errors.New("list boom")}
	listCmd, proc := newProcessorForStub(t, h.root, spErr, cli.FormatJSON)
	if err := runInternalList(listCmd, []string{"totally_invalid_kind_xyz"}); err == nil {
		t.Fatal("expected invalid kind error")
	}
	setFlagValue(t, errCmd, "filter", "malformed_no_equals")
	if err := runInternalList(errCmd, []string{"goal"}); err == nil {
		t.Fatal("expected list error for malformed filter flag")
	}
	src := internalListSource{proc: proc, storageProvider: spErr, kind: "goal"}
	if _, _, err := src.List(context.Background(), clipkg.ListOptions{}); err == nil {
		t.Fatal("expected internalListSource.List error from stub storage")
	}
	if res := addKindResults(proc, spErr, proc.SecurityContext(), proc.StorageContext(), "goal", false, false, true, nil, map[string]int{}, map[string]bool{}, 0); len(res) != 0 {
		t.Fatalf("expected empty result when addKindResults encounters error, got %d", len(res))
	}
}

func TestExampleGenCompletionsBulkAndCount_Boundaries(t *testing.T) {
	for _, r := range []rune{'0', 'a', 'Z', '_', 'é', '٣'} {
		if titleCaseSeparator(r) {
			t.Fatalf("rune %q should not be separator", r)
		}
	}
	for _, r := range []rune{' ', '-', '\u00A0', '—'} {
		if !titleCaseSeparator(r) {
			t.Fatalf("rune %q should be separator", r)
		}
	}
	if got := titleCaseWords("hello-world_2 café—test"); !strings.Contains(got, "Hello-World_2") {
		t.Fatalf("unexpected titleCaseWords: %q", got)
	}

	projectRoot := t.TempDir()
	buildInternalTestSpecIndex(t, projectRoot)
	withInternalProjectRootEnv(t, projectRoot, func() {
		cmd := &cobra.Command{Use: "list", Annotations: map[string]string{objects.FieldKeyKind: "object_spec"}}
		suggestions, directive := internalCompleteSortBy(cmd, nil, "sta")
		if directive == cobra.ShellCompDirectiveError {
			t.Fatalf("unexpected completion error directive: %v", suggestions)
		}
	})

	h := newCycle243Harness(t)
	spErr := &stubInternalStorage{bulkDeleteErr: errors.New("delete boom")}
	_, proc := newProcessorForStub(t, h.root, spErr, cli.FormatJSON)
	if _, err := executeBulkDelete(proc, []string{"BLI-1"}, false, true); err == nil || !spErr.bulkDeleteSeen {
		t.Fatalf("expected executeBulkDelete error, got %v", err)
	}

	delCmd := NewInternalBulkDeleteCmd()
	h.wireCommand(delCmd)
	setFlagValue(t, delCmd, "ids", "BLI-1")
	if _, err := parseBulkDeleteFlags(delCmd, proc); err == nil {
		t.Fatal("expected fail-closed bulk delete error without flags")
	}
	setFlagValue(t, delCmd, "cascade", "true")
	setFlagValue(t, delCmd, "unlink-references", "true")
	if _, err := parseBulkDeleteFlags(delCmd, proc); err == nil {
		t.Fatal("expected mutual exclusion error for cascade + unlink-references")
	}

	failOutCmd := NewInternalCountCmd()
	failOutCmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), failingWriter{}))
	cli.SetContext(failOutCmd, cli.ContextForProjectRoot(h.root))
	if err := outputCount(failOutCmd, &storage.QueryResult{}, "json", "goal", ""); err == nil {
		t.Fatal("expected outputCount write error")
	}
	if err := outputCountDirect(failOutCmd, 1, "json", "goal"); err == nil {
		t.Fatal("expected outputCountDirect write error")
	}
	if err := outputAllKindsCount(failOutCmd, map[string]int{"goal": 1}, "json", ""); err == nil {
		t.Fatal("expected outputAllKindsCount write error")
	}

	procCmd := NewInternalProcessCmd()
	h.wireCommand(procCmd)
	if err := runInternalProcess(procCmd, nil); err == nil {
		t.Fatal("expected missing --file error")
	}
	if err := procCmd.Flags().Set("file", filepath.Join(h.root, "missing.yaml")); err != nil {
		t.Fatalf("set file: %v", err)
	}
	if err := runInternalProcess(procCmd, nil); err == nil {
		t.Fatal("expected nonexistent reference file error")
	}
}

func TestDeleteUpdateCreateAndFilterFields_Boundaries(t *testing.T) {
	h := newCycle243Harness(t)
	builtInStub := &stubInternalStorage{
		readObj:   map[string]any{objects.FieldKeyID: "BI-1", objects.FieldKeyKind: "component", objects.FieldKeyMetadata: map[string]any{"built_in": true}},
		deleteErr: errors.New("delete failed"),
	}

	delCmd := NewInternalDeleteCmd()
	wireCommandWithStub(t, delCmd, h.root, builtInStub, cli.FormatTable)
	if err := runInternalDelete(delCmd, []string{"BI-1"}); err == nil {
		t.Fatal("expected fail-closed delete error without unlink/cascade")
	}
	setFlagValue(t, delCmd, "cascade", "true")
	setFlagValue(t, delCmd, "unlink-references", "true")
	if err := runInternalDelete(delCmd, []string{"BI-1"}); err == nil {
		t.Fatal("expected mutual exclusion error on delete")
	}
	setFlagValue(t, delCmd, "cascade", "false")
	if err := runInternalDelete(delCmd, []string{"BI-1"}); err == nil {
		t.Fatal("expected storage delete error")
	}

	readErrStub := &stubInternalStorage{readErr: errors.New("read failed")}
	delErrCmd := NewInternalDeleteCmd()
	wireCommandWithStub(t, delErrCmd, h.root, readErrStub, cli.FormatTable)
	if err := runInternalDelete(delErrCmd, []string{"MISSING-1"}); err == nil {
		t.Fatal("expected read failure on delete")
	}

	updCmd := NewInternalUpdateCmd()
	wireCommandWithStub(t, updCmd, h.root, builtInStub, cli.FormatJSON)
	proc, err := newInternalProcessor(updCmd)
	if err != nil {
		t.Fatalf("newInternalProcessor(update): %v", err)
	}
	if err := updCmd.Flags().Set("field", "malformed-without-equals"); err != nil {
		t.Fatalf("set bad field: %v", err)
	}
	if _, err := buildAllUpdates(updCmd, proc, builtInStub.readObj); err == nil {
		t.Fatal("expected malformed --field error")
	}
	updCmd2 := NewInternalUpdateCmd()
	wireCommandWithStub(t, updCmd2, h.root, builtInStub, cli.FormatJSON)
	if err := updCmd2.Flags().Set("file", filepath.Join(h.root, "missing.yaml")); err != nil {
		t.Fatalf("set missing file: %v", err)
	}
	if _, err := buildAllUpdates(updCmd2, proc, builtInStub.readObj); err == nil {
		t.Fatal("expected missing --file error")
	}
	updCmd3 := NewInternalUpdateCmd()
	wireCommandWithStub(t, updCmd3, h.root, builtInStub, cli.FormatJSON)
	if err := updCmd3.Flags().Set("data", "{bad-json"); err != nil {
		t.Fatalf("set bad data: %v", err)
	}
	if _, err := buildAllUpdates(updCmd3, proc, builtInStub.readObj); err == nil {
		t.Fatal("expected malformed --data error")
	}

	if err := runInternalCreate(&cobra.Command{}, []string{"goal"}); err == nil {
		t.Fatal("expected error on create with missing CLI context")
	}

	logger := logging.GetLoggerFromContext(context.Background())
	unknownKF := &objects.KindFields{Kind: "no_such_kind_xyz"}
	if got := filterFields(unknownKF, true, false, false, false, logger); got != nil {
		t.Fatalf("expected nil filterable fields for unknown kind, got %v", got)
	}
	if got := filterFields(unknownKF, false, true, false, false, logger); got != nil {
		t.Fatalf("expected nil sortable fields for unknown kind, got %v", got)
	}
	if got := filterFields(unknownKF, false, false, true, false, logger); got != nil {
		t.Fatalf("expected nil groupable fields for unknown kind, got %v", got)
	}
}

func TestCountAndBulkErrorPaths_Boundaries(t *testing.T) {
	h := newCycle243Harness(t)
	spErr := &stubInternalStorage{
		listErr:       errors.New("list fail"),
		countErr:      errors.New("count fail"),
		bulkCreateErr: errors.New("bulk create fail"),
		bulkUpdateErr: errors.New("bulk update fail"),
	}
	cmd, proc := newProcessorForStub(t, h.root, spErr, cli.FormatJSON)
	secCtx := proc.SecurityContext()
	stCtx := proc.StorageContext()

	flags := &CountFlags{Filters: map[string]any{"status": "open"}, GroupBy: "status"}
	if err := countSingleKindWithGrouping(cmd, proc, spErr, secCtx, "goal", flags); err == nil {
		t.Fatal("expected countSingleKindWithGrouping list error")
	}
	if err := countSingleKindWithoutGrouping(cmd, proc, spErr, secCtx, stCtx, "goal", &CountFlags{Filters: map[string]any{"status": "open"}}); err == nil {
		t.Fatal("expected countSingleKindWithoutGrouping list error")
	}
	if err := countSingleKindWithoutGrouping(cmd, proc, spErr, secCtx, stCtx, "goal", &CountFlags{AllObjects: true}); err == nil {
		t.Fatal("expected countSingleKindWithoutGrouping count error")
	}
	if err := countAllKinds(cmd, proc, spErr, secCtx, stCtx, &CountFlags{GroupBy: "invalid"}); err == nil {
		t.Fatal("expected countAllKinds invalid group-by error")
	}
	emptyCounts, err := executeParallelKindCounts(context.Background(), proc, spErr, secCtx, stCtx, nil, &CountFlags{}, false, false)
	if err != nil || len(emptyCounts) != 0 {
		t.Fatalf("expected empty parallel counts, got %v err=%v", emptyCounts, err)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	manyKinds := make([]string, 32)
	for i := range manyKinds {
		manyKinds[i] = "goal"
	}
	if _, err := executeParallelKindCounts(canceledCtx, proc, spErr, secCtx, stCtx, manyKinds, &CountFlags{}, false, true); err == nil {
		t.Fatal("expected canceled parallel count error")
	}

	mismatchFile := filepath.Join(h.root, "mismatch.yaml")
	writeTestYAMLFile(t, mismatchFile, "- kind: decision\n  title: wrong\n")
	bcCmd := NewInternalBulkCreateCmd()
	wireCommandWithStub(t, bcCmd, h.root, spErr, cli.FormatJSON)
	setFlagValue(t, bcCmd, "file", mismatchFile)
	if err := runInternalBulkCreate(bcCmd, []string{"goal"}); err == nil {
		t.Fatal("expected bulk create kind mismatch error")
	}

	okCreateFile := filepath.Join(h.root, "ok_create.yaml")
	writeTestYAMLFile(t, okCreateFile, "- title: sample goal\n")
	setFlagValue(t, bcCmd, "file", okCreateFile)
	if err := runInternalBulkCreate(bcCmd, []string{"goal"}); err == nil {
		t.Fatal("expected bulk create storage error")
	}

	buFile1 := filepath.Join(h.root, "bu_noid.yaml")
	writeTestYAMLFile(t, buFile1, "- updates:\n    title: x\n")
	buCmd := NewInternalBulkUpdateCmd()
	wireCommandWithStub(t, buCmd, h.root, spErr, cli.FormatJSON)
	setFlagValue(t, buCmd, "file", buFile1)
	if err := runInternalBulkUpdate(buCmd, nil); err == nil {
		t.Fatal("expected bulk update missing id error")
	}
	buFile2 := filepath.Join(h.root, "bu_noupd.yaml")
	writeTestYAMLFile(t, buFile2, "- id: GOAL-1\n")
	setFlagValue(t, buCmd, "file", buFile2)
	if err := runInternalBulkUpdate(buCmd, nil); err == nil {
		t.Fatal("expected bulk update missing updates error")
	}
	buFile3 := filepath.Join(h.root, "bu_ok.yaml")
	writeTestYAMLFile(t, buFile3, "- id: GOAL-1\n  updates:\n    title: x\n")
	setFlagValue(t, buCmd, "file", buFile3)
	if err := runInternalBulkUpdate(buCmd, nil); err == nil {
		t.Fatal("expected bulk update storage error")
	}
}
