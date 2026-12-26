package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cliappctx "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave7GovGraphConn struct {
	provider.GraphConnection
	queryErr error
	approved bool
}

func (w *wave7GovGraphConn) ExecuteQuery(ctx context.Context, q provider.Query) (*provider.QueryResult, error) {
	if w.queryErr != nil {
		return nil, w.queryErr
	}
	if w.approved {
		return &provider.QueryResult{
			Rows: []map[string]any{{"approver": "human-1", "signature": "sig-ok"}},
		}, nil
	}
	return &provider.QueryResult{}, nil
}

type wave7FailingYAMLMarshaler struct{}

func (wave7FailingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("synthetic yaml marshal fault")
}

type wave7FailingFormatHandler struct {
	formatErr error
}

func (h *wave7FailingFormatHandler) Format(any) ([]byte, error) { return nil, h.formatErr }
func (h *wave7FailingFormatHandler) IsStreaming() bool          { return false }
func (h *wave7FailingFormatHandler) Stream(context.Context, any, io.Writer) error {
	return h.formatErr
}
func (h *wave7FailingFormatHandler) Validate(any) error { return nil }

type wave7StubSemanticStorage struct {
	storage.ObjectStorageProvider
	readObj  map[string]any
	readErr  error
	vocabObj map[string]any
	listRes  *storage.QueryResult
	listErr  error
	queryRes *storage.QueryResult
	queryErr error
}

func (s *wave7StubSemanticStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if id == "VOC-1" {
		return s.vocabObj, nil
	}
	return s.readObj, s.readErr
}

var (
	wave7GraphStorageFactory  = storage.NewGraphObjectStorage
	wave7HybridStorageFactory = storage.NewHybridObjectStorage
)

func (s *wave7StubSemanticStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *storageQueryContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	return s.listRes, s.listErr
}

func (s *wave7StubSemanticStorage) Query(_ context.Context, _ *pkgctx.SecurityContext, _ *storageQueryContext, _ storage.Query) (*storage.QueryResult, error) {
	return s.queryRes, s.queryErr
}

func newWave7GraphStorage(t *testing.T, approved bool, queryErr error) *storage.GraphObjectStorage {
	t.Helper()
	mockProv := provider.NewMockGraphProvider()
	conn, err := mockProv.Connect(context.Background(), provider.ConnectionConfig{})
	if err != nil {
		t.Fatalf("mock connect: %v", err)
	}
	wrapped := &wave7GovGraphConn{GraphConnection: conn, approved: approved, queryErr: queryErr}
	gs, err := wave7GraphStorageFactory(wrapped, t.TempDir())
	if err != nil {
		t.Fatalf("NewGraphObjectStorage: %v", err)
	}
	return gs
}

