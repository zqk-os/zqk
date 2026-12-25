package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cliappctx "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	covAppTestErrMsg  = "injected cliapp boundary failure"
	covAppInvalidKind = "nonexistent_kind_xyz_999"
)

type covExitCoderErr struct {
	code int
	msg  string
}

func (e covExitCoderErr) Error() string { return e.msg }
func (e covExitCoderErr) ExitCode() int { return e.code }

type covFailWriter struct{}

func (covFailWriter) Write([]byte) (int, error) { return 0, errors.New(covAppTestErrMsg) }

type covPermCache struct{ active bool }

func (c covPermCache) IsUserActive(string) bool { return c.active }

type covSpecACL struct{ allow bool }

func (s covSpecACL) CanAccessObject(map[string]any, *pkgctx.SecurityContext) (bool, string) {
	if s.allow {
		return true, ""
	}
	return false, "denied by acl"
}

type covFlushErrWriter struct{ bytes.Buffer }

func (c *covFlushErrWriter) Flush() error { return errors.New(covAppTestErrMsg) }

type covDenyPermChecker struct{ allow bool }

func (c covDenyPermChecker) CheckPermission(context.Context, string, string) (bool, string) {
	return c.allow, "perm denied"
}
func (c covDenyPermChecker) CheckFormatPermission(context.Context, OutputFormat) (bool, string) {
	return c.allow, "format denied"
}
func (c covDenyPermChecker) CheckDataAccess(context.Context, any) (bool, string) {
	return c.allow, "data denied"
}

func newTestKindAnnotKeys() KindAnnotKeys {
	return KindAnnotKeys{
		Validate:  "test.validate",
		Canonical: "test.canonical",
		KindsJSON: "test.kinds_json",
	}
}

