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
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clictx "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type stubGovernorStorage struct {
	storage.ObjectStorageProvider
	createID  string
	createErr error
}

func (s *stubGovernorStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createErr != nil {
		return s.createErr
	}
	if s.createID != "" {
		obj[objects.FieldKeyID] = s.createID
	}
	return nil
}

func TestProcessor_NewProcessorAndResolvers_EdgePaths(t *testing.T) {
	// 1. Nil CLI context fails closed.
	cmdNoCtx := &cobra.Command{Use: "no-ctx"}
	SetContext(cmdNoCtx, nil)
	_, err := NewProcessor(cmdNoCtx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get context")

	// 2. Pre-attached storage provider with nil SecurityContext assigns test security context.
	stub := &stubGovernorStorage{}
	root := t.TempDir()
	cmd := &cobra.Command{Use: "with-stub"}
	cmd.SetContext(WithStorageProvider(context.Background(), stub))
	SetContext(cmd, ContextForProjectRoot(root))

	proc, err := NewProcessor(cmd)
	require.NoError(t, err)
	require.NotNil(t, proc.SecurityContext())
	require.NotNil(t, proc.Storage())

	// 3. Nil cmd.Context() gets initialized to system context automatically.
	cmdNilCtx := &cobra.Command{Use: "nil-cmd-ctx"}
	SetContext(cmdNilCtx, ContextForProjectRoot(root))
	procNilCtx, err := NewProcessor(cmdNilCtx)
	require.NoError(t, err)
	assert.NotNil(t, procNilCtx.OperationContext())

	// 4. Storage creation error when projectRoot points to a regular file.
	blocker := filepath.Join(t.TempDir(), "file-blocker")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644))
	cmdBadRoot := &cobra.Command{Use: "bad-root"}
	SetContext(cmdBadRoot, ContextForProjectRoot(blocker))
	_, err = NewProcessor(cmdBadRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get storage")

	// 5. resolveProcessorProjectRoot with nil/empty/dot falls back to discovery.
	t.Setenv(zqkenv.ProjectRoot().Key, root)
	assert.Equal(t, root, resolveProcessorProjectRoot(nil))
	assert.Equal(t, root, resolveProcessorProjectRoot(&Context{Context: &clictx.Context{ProjectRoot: "."}}))

	// 6. Resolved fallbacks when fields are zero/nil.
	emptyProc := &Processor{}
	assert.NotNil(t, emptyProc.ResolvedSecurityContext())
	assert.NotNil(t, emptyProc.ResolvedStorageContext())
	assert.Equal(t, root, emptyProc.ResolvedProjectRoot())

	// 7. wrapContextResult error branch.
	wantErr := errors.New("context build failure")
	wrapped, err := wrapContextResult(nil, wantErr)
	require.ErrorIs(t, err, wantErr)
	assert.Nil(t, wrapped)
}