func TestWave7_ProcessorGovernorApprovalAndFactoryFaults(t *testing.T) {
	makeCmd := func(eventID string) *cobra.Command {
		c := &cobra.Command{Use: "gov-op"}
		RequireGovernorApproval(c, true)
		c.Flags().String("event-id", eventID, "")
		return c
	}

	// 1. Create proposed event fails on storage error.
	pErr := &Processor{
		storage:      &stubGovernorStorage{createErr: errors.New("create failed")},
		secCtx:       pkgctx.NewTestSecurityContext(),
		operationCtx: pkgctx.NewSystemContext(),
	}
	if err := pErr.CheckGovernorApproval(makeCmd("")); err == nil || !strings.Contains(err.Error(), "failed to create proposed event") {
		t.Fatalf("expected create proposed event error, got %v", err)
	}

	// 2. Non-graph storage with --event-id rejects missing graph backend.
	if err := pErr.CheckGovernorApproval(makeCmd("EVT-1")); err == nil || !strings.Contains(err.Error(), "graph backend required") {
		t.Fatalf("expected graph backend required error, got %v", err)
	}

	// 3. Direct GraphObjectStorage & HybridObjectStorage propose + verify pending/error/approved.
	gsPending := newWave7GraphStorage(t, false, nil)
	pGraph := &Processor{storage: gsPending, secCtx: pkgctx.NewTestSecurityContext(), operationCtx: pkgctx.NewSystemContext()}
	if err := pGraph.CheckGovernorApproval(makeCmd("")); err == nil || !strings.Contains(err.Error(), "Governor approval required") {
		t.Fatalf("expected proposed event error on graph storage, got %v", err)
	}
	if err := pGraph.CheckGovernorApproval(makeCmd("EVT-PENDING")); err == nil || !strings.Contains(err.Error(), "Governor approval pending") {
		t.Fatalf("expected approval pending error, got %v", err)
	}

	gsHybridApproved := wave7HybridStorageFactory(newWave7GraphStorage(t, true, nil), &stubGovernorStorage{createID: "EVT-HYB-1"})
	pHybrid := &Processor{storage: gsHybridApproved, secCtx: pkgctx.NewTestSecurityContext(), operationCtx: pkgctx.NewSystemContext()}
	if err := pHybrid.CheckGovernorApproval(makeCmd("")); err == nil || !strings.Contains(err.Error(), "Governor approval required") {
		t.Fatalf("expected proposed event error on hybrid storage, got %v", err)
	}
	if err := pHybrid.CheckGovernorApproval(makeCmd("EVT-APPROVED")); err != nil {
		t.Fatalf("expected approved provenance to pass, got %v", err)
	}

	gsVerifyErr := newWave7GraphStorage(t, false, errors.New("cypher fault"))
	pVerifyErr := &Processor{storage: gsVerifyErr, secCtx: pkgctx.NewTestSecurityContext(), operationCtx: pkgctx.NewSystemContext()}
	if err := pVerifyErr.CheckGovernorApproval(makeCmd("EVT-ERR")); err == nil || !strings.Contains(err.Error(), "failed to verify governor approval") {
		t.Fatalf("expected verify error, got %v", err)
	}

	// 4. StorageFactory provider error returns nil cleanly.
	origProvider := defaultProcessorStorageFactoryProvider
	defaultProcessorStorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory unavailable")
	}
	t.Cleanup(func() { defaultProcessorStorageFactoryProvider = origProvider })
	if got := pGraph.StorageFactory(); got != nil {
		t.Fatalf("expected nil StorageFactory on provider error, got %v", got)
	}
}

func TestWave7_FormatHandlerHelpersAndBulkFallbackFaults(t *testing.T) {
	// withFormatLock error path + unwrapData error branch + non-finite float32/slice sanitization.
	var mu sync.RWMutex
	withFormatLock(&mu, true, "test_lock", func() error { return errors.New("lock op err") })
	errMap, ok := unwrapData(errors.New("boom")).(map[string]any)
	if !ok || errMap["error"] != "boom" {
		t.Fatalf("unwrapData(error) = %#v", errMap)
	}
	sanitized := sanitizeNonFiniteFloats([]map[string]any{{"a": math.NaN(), "b": float32(math.Inf(1)), "c": float32(1.5)}})
	if sList, ok := sanitized.([]map[string]any); !ok || len(sList) != 1 || sList[0]["a"] != 0.0 || sList[0]["b"] != float32(0.0) {
		t.Fatalf("sanitizeNonFiniteFloats = %#v", sanitized)
	}

	// extractTableObjectList & renderTableObjects empty/non-map/nested branches.
	if got := extractTableObjectList(map[string]any{"other": 1}); got != nil {
		t.Fatalf("expected nil for map without objects, got %v", got)
	}
	if got := extractTableObjectList(map[string]any{"objects": []any{"not-a-map"}}); got != nil {
		t.Fatalf("expected nil for non-map slice, got %v", got)
	}
	if _, ok := renderTableObjects([]map[string]any{{}}); ok {
		t.Fatal("expected false for empty-map table objects")
	}

	// writeFormattedStream error path + custom format handler Format error via FormatOutputAs.
	const customErrFmt OutputFormat = "wave7_err_fmt"
	RegisterFormatHandler(customErrFmt, &wave7FailingFormatHandler{formatErr: errors.New("format boom")})
	t.Cleanup(func() { RegisterFormatHandler(customErrFmt, nil) })
	var out bytes.Buffer
	if err := writeFormattedStream(&wave7FailingFormatHandler{formatErr: errors.New("stream boom")}, "x", &out, true); err == nil {
		t.Fatal("expected writeFormattedStream error")
	}
	fmtCmd := &cobra.Command{Use: "fmt"}
	fmtCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	if err := FormatOutputAs(fmtCmd, customErrFmt, map[string]any{"k": 1}); err == nil {
		t.Fatal("expected FormatOutputAs error from failing custom handler")
	}
	// Unknown format falls back to JSON handler.
	if err := FormatOutputAs(fmtCmd, OutputFormat("unknown_fmt_fallback"), map[string]any{"ok": true}); err != nil {
		t.Fatalf("expected JSON fallback for unknown format, got %v", err)
	}

	// OutputBulkResult fallback succeeds when FormatOutput fails (cmd uses failing format) and legacy format succeeds.
	bulkCmd := &cobra.Command{Use: "bulk"}
	bulkCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	SetContext(bulkCmd, &Context{Context: &cliappctx.Context{Profile: "human"}, Format: customErrFmt})
	out.Reset()
	OutputBulkResult(bulkCmd, &storage.BulkResult{TotalCount: 1, SuccessCount: 1}, "json", "update")
	if out.Len() == 0 {
		t.Fatal("expected OutputBulkResult legacy fallback to write output")
	}
	out.Reset()
	OutputBulkResult(bulkCmd, &storage.BulkResult{TotalCount: 1, FailureCount: 1, Results: []map[string]any{{"bad": func() {}}}}, "json", "update")
	if !strings.Contains(out.String(), "failed to marshal result") {
		t.Fatalf("expected fallback marshal error output, got %q", out.String())
	}
}