func TestCoverageElevationKindValidatePreRunBoundaries(t *testing.T) {
	keys := newTestKindAnnotKeys()

	// Nil command + clearKindOutputAnnotations nil annotations.
	if err := ValidateAnnotatedKind(keys, nil, nil, nil); err != nil {
		t.Fatalf("nil cmd returned error: %v", err)
	}
	bare := &cobra.Command{Use: "bare"}
	clearKindOutputAnnotations(keys, bare)
	if _, ok := KindCanonicalFromPRERun(keys, nil); ok {
		t.Error("nil cmd should not report canonical kind")
	}
	if _, ok := KindCanonicalFromPRERun(keys, bare); ok {
		t.Error("bare cmd should not report canonical kind")
	}
	if _, ok := KindsListFromPRERun(keys, nil); ok {
		t.Error("nil cmd should not report kinds list")
	}

	// KindsListFromPRERun edge cases: empty, invalid JSON, empty array.
	for _, raw := range []string{"", "   ", "{bad-json", "[]"} {
		c := &cobra.Command{Use: "count", Annotations: map[string]string{keys.KindsJSON: raw}}
		if _, ok := KindsListFromPRERun(keys, c); ok {
			t.Errorf("KindsListFromPRERun(%q) should be false", raw)
		}
	}

	// Unknown validation mode hits default no-op branch.
	unknownMode := &cobra.Command{Use: "u", Annotations: map[string]string{keys.Validate: "unknown_mode"}}
	if err := ValidateAnnotatedKind(keys, unknownMode, nil, nil); err != nil {
		t.Fatalf("unknown mode error: %v", err)
	}

	// KindValidatePositional0: empty args, valid kind, invalid kind.
	posCmd := &cobra.Command{Use: "create", Annotations: map[string]string{keys.Validate: KindValidatePositional0}}
	if err := ValidateAnnotatedKind(keys, posCmd, nil, nil); err != nil {
		t.Fatalf("positional0 empty args: %v", err)
	}
	if err := ValidateAnnotatedKind(keys, posCmd, []string{"goal"}, nil); err != nil {
		t.Fatalf("positional0 goal: %v", err)
	}
	if got, ok := KindCanonicalFromPRERun(keys, posCmd); !ok || got != "goal" {
		t.Fatalf("positional0 canonical = (%q, %v)", got, ok)
	}
	if err := ValidateAnnotatedKind(keys, posCmd, []string{covAppInvalidKind}, nil); err == nil {
		t.Error("positional0 invalid kind should fail")
	}

	// KindValidateCountArg0: flag fallback, empty, invalid single, invalid csv.
	countCmd := &cobra.Command{Use: "count", Annotations: map[string]string{keys.Validate: KindValidateCountArg0}}
	countCmd.Flags().String("kind", "", "")
	if err := ValidateAnnotatedKind(keys, countCmd, nil, nil); err != nil {
		t.Fatalf("count empty should succeed: %v", err)
	}
	if err := countCmd.Flags().Set("kind", "goal"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateAnnotatedKind(keys, countCmd, nil, nil); err != nil {
		t.Fatalf("count flag fallback failed: %v", err)
	}
	if list, ok := KindsListFromPRERun(keys, countCmd); !ok || len(list) != 1 || list[0] != "goal" {
		t.Fatalf("count list = (%v, %v)", list, ok)
	}
	if err := ValidateAnnotatedKind(keys, countCmd, []string{covAppInvalidKind}, nil); err == nil {
		t.Error("count invalid single kind should fail")
	}
	if err := ValidateAnnotatedKind(keys, countCmd, []string{"goal," + covAppInvalidKind}, nil); err == nil {
		t.Error("count invalid comma kind should fail")
	}

	// KindValidateUpdateAllKindFlag: --all false vs --all true with positional arg.
	updCmd := &cobra.Command{Use: "update", Annotations: map[string]string{keys.Validate: KindValidateUpdateAllKindFlag}}
	updCmd.Flags().Bool("all", false, "")
	if err := ValidateAnnotatedKind(keys, updCmd, []string{"goal"}, nil); err != nil {
		t.Fatalf("update all=false should succeed: %v", err)
	}
	if err := updCmd.Flags().Set("all", "true"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateAnnotatedKind(keys, updCmd, []string{"goal"}, nil); err != nil {
		t.Fatalf("update all=true positional failed: %v", err)
	}

	// KindValidateInternalListOptional: empty args + non-hook resolution.
	intCmd := &cobra.Command{Use: "list", Annotations: map[string]string{keys.Validate: KindValidateInternalListOptional}}
	if err := ValidateAnnotatedKind(keys, intCmd, nil, nil); err != nil {
		t.Fatalf("internal list empty: %v", err)
	}
	if err := ValidateAnnotatedKind(keys, intCmd, []string{"goal"}, nil); err != nil {
		t.Fatalf("internal list goal: %v", err)
	}

	// KindValidateBulkUpdateFileKind: --file set with zero args.
	bulkCmd := &cobra.Command{Use: "bulk", Annotations: map[string]string{keys.Validate: KindValidateBulkUpdateFileKind}}
	bulkCmd.Flags().String("file", "items.yaml", "")
	if err := ValidateAnnotatedKind(keys, bulkCmd, nil, nil); err != nil {
		t.Fatalf("bulk update missing args should return nil: %v", err)
	}
}

func TestCoverageElevationAsyncProgressBoundaries(t *testing.T) {
	// formatProgressHeartbeatMsg covers all 4 stage/message combinations.
	cases := []struct {
		stage string
		msg   string
		want  string
	}{
		{"spec", "validating", "base — spec: validating"},
		{"", "working", "base — working"},
		{"index", "", "base — index"},
		{"", "", "base"},
	}
	for _, tc := range cases {
		if got := formatProgressHeartbeatMsg("base", tc.stage, tc.msg); got != tc.want {
			t.Errorf("formatProgressHeartbeatMsg(%q,%q) = %q, want %q", tc.stage, tc.msg, got, tc.want)
		}
	}

	newCmd := func(format string) *cobra.Command {
		c := &cobra.Command{Use: "op"}
		c.Flags().String("format", format, "")
		c.Flags().Bool("quiet", false, "")
		return c
	}

	// RunWithAsyncProgress: success path invoking progress callback (both with & without message).
	var stagesSeen int
	if err := RunWithAsyncProgress(newCmd("json"), nil, "object_list", func(cmd *cobra.Command, _ []string) error {
		if cb := pkgctx.GetValidationProgress(cmd.Context()); cb != nil {
			cb("spec", "checking")
			cb("lifecycle", "")
			stagesSeen = 2
		}
		return nil
	}); err != nil {
		t.Fatalf("RunWithAsyncProgress success failed: %v", err)
	}
	if stagesSeen != 2 {
		t.Fatalf("expected progress callback to run, stagesSeen=%d", stagesSeen)
	}

	// Warning exit code 3 path.
	warnErr := covExitCoderErr{code: 3, msg: "warnings present"}
	if err := RunWithAsyncProgress(newCmd("table"), nil, "system_check", func(*cobra.Command, []string) error {
		return warnErr
	}); !errors.Is(err, warnErr) {
		t.Fatalf("expected warnErr passthrough, got %v", err)
	}

	// Normal error path.
	failErr := errors.New(covAppTestErrMsg)
	if err := RunWithAsyncProgress(newCmd("json"), nil, "object_update", func(*cobra.Command, []string) error {
		return failErr
	}); !errors.Is(err, failErr) {
		t.Fatalf("expected failErr passthrough, got %v", err)
	}
}

func TestCoverageElevationSharedSetupBulkAndAutoRestart(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())
	// BuildWorkflowCheckCommand + BindAsyncStorageCommand.
	wfCmd := BuildWorkflowCheckCommand("check", func(*cobra.Command, []string) error { return nil })
	if wfCmd == nil || wfCmd.Use != "check" || wfCmd.RunE == nil {
		t.Fatalf("BuildWorkflowCheckCommand returned invalid command: %+v", wfCmd)
	}
	if wfCmd.Annotations[AnnRequiresStorage] != "true" {
		t.Error("BuildWorkflowCheckCommand should require storage")
	}

	// ProcessorWithProjectRoot fallback success and error.
	ctxCmd := &cobra.Command{Use: "proc"}
	SetContext(ctxCmd, &Context{Context: &cliappctx.Context{ProjectRoot: ""}})
	// Inject a non-nil mock/empty storage? Actually NewProcessor uses Context.Storage if set,
	// or resolves project root via ZQK_PROJECT_ROOT (which is t.TempDir()). Let's clear ProjectRoot on proc!
	proc, root, err := ProcessorWithProjectRoot(ctxCmd, func(*cobra.Command) (string, error) {
		return "/tmp/fallback-root", nil
	})
	if err != nil || proc == nil || root == "" {
		t.Fatalf("ProcessorWithProjectRoot fallback = (%v, %q, %v)", proc, root, err)
	}

	// OutputBulkResult fallback paths when FormatOutput fails (failing writer in context).
	OutputBulkResult(&cobra.Command{Use: "nil"}, nil, "json", "create")
	failCmd := &cobra.Command{Use: "bulk"}
	failCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), covFailWriter{}))
	bulkRes := &storage.BulkResult{
		TotalCount:   1,
		SuccessCount: 0,
		FailureCount: 1,
		Errors: []storage.BulkOperationError{
			{ID: "OBJ-1", Index: 0, Message: "failed"},
		},
	}
	OutputBulkResult(failCmd, bulkRes, "json", "create")
	OutputBulkResult(failCmd, bulkRes, "unsupported_format_xyz", "create")

	// auto_restart: EvaluateCommandSchedulerState without flag + Confirm in test + EnforceSchedulerGuard warn/block.
	noFlagCmd := &cobra.Command{Use: "status"}
	resolved, running, degraded := EvaluateCommandSchedulerState(
		noFlagCmd,
		func(string) string { return "/repo" },
		func(string) bool { return false },
	)
	if resolved != "/repo" || running || degraded {
		t.Fatalf("EvaluateCommandSchedulerState = (%q, %v, %v)", resolved, running, degraded)
	}
	if Confirm("proceed?") {
		t.Error("Confirm should return false in .test binary")
	}
	var warned bool
	if err := EnforceSchedulerGuard(noFlagCmd, SchedulerGuardConfig{
		ResolveRoot:   func(string) string { return "/repo" },
		CheckRunning:  func(string) bool { return false },
		EvaluateGuard: func(bool, bool) (bool, bool) { return false, true },
		OnWarn:        func(*cobra.Command) { warned = true },
	}); err != nil || !warned {
		t.Fatalf("EnforceSchedulerGuard warn = (err=%v, warned=%v)", err, warned)
	}
	if err := EnforceSchedulerGuard(noFlagCmd, SchedulerGuardConfig{
		ResolveRoot:   func(string) string { return "/repo" },
		CheckRunning:  func(string) bool { return false },
		EvaluateGuard: func(bool, bool) (bool, bool) { return true, false },
		BlockedMsg:    "scheduler down",
	}); err == nil || !strings.Contains(err.Error(), "scheduler down") {
		t.Fatalf("EnforceSchedulerGuard block = %v", err)
	}
}