func TestProcessor_CanModifySystemObject_AndWithProcessorErrors(t *testing.T) {
	t.Parallel()

	builtIn := map[string]any{
		objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyMetadata: map[string]any{
			"built_in": true,
		},
	}

	guestProc := &Processor{secCtx: pkgctx.NewGuestSecurityContext()}
	assert.False(t, guestProc.CanModifySystemObject(builtIn))

	adminSec := pkgctx.NewGuestSecurityContext()
	adminSec.Roles = []string{processorRoleAdmin}
	adminProc := &Processor{secCtx: adminSec}
	assert.True(t, adminProc.CanModifySystemObject(builtIn))

	// WithProcessor returns error when NewProcessor fails.
	wrappedFail := WithProcessor(func(*cobra.Command, []string, *Processor) error {
		return nil
	})
	failInitCmd := &cobra.Command{Use: "fail-init"}
	SetContext(failInitCmd, nil)
	err := wrappedFail(failInitCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create processor")

	// WithProcessor propagates handler error through Guard.
	cmd := &cobra.Command{Use: "fail-handler"}
	cmd.SetContext(WithStorageProvider(pkgctx.NewSystemContext(), &stubGovernorStorage{}))
	SetContext(cmd, ContextForProjectRoot(t.TempDir()))
	handlerErr := errors.New("handler exploded")
	wrappedHandlerErr := WithProcessor(func(*cobra.Command, []string, *Processor) error {
		return handlerErr
	})
	err = wrappedHandlerErr(cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "handler exploded")
}

func TestProcessor_CheckGovernorApproval_ProposedEventCreated(t *testing.T) {
	t.Parallel()

	cmd := &cobra.Command{Use: "gov-create"}
	RequireGovernorApproval(cmd, true)
	cmd.Flags().String("event-id", "", "")

	proc := &Processor{
		storage:      &stubGovernorStorage{createID: "EVT-PROPOSED-1"},
		secCtx:       pkgctx.NewTestSecurityContext(),
		operationCtx: pkgctx.NewSystemContext(),
	}

	err := proc.CheckGovernorApproval(cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Governor approval required")
	assert.Contains(t, err.Error(), "EVT-PROPOSED-1")
}

func TestProcessor_CachePipelineAndAsyncErrorBranches(t *testing.T) {
	// Not parallel because it temporarily registers pkgctx listeners.
	root := t.TempDir()
	var logBuf bytes.Buffer
	destName := "test_processor_coverage_disabled_log"
	router := logging.GetGlobalRouter()
	router.AddDestination(destName, &logBuf, logging.DebugLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))
	t.Cleanup(func() {
		router.RemoveDestination(destName)
		pkgctx.ClearListeners(pkgctx.StatePending)
	})

	cliCtx := ContextForProjectRoot(root)
	cliCtx.Verbose = true
	cliCtx.CacheFreshnessEnabled = true
	opCtx := pkgctx.WithLoggingContext(pkgctx.NewSystemContext(), pkgctx.NewSystemLoggingContext())

	proc := &Processor{
		cliCtx:       cliCtx,
		projectRoot:  root,
		operationCtx: opCtx,
		logger:       logging.GetLoggerFromContext(opCtx),
	}

	// Empty project root on both ctx and proc fails closed.
	emptyRootProc := &Processor{cliCtx: cliCtx, operationCtx: opCtx}
	_, err := emptyRootProc.InvalidateCache(pkgctx.NewCacheInvalidationContext([]string{"GOAL-1"}, "", "reason"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root is required")

	_, err = emptyRootProc.CheckCacheFreshness(pkgctx.NewCacheFreshnessContext("", "reason", "op"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root is required")

	// CheckCacheFreshnessAsync nil context and missing project root return StateFailed.
	nilRes := <-proc.CheckCacheFreshnessAsync(nil)
	assert.Equal(t, pkgctx.StateFailed, nilRes.State)
	emptyAsyncRes := <-emptyRootProc.CheckCacheFreshnessAsync(pkgctx.NewCacheFreshnessContext("", "reason", "op"))
	assert.Equal(t, pkgctx.StateFailed, emptyAsyncRes.State)

	// CheckCacheFreshness when disabled with verbose logging logs skip message.
	disabledCtx := ContextForProjectRoot(root)
	disabledCtx.Verbose = true
	disabledCtx.CacheFreshnessEnabled = false
	disabledProc := &Processor{cliCtx: disabledCtx, projectRoot: root, operationCtx: opCtx, logger: proc.logger}
	cleaned, err := disabledProc.CheckCacheFreshness(pkgctx.NewCacheFreshnessContext(root, "r", "op"))
	require.NoError(t, err)
	assert.Zero(t, cleaned)
	assert.Contains(t, logBuf.String(), "skipped")

	// Register synchronous listeners to exercise result extraction & fallback projectRoot branches.
	pkgctx.ClearListeners(pkgctx.StatePending)
	pkgctx.RegisterListener(pkgctx.StatePending, func(context.Context, any) (any, error) {
		return 3, nil
	}, pkgctx.ListenerConfig{Name: "cache_invalidation", Priority: 1, Required: true})
	pkgctx.RegisterListener(pkgctx.StatePending, func(context.Context, any) (any, error) {
		return map[string]any{"cleaned_count": 4}, nil
	}, pkgctx.ListenerConfig{Name: "cache_freshness", Priority: 2, Required: true})

	invCount, err := proc.InvalidateCache(pkgctx.NewCacheInvalidationContext([]string{"GOAL-1"}, "", "r"))
	require.NoError(t, err)
	assert.Equal(t, 3, invCount)

	freshCount, err := proc.CheckCacheFreshness(pkgctx.NewCacheFreshnessContext("", "r", "op"))
	require.NoError(t, err)
	assert.Equal(t, 4, freshCount)

	// InvalidateCacheAsync with non-nil context completes via pipeline.
	asyncInv := <-proc.InvalidateCacheAsync(pkgctx.NewCacheInvalidationContext([]string{"GOAL-2"}, root, "r"))
	assert.Equal(t, pkgctx.StateCompleted, asyncInv.State)

	// CheckCacheFreshnessAsync with empty ctx.ProjectRoot falls back to proc.projectRoot.
	asyncFresh := <-proc.CheckCacheFreshnessAsync(pkgctx.NewCacheFreshnessContext("", "r", "op"))
	assert.Equal(t, pkgctx.StateCompleted, asyncFresh.State)

	// Failing required listener propagates FinalError through executeContextPipeline.
	pkgctx.ClearListeners(pkgctx.StatePending)
	pkgctx.RegisterListener(pkgctx.StatePending, func(context.Context, any) (any, error) {
		return nil, errors.New("listener pipeline failed")
	}, pkgctx.ListenerConfig{Name: "cache_invalidation", Priority: 1, Required: true})

	_, err = proc.InvalidateCache(pkgctx.NewCacheInvalidationContext([]string{"GOAL-3"}, root, "r"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "listener pipeline failed")

	_, err = proc.CheckCacheFreshness(pkgctx.NewCacheFreshnessContext(root, "r", "op"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "listener pipeline failed")
}

func TestLastDraftPointer_NegativeAndBoundaryCases(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	// Empty inputs are clean no-ops.
	require.NoError(t, WriteLastDraftPointer("", LastDraftScopeObject, objects.KindGoal, "/tmp/x"))
	resolved, err := ResolveLastDraftFile("", LastDraftScopeObject, objects.KindGoal)
	require.NoError(t, err)
	assert.Empty(t, resolved)
	require.NoError(t, ClearLastDraftPointerIfPath("", "/tmp/x"))

	// Missing pointer returns nil / empty.
	ptr, err := ReadLastDraftPointer(tmp)
	require.NoError(t, err)
	assert.Nil(t, ptr)
	resolved, err = ResolveLastDraftFile(tmp, LastDraftScopeObject, objects.KindGoal)
	require.NoError(t, err)
	assert.Empty(t, resolved)
	require.NoError(t, ClearLastDraftPointerIfPath(tmp, filepath.Join(tmp, "unused.yaml")))

	// Corrupted YAML pointer returns parse error.
	ptrPath := LastDraftPointerPath(tmp)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(ptrPath)))
	require.NoError(t, fileutil.WriteFile(ptrPath, []byte(":::bad: [yaml"), paths.FilePerm644))
	_, err = ResolveLastDraftFile(tmp, LastDraftScopeObject, objects.KindGoal)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse last-draft pointer")

	// Unsupported api_version returns error.
	require.NoError(t, fileutil.WriteFile(ptrPath, []byte("api_version: 99\nscope: object\nkind: goal\npath: /tmp/a.yaml\n"), paths.FilePerm644))
	_, err = ResolveLastDraftFile(tmp, LastDraftScopeObject, objects.KindGoal)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported last-draft pointer api_version")

	// Mismatched scope returns empty without error.
	draftFile := filepath.Join(tmp, "draft.yaml")
	require.NoError(t, fileutil.WriteFile(draftFile, []byte("kind: goal\n"), paths.FilePerm644))
	require.NoError(t, WriteLastDraftPointer(tmp, LastDraftScopeInternal, objects.KindGoal, draftFile))
	resolved, err = ResolveLastDraftFile(tmp, LastDraftScopeObject, objects.KindGoal)
	require.NoError(t, err)
	assert.Empty(t, resolved)

	// ClearLastDraftPointerIfPath with different file path leaves pointer intact.
	require.NoError(t, ClearLastDraftPointerIfPath(tmp, filepath.Join(tmp, "other.yaml")))
	ptrAfter, err := ReadLastDraftPointer(tmp)
	require.NoError(t, err)
	require.NotNil(t, ptrAfter)

	// Pointer to directory is rejected.
	dirTarget := filepath.Join(tmp, "adir")
	require.NoError(t, fileutil.MkdirAll(dirTarget, paths.DirPerm755))
	require.NoError(t, WriteLastDraftPointer(tmp, LastDraftScopeObject, objects.KindGoal, dirTarget))
	_, err = ResolveLastDraftFile(tmp, LastDraftScopeObject, objects.KindGoal)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is a directory")

	// Pointer to removed draft file returns missing-file error.
	missingFile := filepath.Join(tmp, "gone.yaml")
	require.NoError(t, WriteLastDraftPointer(tmp, LastDraftScopeObject, objects.KindGoal, missingFile))
	_, err = ResolveLastDraftFile(tmp, LastDraftScopeObject, objects.KindGoal)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "last draft file missing")
}

func TestOutputGuardAndCommandRoot_BoundaryPaths(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Key, "")
	t.Setenv(zqkenv.TestRoot().Key, "")
	t.Chdir(tmp)

	// Empty and "-" pass through without filesystem checks.
	gotEmpty, err := validateOutputPathForRoot(tmp, "   ", false)
	require.NoError(t, err)
	assert.Empty(t, gotEmpty)

	gotDash, err := validateOutputPathForRoot(tmp, "-", false)
	require.NoError(t, err)
	assert.Equal(t, "-", gotDash)

	// Relative path resolves within root; directory target is rejected.
	relSafe, err := validateOutputPathForRoot(tmp, "reports/out.json", false)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(relSafe, filepath.Join("reports", "out.json")))

	subDir := filepath.Join(tmp, "existing-dir")
	require.NoError(t, fileutil.MkdirAll(subDir, paths.DirPerm755))
	_, err = validateOutputPathForRoot(tmp, subDir, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is a directory")

	// Executable file requires --force.
	execFile := filepath.Join(tmp, "run.sh")
	require.NoError(t, fileutil.WriteFile(execFile, []byte("#!/bin/sh\n"), 0o755))
	_, err = validateOutputPathForRoot(tmp, execFile, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "executable file")
	_, err = validateOutputPathForRoot(tmp, execFile, true)
	require.NoError(t, err)

	// resolveOutputGuardRoot falls back to cwd when explicitRoot and project root are empty.
	cwdRoot, err := resolveOutputGuardRoot("")
	require.NoError(t, err)
	expectedCwd, cwdErr := os.Getwd()
	require.NoError(t, cwdErr)
	assert.Equal(t, expectedCwd, cwdRoot)

	// Non-existent root fails EvalSymlinks check.
	_, err = validateOutputPathForRoot(filepath.Join(tmp, "does-not-exist"), "a.txt", false)
	require.Error(t, err)

	// ResolveCommandProjectRoot negative and fallback branches.
	noCtxCmd := &cobra.Command{Use: "no-ctx"}
	SetContext(noCtxCmd, nil)
	_, err = ResolveCommandProjectRoot(noCtxCmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get context")

	cmdEmptyRoot := &cobra.Command{Use: "empty-root"}
	SetContext(cmdEmptyRoot, &Context{Context: &clictx.Context{}, Format: FormatTable})
	_, err = ResolveCommandProjectRoot(cmdEmptyRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	t.Setenv(zqkenv.ProjectRoot().Key, tmp)
	gotRoot, err := ResolveCommandProjectRoot(cmdEmptyRoot)
	require.NoError(t, err)
	assert.Equal(t, tmp, gotRoot)

	// StorageAvailableForOptionalUse with nil command returns false.
	assert.False(t, StorageAvailableForOptionalUse(nil))
}

type stubStreamHandler struct {
	calls int
	errs  []error
}

func (s *stubStreamHandler) Format(any) ([]byte, error) { return []byte("ok"), nil }
func (s *stubStreamHandler) IsStreaming() bool          { return true }
func (s *stubStreamHandler) Validate(any) error         { return nil }
func (s *stubStreamHandler) Stream(_ context.Context, _ any, w io.Writer) error {
	idx := s.calls
	s.calls++
	if idx < len(s.errs) && s.errs[idx] != nil {
		return s.errs[idx]
	}
	_, err := w.Write([]byte("streamed"))
	return err
}

func TestFormatHandler_SanitizeTableAndProseEdges(t *testing.T) {
	t.Parallel()

	// sanitizeNonFiniteFloats handles float32 NaN, +Inf, and finite float32.
	assert.Equal(t, float32(0), sanitizeNonFiniteFloats(float32(math.NaN())))
	assert.Equal(t, float32(0), sanitizeNonFiniteFloats(float32(math.Inf(1))))
	assert.Equal(t, float32(2.5), sanitizeNonFiniteFloats(float32(2.5)))

	// TableFormatHandler handles map["objects"] as []any of maps and []any with non-map.
	th := &TableFormatHandler{}
	outMaps, err := th.Format(map[string]any{
		"objects": []any{
			map[string]any{"id": "OBJ-1", "title": "Alpha"},
			map[string]any{"id": "OBJ-2", "title": "Beta"},
		},
	})
	require.NoError(t, err)
	assert.Contains(t, string(outMaps), "OBJ-1")

	outMixed, err := th.Format(map[string]any{"objects": []any{"not-a-map"}})
	require.NoError(t, err)
	assert.Contains(t, string(outMixed), "not-a-map")

	outSliceMixed, err := th.Format([]any{"scalar-item"})
	require.NoError(t, err)
	assert.Contains(t, string(outSliceMixed), "scalar-item")

	// toRawProse and toMarkdownProse slice/subtitle/statement/prompt_body branches.
	rawSlice := toRawProse([]any{"first", "second"})
	assert.Contains(t, rawSlice, "first\n\n---\n\nsecond")
	rawMap := toRawProse(map[string]any{"title": "T", "subtitle": "Sub", "extra": "val"})
	assert.Contains(t, rawMap, "Sub")

	mdSlice := toMarkdownProse([]any{"one", "two"})
	assert.Contains(t, mdSlice, "one\n\n---\n\ntwo")
	mdStmt := toMarkdownProse(map[string]any{"title": "T", "statement": "Must hold"})
	assert.Contains(t, mdStmt, "Must hold")
	mdPrompt := toMarkdownProse(map[string]any{"title": "T", "prompt_body": "Execute step"})
	assert.Contains(t, mdPrompt, "Execute step")
}

func TestFormatHandlerWithPermissions_StreamRetryAndCancel(t *testing.T) {
	t.Parallel()

	// 1. Retries transient errors across 3 attempts and succeeds on attempt 3.
	transient := &stubStreamHandler{errs: []error{errors.New("temp 1"), errors.New("temp 2"), nil}}
	h := &FormatHandlerWithPermissions{handler: transient, maxRetries: 3, retryDelay: time.Millisecond}
	var buf bytes.Buffer
	require.NoError(t, h.Stream(context.Background(), "payload", &buf))
	assert.Equal(t, 3, transient.calls)
	assert.Equal(t, "streamed", buf.String())

	// 2. Exhausting retries returns wrapped failure.
	alwaysFail := &stubStreamHandler{errs: []error{errors.New("boom"), errors.New("boom")}}
	hFail := &FormatHandlerWithPermissions{handler: alwaysFail, maxRetries: 2, retryDelay: time.Millisecond}
	err := hFail.Stream(context.Background(), "payload", &buf)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "streaming failed after 2 attempts")

	// 3. Permission-denied errors short-circuit without retrying.
	denied := &stubStreamHandler{errs: []error{errors.New("access denied")}}
	hDenied := &FormatHandlerWithPermissions{handler: denied, maxRetries: 3, retryDelay: time.Millisecond}
	err = hDenied.Stream(context.Background(), "payload", &buf)
	require.Error(t, err)
	assert.Equal(t, 1, denied.calls)

	// 4. Context cancellation aborts retry wait cleanly.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	slowFail := &stubStreamHandler{errs: []error{errors.New("retry-me"), nil}}
	hCancel := &FormatHandlerWithPermissions{handler: slowFail, maxRetries: 3, retryDelay: time.Second}
	err = hCancel.Stream(cancelCtx, "payload", &buf)
	require.ErrorIs(t, err, context.Canceled)
}