func TestWave7_AsyncProgressDataLoaderAndDryRunFaults(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)

	// Async progress heartbeat labels + steady-state dedup tick + quiet flag path.
	if progressHeartbeatLabel("scheduler_start") != "Scheduler daemon running" ||
		progressHeartbeatLabel("mcp_serve") != "MCP server running" ||
		!strings.Contains(progressHeartbeatLabel("custom_op"), "custom_op") {
		t.Fatal("unexpected progressHeartbeatLabel outputs")
	}
	helper := coordination.NewCoordinatorProgressHelper(root, "wave7-op-1", "scheduler_start", string(pkgctx.ProfileSystem))
	state := &progressState{}
	state.set("sync", "ticking")
	hbCtx, hbCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer hbCancel()
	runProgressHeartbeat(hbCtx, helper, "scheduler_start", state, 2*time.Millisecond)

	quietCmd := &cobra.Command{Use: "quiet-op"}
	quietCmd.Flags().Bool("quiet", true, "")
	if err := RunWithAsyncProgress(quietCmd, nil, "quiet_op", func(*cobra.Command, []string) error { return nil }); err != nil {
		t.Fatalf("RunWithAsyncProgress quiet failed: %v", err)
	}

	// DataLoader: missing flags error, invalid --field error, empty data error, draft load & mismatch error.
	dl := NewDataLoader(logging.NewEventLogger(pkgctx.NewSystemContext()))
	bareCmd := &cobra.Command{Use: "bare"}
	if _, _, err := dl.LoadData(bareCmd, nil); err == nil {
		t.Fatal("expected LoadData error when flags missing")
	}
	flagCmd := &cobra.Command{Use: "create"}
	flagCmd.Flags().String("file", "", "")
	flagCmd.Flags().String("data", "", "")
	flagCmd.Flags().StringArray("field", nil, "")
	if err := flagCmd.Flags().Set("field", "invalid_no_eq"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dl.LoadData(flagCmd, nil); err == nil {
		t.Fatal("expected LoadData error for malformed --field")
	}

	draftPath := filepath.Join(root, "goal_draft.yaml")
	if err := fileutil.WriteFile(draftPath, []byte("title: From Draft\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := WriteLastDraftPointer(root, LastDraftScopeObject, "goal", draftPath); err != nil {
		t.Fatal(err)
	}
	data, gotPath, err := dl.loadFromTerminalOrDraft(&LastDraftHint{Scope: LastDraftScopeObject, Kind: "goal"})
	if err != nil || gotPath != draftPath || data["title"] != "From Draft" {
		t.Fatalf("loadFromTerminalOrDraft valid = (%v, %q, %v)", data, gotPath, err)
	}
	if _, _, err := dl.loadFromTerminalOrDraft(&LastDraftHint{Scope: LastDraftScopeObject, Kind: "requirement"}); err == nil {
		t.Fatal("expected kind mismatch error from loadFromTerminalOrDraft")
	}

	// DryRunHandler: missing flag, marshal error, and dry-run result branches.
	dr := NewDryRunHandler(logging.NewEventLogger(pkgctx.NewSystemContext()))
	if dr.IsDryRun(&cobra.Command{Use: "no-flag"}) {
		t.Fatal("IsDryRun should be false when flag missing")
	}
	drCmd := &cobra.Command{Use: "dry"}
	drCmd.Flags().Bool("dry-run", true, "")
	if handled, err := dr.HandleCreateDryRun(drCmd, map[string]any{"bad": wave7FailingYAMLMarshaler{}}, "goal"); !handled || err == nil {
		t.Fatalf("expected HandleCreateDryRun marshal error, got handled=%v err=%v", handled, err)
	}
	if handled, res, err := dr.HandleCreateDryRunResult(drCmd, map[string]any{"a": 1}, "goal", "custom_kind"); !handled || err != nil || res.Message != "Would create custom_kind" {
		t.Fatalf("HandleCreateDryRunResult = (%v, %+v, %v)", handled, res, err)
	}
}

func TestWave7_SemanticStorageOutputGuardAndVersioningBoundaries(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)

	// SemanticLinkFormatHandler error paths on Format & Stream.
	slh := &SemanticLinkFormatHandler{}
	if _, err := slh.Format(func() {}); err == nil {
		t.Fatal("expected SemanticLinkFormatHandler.Format error for func")
	}
	var sb bytes.Buffer
	if err := slh.Stream(context.Background(), func() {}, &sb); err == nil {
		t.Fatal("expected SemanticLinkFormatHandler.Stream error for func")
	}

	// SemanticStorageDecorator Read error, disallowed Read, filterResult error, List fast-fail.
	secCtx := &pkgctx.SecurityContext{ActiveVocabularySchemes: []string{"VOC-1"}}
	decErr := &SemanticStorageDecorator{
		ObjectStorageProvider: &wave7StubSemanticStorage{
			readErr:  errors.New("read fault"),
			listErr:  errors.New("list fault"),
			queryErr: errors.New("query fault"),
			vocabObj: map[string]any{objects.FieldKeyAllowedKinds: []string{"goal"}},
		},
	}
	if _, err := decErr.Read(context.Background(), secCtx, "OBJ-1"); err == nil {
		t.Fatal("expected underlying Read error propagation")
	}
	if _, err := decErr.Query(context.Background(), secCtx, nil, storage.Query{}); err == nil {
		t.Fatal("expected underlying Query error propagation")
	}
	if res, err := decErr.List(context.Background(), secCtx, nil, storage.ListFilter{Kind: "forbidden_kind"}); err != nil || len(res.Objects) != 0 {
		t.Fatalf("expected fast-fail empty list for disallowed kind, got (%+v, %v)", res, err)
	}
	decDeny := &SemanticStorageDecorator{
		ObjectStorageProvider: &wave7StubSemanticStorage{
			readObj:  map[string]any{objects.FieldKeyKind: "forbidden_kind"},
			vocabObj: map[string]any{objects.FieldKeyAllowedKinds: []string{"goal"}},
		},
	}
	if _, err := decDeny.Read(context.Background(), secCtx, "OBJ-2"); err == nil || !strings.Contains(err.Error(), "out of scope") {
		t.Fatalf("expected semantic out-of-scope error, got %v", err)
	}

	// Storage context & ProcessorWithProjectRoot error branches.
	if _, ok := GetObjectStorageForProjectRoot(""); ok {
		t.Fatal("expected false for empty projectRoot")
	}
	origFactory := defaultStorageFactoryProvider
	defaultStorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("storage factory fault")
	}
	t.Cleanup(func() { defaultStorageFactoryProvider = origFactory })
	if _, err := NewStorageProviderFromFactory(context.Background(), root); err == nil {
		t.Fatal("expected NewStorageProviderFromFactory error")
	}
	noCtxCmd := &cobra.Command{Use: "no-ctx"}
	SetContext(noCtxCmd, nil)
	if _, _, err := ProcessorWithProjectRoot(noCtxCmd, func(*cobra.Command) (string, error) { return "", nil }); err == nil {
		t.Fatal("expected ProcessorWithProjectRoot error when NewProcessor fails")
	}

	// Output guard edge paths + MCPPermissionCheckerAdapter lock error paths + Versioning edges.
	if got, err := validateOutputPathForRoot(root, "", false); err != nil || got != "" {
		t.Fatalf("empty output path = (%q, %v)", got, err)
	}
	if _, err := validateOutputPathForRoot(filepath.Join(root, "missing-root"), "out.txt", false); err == nil {
		t.Fatal("expected error for missing explicit root")
	}
	adapter := NewMCPPermissionCheckerAdapter(nil, nil, nil)
	adapter.withRLock(context.Background(), "test_rlock", func() error { return errors.New("rlock err") })
	adapter.withLock(context.Background(), "test_lock", func() error { return errors.New("lock err") })

	vcr := NewVersionedCommandRegistry()
	vcr.RegisterVersion("mig", CommandVersion{Version: "1.0.0", Deprecated: true})
	if vcr.GetDefaultVersion("mig") != "1.0.0" || vcr.GetDefaultVersion("missing") != "" {
		t.Fatalf("unexpected GetDefaultVersion results: %q, %q", vcr.GetDefaultVersion("mig"), vcr.GetDefaultVersion("missing"))
	}
	if _, err := NegotiateVersion(VersionNegotiation{MinBinaryVersion: "2.0.0", MaxBinaryVersion: "3.0.0"}, []string{"1.0.0", "4.0.0"}); err == nil {
		t.Fatal("expected NegotiateVersion error when no version in range")
	}
}