func TestCoverageElevationFormatAndHelpers(t *testing.T) {
	// titleCaseWords + titleCaseSeparator (ASCII + unicode letters/digits/symbols/spaces).
	if got := titleCaseWords("hello_world 42 café\u00a0★test"); !strings.Contains(got, "Hello_world") || !strings.Contains(got, "Café") {
		t.Errorf("titleCaseWords = %q", got)
	}

	// Markdown-to-HTML edge transitions: list->code fence, list->hr, unclosed list, unclosed code block.
	mdCases := []string{
		"- item1\n```\ncode\n```\n- item2\n---\n### Heading\n> quote",
		"- trailing list item",
		"```\nunclosed code",
	}
	for _, md := range mdCases {
		htmlOut := renderMarkdownToHTML(md)
		if htmlOut == "" {
			t.Errorf("empty html for markdown %q", md)
		}
	}

	// helpers.go: IsVerbose/IsQuiet flag fallback, GetTimeout env fallback, EnhanceError, ApplyFlagErrorSuggestions.
	flagCmd := &cobra.Command{Use: "run"}
	flagCmd.Flags().Bool(FlagVerbose, true, "")
	flagCmd.Flags().Bool(FlagQuiet, true, "")
	if !IsVerbose(flagCmd) || !IsQuiet(flagCmd) {
		t.Error("IsVerbose/IsQuiet should fall back to flags when context is nil")
	}

	t.Setenv("ZQK_PRECOMMIT_TIMEOUT", "45s")
	if got := GetTimeout(&cobra.Command{Use: "t"}); got != 45*time.Second {
		t.Errorf("GetTimeout env fallback = %v, want 45s", got)
	}
	t.Setenv("ZQK_PRECOMMIT_TIMEOUT", "")
	if got := GetTimeout(&cobra.Command{Use: "t"}); got != 0 {
		t.Errorf("GetTimeout unset = %v, want 0", got)
	}

	if EnhanceError(flagCmd, nil) != nil {
		t.Error("EnhanceError(nil) should return nil")
	}
	if enhanced := EnhanceError(flagCmd, errors.New("unknown flag: --field")); enhanced == nil {
		t.Error("expected non-nil enhanced error")
	}
	ApplyFlagErrorSuggestions(nil)
	parent := &cobra.Command{Use: "root"}
	child := &cobra.Command{Use: "sub"}
	parent.AddCommand(child)
	ApplyFlagErrorSuggestions(parent)
	if err := child.FlagErrorFunc()(child, errors.New("unknown flag: --field")); err == nil {
		t.Error("expected FlagErrorFunc to return enhanced error")
	}

	// CreateContextWithLoggingProfile all profile branches.
	var nilCtx context.Context
	for _, prof := range []string{"", string(pkgctx.ProfileSystem), string(pkgctx.ProfileAIAgent), string(pkgctx.ProfileDebug), string(pkgctx.ProfileMCP), string(pkgctx.ProfileHuman), "custom"} {
		if ctx := CreateContextWithLoggingProfile(nilCtx, prof); ctx == nil {
			t.Errorf("CreateContextWithLoggingProfile(%q) returned nil", prof)
		}
	}
}

func TestCoverageElevationOutputStreamAndUnknownSubcommand(t *testing.T) {
	// ReadRequiredFileFlag missing file + WriteOutputStream error & valid file.
	root := t.TempDir()
	reqCmd := &cobra.Command{Use: "read"}
	reqCmd.Flags().String("input", filepath.Join(root, "nope.yaml"), "")
	if _, err := ReadRequiredFileFlag(reqCmd, "input"); err == nil {
		t.Error("expected ReadRequiredFileFlag error for missing file")
	}

	streamCmd := &cobra.Command{Use: "stream"}
	SetContext(streamCmd, &Context{Context: &cliappctx.Context{ProjectRoot: root}})
	streamCmd.Flags().String(FlagOutput, filepath.Join(root, "out.txt"), "")
	t.Setenv("ZQK_PROJECT_ROOT", root)
	if err := WriteOutputStream(streamCmd, func(w io.Writer) error {
		_, err := w.Write([]byte("hello"))
		return err
	}); err != nil {
		t.Fatalf("WriteOutputStream valid file: %v", err)
	}
	streamCmdBad := &cobra.Command{Use: "stream"}
	streamCmdBad.Flags().String(FlagOutput, filepath.Join(root, ".git", "blocked"), "")
	if err := WriteOutputStream(streamCmdBad, func(io.Writer) error { return nil }); err == nil {
		t.Error("expected WriteOutputStream to reject protected .git path")
	}

	// FormatOutputAs validation failure, streaming with nil ctx, JSONL error paths, and flushBestEffort.
	var buf bytes.Buffer
	fmtCmd := &cobra.Command{Use: "fmt"}
	fmtCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	if err := FormatOutputAs(fmtCmd, FormatJSON, func() {}); err == nil {
		t.Error("expected FormatOutputAs to fail validation on unmarshalable func")
	}
	if err := FormatOutputWithPermissionChecker(fmtCmd, map[string]any{"k": "v"}, covDenyPermChecker{allow: true}); err != nil {
		t.Fatalf("FormatOutputWithPermissionChecker allowed: %v", err)
	}
	if err := FormatOutputAs(&cobra.Command{Use: "jsonl"}, FormatJSONL, map[string]any{"a": 1}); err != nil {
		t.Fatalf("FormatOutputAs streaming nil ctx: %v", err)
	}
	jsonl := &JSONLFormatHandler{}
	if _, err := jsonl.Format([]any{func() {}}); err == nil {
		t.Error("expected JSONL Format slice error on func")
	}
	if err := jsonl.Stream(context.Background(), []any{map[string]any{"a": 1}}, covFailWriter{}); err == nil {
		t.Error("expected JSONL Stream slice write error")
	}
	if err := jsonl.Stream(context.Background(), map[string]any{"a": 1}, covFailWriter{}); err == nil {
		t.Error("expected JSONL Stream object write error")
	}
	flushBestEffort(&covFlushErrWriter{})

	// unknown_subcommand.go: extractPositionalArgs persistent flags + suggestSubcommands hidden/deprecated/cap + levenshtein empty.
	uRoot := &cobra.Command{Use: "root"}
	uRoot.PersistentFlags().StringP("env", "e", "", "")
	uSub := &cobra.Command{Use: "cmd"}
	uSub.PersistentFlags().StringP("tag", "t", "", "")
	uRoot.AddCommand(uSub)
	gotPos := extractPositionalArgs(uSub, []string{"--tag", "v1", "-t", "v2", "-t=v3", "--env", "prod", "target"})
	if !reflect.DeepEqual(gotPos, []string{"target"}) {
		t.Errorf("extractPositionalArgs persistent = %v", gotPos)
	}

	sRoot := &cobra.Command{Use: "root", DisableSuggestions: true}
	if s := suggestSubcommands(sRoot, "stat"); s != nil {
		t.Errorf("disabled suggestions = %v, want nil", s)
	}
	hRoot := &cobra.Command{Use: "root"}
	hRoot.AddCommand(
		&cobra.Command{Use: "alpha", Hidden: true},
		&cobra.Command{Use: "alphb", Hidden: true},
		&cobra.Command{Use: "alphc", Hidden: true},
		&cobra.Command{Use: "alphd", Hidden: true},
		&cobra.Command{Use: "alphe", Hidden: true, Deprecated: "old"},
	)
	if sugg := suggestSubcommands(hRoot, "alph"); len(sugg) != 3 {
		t.Errorf("hidden suggestions cap = %v, want len 3", sugg)
	}
	if levenshteinDistance("", "abc") != 3 || levenshteinDistance("abc", "") != 3 {
		t.Error("levenshteinDistance empty string boundary mismatch")
	}
}