func TestWave7_UnknownSubcommandMovedValidateAndDraftPointerEdges(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", rootDir)

	// Moved validate subcommand suggestion + deduplication in buildUnknownSubcommandSuggestions.
	top := &cobra.Command{Use: "zqk"}
	topVal := &cobra.Command{Use: "validate"}
	topVal.AddCommand(&cobra.Command{Use: "specs", Aliases: []string{"sp"}})
	objCmd := &cobra.Command{Use: "object"}
	nestedVal := &cobra.Command{Use: "validate"}
	objCmd.AddCommand(nestedVal)
	top.AddCommand(topVal, objCmd)

	suggs := buildUnknownSubcommandSuggestions(nestedVal, "specs")
	if len(suggs) == 0 || !strings.Contains(suggs[0], "zqk validate specs") {
		t.Fatalf("expected moved validate suggestion, got %v", suggs)
	}
	if got := suggestMovedValidateSubcommand(topVal, "specs"); got != nil {
		t.Fatalf("top-level validate should not suggest moved validate, got %v", got)
	}

	// Last-draft pointer empty args, bad api_version, wrong scope, directory target, clear mismatch.
	if err := WriteLastDraftPointer("", LastDraftScopeObject, "goal", "x"); err != nil {
		t.Fatalf("empty WriteLastDraftPointer should be no-op, got %v", err)
	}
	if p, err := ResolveLastDraftFile("", LastDraftScopeObject, "goal"); err != nil || p != "" {
		t.Fatalf("empty ResolveLastDraftFile = (%q, %v)", p, err)
	}
	ptrPath := LastDraftPointerPath(rootDir)
	if err := fileutil.EnsureDir(filepath.Dir(ptrPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(ptrPath, []byte("api_version: 99\nscope: object\nkind: goal\npath: /tmp/x.yaml\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveLastDraftFile(rootDir, LastDraftScopeObject, "goal"); err == nil {
		t.Fatal("expected unsupported api_version error")
	}
	if err := ClearLastDraftPointerIfPath("", "x"); err != nil {
		t.Fatalf("empty ClearLastDraftPointerIfPath error: %v", err)
	}
	if err := ClearLastDraftPointerIfPath(rootDir, filepath.Join(rootDir, "different.yaml")); err != nil {
		t.Fatalf("mismatched ClearLastDraftPointerIfPath error: %v", err)
	}
}

func withPipedStdin(t *testing.T, payload string, fn func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	if payload != "" {
		if _, err := w.WriteString(payload); err != nil {
			t.Fatalf("write stdin pipe: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close stdin pipe writer: %v", err)
	}
	origStdin := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = origStdin
		if closeErr := r.Close(); closeErr != nil {
			t.Errorf("close stdin pipe reader: %v", closeErr)
		}
	}()
	fn()
}

func TestWave7_ConfirmAutoRestartAndPipedDataLoader(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)

	// Confirm + EnforceSchedulerGuard auto-restart failure + AutoRestartDaemon.
	origArg0 := os.Args[0]
	os.Args[0] = "zqk"
	t.Cleanup(func() { os.Args[0] = origArg0 })

	withPipedStdin(t, "yes\n", func() {
		if !Confirm("continue?") {
			t.Fatal("expected Confirm to return true on 'yes'")
		}
	})
	withPipedStdin(t, "", func() {
		if Confirm("continue?") {
			t.Fatal("expected Confirm to return false on EOF")
		}
	})
	guardCmd := &cobra.Command{Use: "guard"}
	missingDaemonDir := filepath.Join(root, "nonexistent-daemon-dir")
	withPipedStdin(t, "y\n", func() {
		err := EnforceSchedulerGuard(guardCmd, SchedulerGuardConfig{
			ResolveRoot:   func(string) string { return missingDaemonDir },
			CheckRunning:  func(string) bool { return false },
			EvaluateGuard: func(bool, bool) (bool, bool) { return true, false },
			BlockedMsg:    "blocked",
		})
		if err == nil || !strings.Contains(err.Error(), "failed to auto-restart daemon") {
			t.Fatalf("expected auto-restart daemon failure, got %v", err)
		}
	})

	// DataLoader piped stdin: valid YAML, invalid YAML, empty pipe + draft fallback, empty pipe error, --file path.
	dl := NewDataLoader(logging.NewEventLogger(pkgctx.NewSystemContext()))
	newLoadCmd := func() *cobra.Command {
		c := &cobra.Command{Use: "create"}
		c.Flags().String("file", "", "")
		c.Flags().String("data", "", "")
		c.Flags().StringArray("field", nil, "")
		return c
	}

	withPipedStdin(t, "title: FromPipe\n", func() {
		data, _, err := dl.LoadData(newLoadCmd(), nil)
		if err != nil || data["title"] != "FromPipe" {
			t.Fatalf("LoadData from pipe = (%v, %v)", data, err)
		}
	})
	withPipedStdin(t, ":\n[\n", func() {
		if _, _, err := dl.LoadData(newLoadCmd(), nil); err == nil {
			t.Fatal("expected LoadData error on invalid piped YAML")
		}
	})
	withPipedStdin(t, ":\n[\n", func() {
		if _, _, err := dl.LoadFromStdin(); err == nil {
			t.Fatal("expected LoadFromStdin error on invalid YAML")
		}
	})
	withPipedStdin(t, "", func() {
		if _, _, err := dl.LoadData(newLoadCmd(), nil); err == nil {
			t.Fatal("expected no data error on empty pipe without draft")
		}
	})

	draftPath := filepath.Join(root, "piped_draft.yaml")
	if err := fileutil.WriteFile(draftPath, []byte("title: DraftFallback\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := WriteLastDraftPointer(root, LastDraftScopeObject, "goal", draftPath); err != nil {
		t.Fatal(err)
	}
	withPipedStdin(t, "", func() {
		data, path, err := dl.LoadData(newLoadCmd(), &LastDraftHint{Scope: LastDraftScopeObject, Kind: "goal"})
		if err != nil || path != draftPath || data["title"] != "DraftFallback" {
			t.Fatalf("empty pipe draft fallback = (%v, %q, %v)", data, path, err)
		}
	})
	fileCmd := newLoadCmd()
	if err := fileCmd.Flags().Set("file", draftPath); err != nil {
		t.Fatal(err)
	}
	if data, _, err := dl.LoadData(fileCmd, nil); err != nil || data["title"] != "DraftFallback" {
		t.Fatalf("LoadData --file = (%v, %v)", data, err)
	}
}

func TestWave7_HelpersBrandingSemanticLinksAndPositionalArgs(t *testing.T) {
	// IsVerbose/IsQuiet context paths + AddCommonFlagsExcluding + WriteOutputStream stdout.
	ctxCmd := &cobra.Command{Use: "ctx"}
	SetContext(ctxCmd, &Context{Context: &cliappctx.Context{Verbose: true, Quiet: true}})
	if !IsVerbose(ctxCmd) || !IsQuiet(ctxCmd) {
		t.Fatal("expected IsVerbose and IsQuiet true from CLI context")
	}
	AddCommonFlagsExcluding(ctxCmd, []string{FlagFormat, FlagOutput})
	var streamBuf bytes.Buffer
	ctxCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &streamBuf))
	if err := WriteOutputStream(ctxCmd, func(w io.Writer) error {
		_, err := w.Write([]byte("stream-ok"))
		return err
	}); err != nil || streamBuf.String() != "stream-ok" {
		t.Fatalf("WriteOutputStream stdout = (%q, %v)", streamBuf.String(), err)
	}

	// formatOutputWithPermissionChecker last-resort JSON fallback when FormatJSON is missing.
	origJSON := GetFormatHandler(FormatJSON)
	RegisterFormatHandler(FormatJSON, nil)
	t.Cleanup(func() { RegisterFormatHandler(FormatJSON, origJSON) })
	streamBuf.Reset()
	if err := FormatOutputAs(ctxCmd, OutputFormat("missing_fmt_wave7"), map[string]any{"k": "v"}); err != nil || !strings.Contains(streamBuf.String(), `"k"`) {
		t.Fatalf("last-resort JSON fallback failed: out=%q err=%v", streamBuf.String(), err)
	}
	if err := FormatOutputAs(ctxCmd, OutputFormat("missing_fmt_wave7"), func() {}); err == nil {
		t.Fatal("expected last-resort JSON marshal error for func")
	}

	// Branding + RequireSchedulerCheck both branches + extractPositionalArgs -h/--.
	if got := applyBrandingToText("zqk ZQK", "mycli", "MyProd"); !strings.Contains(got, "mycli") || !strings.Contains(got, "MYPROD") {
		t.Fatalf("applyBrandingToText = %q", got)
	}
	schedCmd := &cobra.Command{Use: "sched"}
	RequireSchedulerCheck(schedCmd, true)
	RequireSchedulerCheck(schedCmd, false)
	if schedCmd.Annotations[AnnRequiresSchedulerCheck] != "false" {
		t.Fatalf("expected false scheduler annotation, got %q", schedCmd.Annotations[AnnRequiresSchedulerCheck])
	}
	pos := extractPositionalArgs(&cobra.Command{Use: "u"}, []string{"-h", "--help", "--", "literal-arg"})
	if len(pos) != 1 || pos[0] != "literal-arg" {
		t.Fatalf("extractPositionalArgs = %v", pos)
	}

	// SemanticLinkFormatHandler AST match & broken-link branches in isolated temp cwd.
	astDir := t.TempDir()
	goSrc := "package astsample\nfunc Ref(v struct{ Tag string `ref:\"OBJ-1234567890123456789-abcdef01\"` }) {}\n"
	if err := fileutil.WriteFile(filepath.Join(astDir, "sample.go"), []byte(goSrc), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(astDir)
	slh := &SemanticLinkFormatHandler{}
	out, err := slh.Format(map[string]any{
		"ok":     "OBJ-1234567890123456789-abcdef01",
		"broken": "OBJ-1234567890123456789-deadbeef",
	})
	if err != nil || !strings.Contains(string(out), "OBJ-1234567890123456789-abcdef01") {
		t.Fatalf("SemanticLinkFormatHandler AST format = (%q, %v)", string(out), err)
	}
}