func TestCoverageElevationDraftPointerAndPermissions(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())
	// last_draft_pointer.go error paths & rerun hints.
	for _, scope := range []string{LastDraftScopeObject, LastDraftScopeInternal, LastDraftScopeBundle, LastDraftScopeSwarm, "other"} {
		if hint := lastDraftRerunHint(scope, "goal"); hint == "" {
			t.Errorf("lastDraftRerunHint(%q) empty", scope)
		}
	}

	blockedRoot := t.TempDir()
	draftsFile := filepath.Join(blockedRoot, paths.ProjectDataDir, paths.DraftsDir)
	if err := fileutil.MkdirAll(filepath.Dir(draftsFile), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(draftsFile, []byte("file-not-dir"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := WriteLastDraftPointer(blockedRoot, LastDraftScopeObject, "goal", filepath.Join(blockedRoot, "d.yaml")); err == nil {
		t.Error("expected WriteLastDraftPointer EnsureDir error")
	}

	dirPtrRoot := t.TempDir()
	ptrPath := LastDraftPointerPath(dirPtrRoot)
	if err := fileutil.MkdirAll(ptrPath, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLastDraftPointer(dirPtrRoot); err == nil {
		t.Error("expected ReadLastDraftPointer error when pointer path is a directory")
	}
	if err := WriteLastDraftPointer(dirPtrRoot, LastDraftScopeObject, "goal", filepath.Join(dirPtrRoot, "d.yaml")); err == nil {
		t.Error("expected WriteLastDraftPointer Rename error when target is a directory")
	}

	// MCPPermissionCheckerAdapter uncovered paths.
	nilAdapter := NewMCPPermissionCheckerAdapter(nil, nil, nil)
	if ok, reason := nilAdapter.CheckFormatPermission(context.Background(), FormatJSON); ok || reason == "" {
		t.Errorf("nil secCtx CheckFormatPermission = (%v, %q)", ok, reason)
	}
	inactiveAdapter := NewMCPPermissionCheckerAdapter(covPermCache{active: false}, covSpecACL{allow: true}, &pkgctx.SecurityContext{AccountID: "u1"})
	if ok, reason := inactiveAdapter.CheckFormatPermission(context.Background(), FormatJSON); ok || reason == "" {
		t.Errorf("inactive user CheckFormatPermission = (%v, %q)", ok, reason)
	}
	dataAdapter := NewMCPPermissionCheckerAdapter(covPermCache{active: true}, covSpecACL{allow: true}, &pkgctx.SecurityContext{AccountID: "u1"})
	type sampleObj struct {
		ID string `json:"id"`
	}
	for _, sample := range []any{func() {}, sampleObj{ID: "1"}, []sampleObj{{ID: "1"}, {ID: "2"}}, 42} {
		if ok, reason := dataAdapter.CheckDataAccess(context.Background(), sample); !ok || reason != "" {
			t.Errorf("CheckDataAccess(%T) = (%v, %q), want allowed", sample, ok, reason)
		}
	}
}

func TestCoverageElevationFieldParserAndProcessor(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())
	// FieldParser uncovered branches.
	fp := NewFieldParser(logging.NewEventLogger(pkgctx.NewSystemContext()))
	if _, err := fp.ParseFieldFlags([]string{"invalid_no_sep"}); err == nil {
		t.Error("ParseFieldFlags should fail on invalid syntax")
	}
	if _, err := fp.ParseFieldFlags([]string{"tags+=extra"}); err == nil {
		t.Error("ParseFieldFlags should reject += append operator")
	}
	if _, err := fp.ParseFieldFlagsWithAppend([]string{"invalid_no_sep"}, nil); err == nil {
		t.Error("ParseFieldFlagsWithAppend should fail on invalid syntax")
	}
	appended, err := fp.ParseFieldFlagsWithAppend([]string{"count+=42", "title=hello"}, map[string]any{"count": 1})
	if err != nil || appended["title"] != "hello" || !strings.Contains(appended["count"].(string), "42") {
		t.Fatalf("ParseFieldFlagsWithAppend = (%v, %v)", appended, err)
	}

	// Processor: StorageServices & WithProcessor.
	badProcRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badProcRoot, paths.ProjectDataDir), []byte("file-blocks-zqk-dir"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	badProcCmd := &cobra.Command{Use: "bad-proc"}
	SetContext(badProcCmd, &Context{Context: &cliappctx.Context{ProjectRoot: badProcRoot}})
	if _, _, _, _, err := StorageServices(badProcCmd); err == nil {
		t.Error("StorageServices with invalid project root should fail")
	}
	validCmd := &cobra.Command{Use: "valid-storage"}
	SetContext(validCmd, &Context{Context: &cliappctx.Context{ProjectRoot: t.TempDir()}})
	proc, opCtx, secCtx, sp, err := StorageServices(validCmd)
	if err != nil || proc == nil || opCtx == nil || secCtx == nil || sp == nil {
		t.Fatalf("StorageServices valid cmd failed: proc=%v sp=%v err=%v", proc, sp, err)
	}

	wrappedOK := WithProcessor(func(_ *cobra.Command, _ []string, p *Processor) error {
		if p == nil {
			return errors.New("nil proc")
		}
		return nil
	})
	if err := wrappedOK(validCmd, nil); err != nil {
		t.Fatalf("WithProcessor valid cmd: %v", err)
	}
	if err := wrappedOK(badProcCmd, nil); err == nil {
		t.Error("WithProcessor with invalid project root should fail")
	}
	wrappedErr := WithProcessor(func(*cobra.Command, []string, *Processor) error {
		return errors.New(covAppTestErrMsg)
	})
	if err := wrappedErr(validCmd, nil); err == nil {
		t.Error("WithProcessor should propagate handler error")
	}
}
