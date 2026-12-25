package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	covCLITestErr = "injected cli boundary failure"
	covCLIGoal    = "goal"
)

type covErrWriter struct{}

func (covErrWriter) Write([]byte) (int, error) { return 0, errors.New(covCLITestErr) }

type covErrReader struct{}

func (covErrReader) Read([]byte) (int, error) { return 0, errors.New(covCLITestErr) }

type covPlainLogger struct {
	debugCount int
	warnCount  int
	errCount   int
}

func (l *covPlainLogger) LogDebug(string, ...logging.Field)        { l.debugCount++ }
func (l *covPlainLogger) LogWarning(string, ...logging.Field)      { l.warnCount++ }
func (l *covPlainLogger) LogError(string, error, ...logging.Field) { l.errCount++ }

type covStaticProcessor struct {
	root string
}

func (p covStaticProcessor) ProjectRoot() string               { return p.root }
func (p covStaticProcessor) OperationContext() context.Context { return context.Background() }

type covErrExecStore struct {
	*autoExecMemStore
	updateErr error
}

func (s *covErrExecStore) Update(ctx context.Context, sec *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	return s.autoExecMemStore.Update(ctx, sec, id, updates)
}

func TestCoverageElevationCompletionsFormattingAndTrees(t *testing.T) {
	idx := &objects.SpecIndex{
		Kinds: map[string]objects.SpecKindSummary{
			covCLIGoal: {
				Kind: covCLIGoal,
				Fields: []objects.SpecFieldSummary{
					{Name: "status", Type: "string", EnumValues: []string{"a", "b", "c", "d"}, Filterable: true},
					{Name: "small_enum", EnumValues: []string{"x", "y"}},
					{Name: "min_only", Numeric: true, MinValue: 1},
					{Name: "max_only", Numeric: true, MaxValue: 10},
					{Name: "range_num", Numeric: true, MinValue: 1, MaxValue: 10},
					{Name: "len_max", MaxLength: 50, DisplayLength: 20},
					{Name: "len_min", MinLength: 3},
					{Name: "len_both", MinLength: 2, MaxLength: 8},
					{Name: "traits_only", Traits: []string{"sortable"}},
				},
			},
		},
	}

	if got := BuildFieldCompletionCandidates(idx, "missing_kind", func(objects.SpecFieldSummary) bool { return true }); got != nil {
		t.Errorf("missing kind candidates = %v, want nil", got)
	}
	all := BuildFieldCompletionCandidates(idx, covCLIGoal, func(objects.SpecFieldSummary) bool { return true })
	if len(all) != 9 {
		t.Fatalf("expected 9 field candidates, got %d", len(all))
	}
	if vals := BuildEnumValueCompletions(idx, covCLIGoal, "status", "a"); len(vals) != 1 || vals[0] != "a" {
		t.Errorf("BuildEnumValueCompletions(status, a) = %v", vals)
	}
	if vals := BuildEnumValueCompletions(idx, covCLIGoal, "no_such_field", ""); vals != nil {
		t.Errorf("unknown field enum completions = %v, want nil", vals)
	}

	// SetKindAnnotationTree & ResolveKindArgFromCommand.
	SetKindAnnotationTree(nil, covCLIGoal, objects.FieldKeyKind)
	root := &cobra.Command{Use: "zqk"}
	group := &cobra.Command{Use: covCLIGoal}
	leaf := &cobra.Command{Use: "list"}
	group.AddCommand(leaf)
	root.AddCommand(group)

	if got := ResolveKindArgFromCommand(nil, "zqk"); got != "" {
		t.Errorf("nil cmd kind = %q", got)
	}
	if got := ResolveKindArgFromCommand(leaf, "zqk"); got != covCLIGoal {
		t.Errorf("path-derived kind = %q, want %s", got, covCLIGoal)
	}
	if got := ResolveKindArgFromCommand(leaf, "other"); got != "" {
		t.Errorf("unmatched root kind = %q, want empty", got)
	}
	SetKindAnnotationTree(group, "requirement", objects.FieldKeyKind)
	if got := ResolveKindArgFromCommand(leaf); got != "requirement" {
		t.Errorf("annotated kind = %q, want requirement", got)
	}
	delete(leaf.Annotations, objects.FieldKeyKind)
	if got := ResolveKindArgFromCommand(leaf); got != "requirement" {
		t.Errorf("parent-annotated kind = %q, want requirement", got)
	}

	formatted := FormatFieldCompletionCandidates([]FieldCompletionCandidate{
		{Name: "id", Description: "identifier"},
		{Name: "raw", Description: ""},
	}, "pre,")
	if len(formatted) != 2 || formatted[0] != "pre,id\tidentifier" || formatted[1] != "pre,raw" {
		t.Errorf("FormatFieldCompletionCandidates = %v", formatted)
	}
}

func TestCoverageElevationCompletionsIndexAndKinds(t *testing.T) {
	kinds, dir := CompleteObjectKinds(nil, "")
	if dir != cobra.ShellCompDirectiveNoFileComp || len(kinds) == 0 {
		t.Fatalf("CompleteObjectKinds = (%d, %v)", len(kinds), dir)
	}
	prefixed, prefDir := CompleteObjectKinds(nil, "go")
	if prefDir != cobra.ShellCompDirectiveNoFileComp || len(prefixed) == 0 {
		t.Fatalf("CompleteObjectKinds(go) = (%v, %v)", prefixed, prefDir)
	}
	if afterArg, argDir := CompleteObjectKinds([]string{covCLIGoal}, ""); argDir != cobra.ShellCompDirectiveNoFileComp || len(afterArg) != 0 {
		t.Fatalf("CompleteObjectKinds with arg = (%v, %v)", afterArg, argDir)
	}

	// Empty project root / empty kind nil-index guards.
	emptyRoot := t.TempDir()
	if got, d := CompleteFieldsForKind(emptyRoot, "", nil); got != nil || d != cobra.ShellCompDirectiveNoFileComp {
		t.Errorf("CompleteFieldsForKind empty kind = (%v, %v)", got, d)
	}
	if got, d := CompleteFilterFieldForKind(emptyRoot, covCLIGoal, "status="); got != nil || d != cobra.ShellCompDirectiveNoFileComp {
		t.Errorf("CompleteFilterFieldForKind missing index = (%v, %v)", got, d)
	}
	if got, d := CompleteProjectFieldsForKind(emptyRoot, covCLIGoal, "id,"); got != nil || d != cobra.ShellCompDirectiveNoFileComp {
		t.Errorf("CompleteProjectFieldsForKind missing index = (%v, %v)", got, d)
	}

	// Valid repo root + ResolveKindForCompletion branches.
	specRoot := t.TempDir()
	if err := storage.EnsurePathAliasCacheReady(specRoot); err != nil {
		t.Fatalf("EnsurePathAliasCacheReady: %v", err)
	}
	if absIdx, resolveErr := paths.ResolvePathStrict(specRoot, objects.DefaultSpecIndexPathRef); resolveErr == nil && absIdx != "" {
		sampleIdx := &objects.SpecIndex{
			Kinds: map[string]objects.SpecKindSummary{
				covCLIGoal: {
					Kind: covCLIGoal,
					Fields: []objects.SpecFieldSummary{
						{Name: "status", Type: "string", EnumValues: []string{"planned", "in_progress"}, Filterable: true},
						{Name: "title", Type: "string", Filterable: true},
					},
				},
			},
		}
		if err := fileutil.MkdirAll(filepath.Dir(absIdx), paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll spec index: %v", err)
		}
		rawIdx, err := json.Marshal(sampleIdx)
		if err != nil {
			t.Fatalf("Marshal spec index: %v", err)
		}
		if err := fileutil.WriteFile(absIdx, rawIdx, paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile spec index: %v", err)
		}
		if _, d := CompleteFieldsForKind(specRoot, covCLIGoal, func(f objects.SpecFieldSummary) bool { return f.Filterable }); d != cobra.ShellCompDirectiveNoFileComp {
			t.Errorf("CompleteFieldsForKind directive = %v", d)
		}
		for _, tc := range []string{"", "status=", "status=in", "status:", "tit", "other="} {
			if _, d := CompleteFilterFieldForKind(specRoot, covCLIGoal, tc); d != cobra.ShellCompDirectiveNoFileComp {
				t.Errorf("CompleteFilterFieldForKind(%q) directive = %v", tc, d)
			}
		}
		for _, tc := range []string{"", "id,tit", "stat"} {
			if _, d := CompleteProjectFieldsForKind(specRoot, covCLIGoal, tc); d != cobra.ShellCompDirectiveNoFileComp {
				t.Errorf("CompleteProjectFieldsForKind(%q) directive = %v", tc, d)
			}
		}
	}

	// ResolveKindForCompletion across flag, extra annotation, command path, positional arg, and empty fallback.
	kindFlagCmd := &cobra.Command{Use: "list"}
	kindFlagCmd.Flags().String("kind", covCLIGoal, "")
	if got := ResolveKindForCompletion(kindFlagCmd, nil, nil); got != covCLIGoal {
		t.Errorf("ResolveKindForCompletion flag = %q", got)
	}
	annCmd := &cobra.Command{Use: "list", Annotations: map[string]string{"extra": "epic"}}
	if got := ResolveKindForCompletion(annCmd, nil, nil, "extra"); got != "epic" {
		t.Errorf("ResolveKindForCompletion annotation = %q", got)
	}
	root := &cobra.Command{Use: "zqk"}
	grp := &cobra.Command{Use: "requirement"}
	sub := &cobra.Command{Use: "list"}
	grp.AddCommand(sub)
	root.AddCommand(grp)
	if got := ResolveKindForCompletion(sub, nil, []string{"zqk"}); got != "requirement" {
		t.Errorf("ResolveKindForCompletion path = %q", got)
	}
	if got := ResolveKindForCompletion(&cobra.Command{Use: "plain"}, []string{covCLIGoal}, nil); got != covCLIGoal {
		t.Errorf("ResolveKindForCompletion arg = %q", got)
	}
	if got := ResolveKindForCompletion(nil, nil, nil); got != "" {
		t.Errorf("ResolveKindForCompletion empty = %q", got)
	}
}

func TestCoverageElevationAutoExecBoundaries(t *testing.T) {
	// Resolve target: ATK with linked BLI, ATK without BLI, ATK missing, BLI missing, direct ID, originated fallback, empty error.
	bliObj := map[string]any{
		objects.FieldKeyID:     "BLI-100",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyStatus: "originated",
		"criteria_refs":        []any{"CRIT-100"},
	}
	critObj := map[string]any{
		objects.FieldKeyID:     "CRIT-100",
		objects.FieldKeyKind:   objects.KindCriteria,
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	}
	directObj := map[string]any{
		objects.FieldKeyID:     "CUSTOM-1",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyStatus: "planned",
	}
	atkLinked := map[string]any{
		objects.FieldKeyID:    "ATK-1",
		objects.FieldKeyKind:  objects.KindAgentTask,
		"related_object_refs": []string{"NOTE-1", "BLI-100"},
	}
	atkOrphan := map[string]any{
		objects.FieldKeyID:    "ATK-2",
		objects.FieldKeyKind:  objects.KindAgentTask,
		"related_object_refs": []string{"NOTE-1"},
	}

	mem := newAutoExecMemStore(bliObj, critObj, directObj, atkLinked, atkOrphan)
	pipe := NewAutoExecPipeline(mem)

	var nilCtx context.Context
	if res, err := pipe.Execute(nilCtx, nil, AutoExecOptions{TargetID: "ATK-1", DryRun: true}); err != nil || res.TargetTaskID != "ATK-1" || res.TargetBLIID != "BLI-100" {
		t.Fatalf("Execute ATK-1 = (%+v, %v)", res, err)
	}
	if _, err := pipe.Execute(context.Background(), nil, AutoExecOptions{TargetID: "ATK-2", DryRun: true}); err == nil {
		t.Error("expected error for ATK without BLI")
	}
	if _, err := pipe.Execute(context.Background(), nil, AutoExecOptions{TargetID: "ATK-MISSING", DryRun: true}); err == nil {
		t.Error("expected error for missing ATK")
	}
	if _, err := pipe.Execute(context.Background(), nil, AutoExecOptions{TargetID: "BLI-MISSING", DryRun: true}); err == nil {
		t.Error("expected error for missing BLI")
	}
	if res, err := pipe.Execute(context.Background(), nil, AutoExecOptions{TargetID: "CUSTOM-1", DryRun: true}); err != nil || res.TargetBLIID != "CUSTOM-1" {
		t.Fatalf("Execute direct ID = (%+v, %v)", res, err)
	}

	// Originated fallback + empty discovery error.
	origStore := newAutoExecMemStore(bliObj)
	origPipe := NewAutoExecPipeline(origStore)
	if res, err := origPipe.Execute(context.Background(), nil, AutoExecOptions{DryRun: true}); err != nil || res.TargetBLIID != "BLI-100" {
		t.Fatalf("originated discovery = (%+v, %v)", res, err)
	}
	emptyPipe := NewAutoExecPipeline(newAutoExecMemStore())
	if res, err := emptyPipe.Execute(context.Background(), nil, AutoExecOptions{}); err == nil || res.Status != objects.ObjectStatusFailed {
		t.Fatalf("empty discovery = (%+v, %v)", res, err)
	}

	// Update error on claim + List error on verify + blocked promotion on tryPromoteBLIComplete.
	failUpdate := &covErrExecStore{autoExecMemStore: newAutoExecMemStore(bliObj, critObj), updateErr: errors.New(covCLITestErr)}
	if res, err := NewAutoExecPipeline(failUpdate).Execute(context.Background(), nil, AutoExecOptions{TargetID: "BLI-100"}); err == nil || res.Status != objects.ObjectStatusFailed {
		t.Fatalf("claim update error = (%+v, %v)", res, err)
	}
	promoRes := &AutoExecResult{}
	bliPromote := map[string]any{
		objects.FieldKeyID:              "BLI-100",
		objects.FieldKeyPriorityPlanRef: "PRI-1",
	}
	NewAutoExecPipeline(failUpdate).tryPromoteBLIComplete(context.Background(), pkgctx.NewSystemSecurityContext(), bliPromote, "BLI-100", []string{"CRIT-100"}, promoRes)
	if len(promoRes.Steps) == 0 || promoRes.Steps[0].StepStatus != objects.ObjectStatusBlocked {
		t.Fatalf("expected blocked promotion step, got %+v", promoRes.Steps)
	}
	if s := toStringSlice("single"); len(s) != 1 || s[0] != "single" {
		t.Errorf("toStringSlice(string) = %v", s)
	}
	if s := toStringSlice(123); s != nil {
		t.Errorf("toStringSlice(int) = %v, want nil", s)
	}
}

func TestCoverageElevationTimeoutResettableAndCalculation(t *testing.T) {
	// Resettable timeout: idle shutdown diagnostic (buffer + error writer), idle timeout expiry, ResetTimeout, and fn error.
	hook := NewTimeoutHook()
	var diagBuf bytes.Buffer
	hook.SetIdleShutdownWriter(&diagBuf)
	hook.emitIdleShutdownDiagnostic("mcp serve", 5*time.Second, "idle_timeout")
	if !strings.Contains(diagBuf.String(), "[MCP_WARN]") {
		t.Errorf("expected MCP_WARN diagnostic, got %q", diagBuf.String())
	}
	hook.SetIdleShutdownWriter(covErrWriter{})
	hook.emitIdleShutdownDiagnostic("mcp serve", 5*time.Second, "idle_timeout")

	// Trigger timeout expiry cleanly via context cancellation (zero time.Sleep).
	hook.SetIdleShutdownWriter(&diagBuf)
	if err := hook.wrapCommandWithResettableTimeout(
		context.Background(), "mcp serve", "mcp serve", nil, &CommandContext{},
		func() error {
			<-GetServerContext().Done()
			return nil
		},
		time.Now(), 15*time.Millisecond,
	); err != nil {
		t.Fatalf("idle timeout wrap returned unexpected error: %v", err)
	}

	// Trigger ResetTimeout() and non-nil error return.
	if err := hook.wrapCommandWithResettableTimeout(
		context.Background(), "mcp serve", "mcp serve", nil, &CommandContext{},
		func() error {
			ResetTimeout()
			return errors.New(covCLITestErr)
		},
		time.Now(), 5*time.Second,
	); err == nil {
		t.Error("expected error propagation from wrapCommandWithResettableTimeout")
	}

	// Timeout calculation helpers: EffectiveTimeoutForCommand, ValidateMCPCommandConfig, resolveMCPCommandTimeout.
	var nilHook *TimeoutHook
	if d, src := nilHook.EffectiveTimeoutForCommand("list", nil); d != 0 || src != "" {
		t.Errorf("nil hook EffectiveTimeoutForCommand = (%v, %q)", d, src)
	}
	if err := nilHook.ValidateMCPCommandConfig("mcp serve"); err != nil {
		t.Errorf("nil hook ValidateMCPCommandConfig = %v", err)
	}
	if d, src := hook.EffectiveTimeoutForCommand("object list", nil); d <= 0 || src == "" {
		t.Errorf("EffectiveTimeoutForCommand = (%v, %q)", d, src)
	}
}

func TestCoverageElevationTimeoutCalculationMCPAndErrors(t *testing.T) {
	// MCP config variants: invalid, disabled ("0"), explicit ("3m").
	for _, tc := range []struct {
		yaml    string
		wantErr bool
	}{
		{yaml: "mcp_server:\n  idle_timeout: \"not-a-duration\"\n", wantErr: true},
		{yaml: "mcp_server:\n  idle_timeout: \"0\"\n", wantErr: false},
		{yaml: "mcp_server:\n  idle_timeout: \"3m\"\n", wantErr: false},
	} {
		tmpRoot := t.TempDir()
		cfgPath := filepath.Join(tmpRoot, paths.ProjectDataDir, paths.MCPDir, paths.MCPConfigFile)
		if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(cfgPath, []byte(tc.yaml), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ZQK_PROJECT_ROOT", tmpRoot)
		mcpHook := NewTimeoutHook()
		err := mcpHook.ValidateMCPCommandConfig("mcp serve")
		if (err != nil) != tc.wantErr {
			t.Errorf("ValidateMCPCommandConfig(%q) err=%v wantErr=%v", tc.yaml, err, tc.wantErr)
		}
		if res, ok := mcpHook.resolveMCPCommandTimeout("mcp serve"); !ok || res.duration <= 0 {
			t.Errorf("resolveMCPCommandTimeout(%q) = (%+v, %v)", tc.yaml, res, ok)
		}
	}

	// suggestTimeoutRulePattern, suggestedRaiseDuration, formatTimeoutError all branches.
	if got := suggestTimeoutRulePattern(""); got != "" {
		t.Errorf("empty pattern = %q", got)
	}
	if got := suggestTimeoutRulePattern("zcom --flag"); got != "--flag" {
		t.Errorf("flag-only pattern = %q", got)
	}
	if got := suggestedRaiseDuration(45*time.Second + 500*time.Millisecond); got != 91*time.Second {
		t.Errorf("fractional raise duration = %v", got)
	}
	if got := suggestedRaiseDuration(time.Duration(math.MaxInt64)); got <= 0 {
		t.Logf("overflow raise guard exercised: %v", got)
	}
	for _, res := range []timeoutResolution{
		{source: timeoutSourceChildMaxCap},
		{source: timeoutSourceChildMaxCap, rulePattern: "test run"},
		{source: timeoutSourceConfigRule, rulePattern: "test run"},
		{source: timeoutSourceExplicitFlag},
		{source: timeoutSourceExplicitFlag, rulePattern: "test run"},
		{source: timeoutSourceFallbackDefault},
	} {
		if err := formatTimeoutError(30*time.Second, res, ""); err == nil {
			t.Errorf("formatTimeoutError(%+v) returned nil", res)
		}
	}
}

func TestCoverageElevationCodegenAndBuilders(t *testing.T) {
	// codegen helpers: int64Default, isGoIdentifier, validateGeneratedCommandName, generateFlagCode.
	if got := int64Default(int(5)); got != 5 {
		t.Errorf("int64Default(int) = %d", got)
	}
	if got := int64Default(int64(7)); got != 7 {
		t.Errorf("int64Default(int64) = %d", got)
	}
	if got := int64Default(float64(9)); got != 9 {
		t.Errorf("int64Default(float64) = %d", got)
	}
	if got := int64Default("11"); got != 11 {
		t.Errorf("int64Default(string) = %d", got)
	}
	if got := int64Default(math.NaN()); got != 0 {
		t.Errorf("int64Default(NaN) = %d", got)
	}
	if isGoIdentifier("") || isGoIdentifier("1bad") || isGoIdentifier("a-b") || !isGoIdentifier("good_1") {
		t.Error("isGoIdentifier classification mismatch")
	}
	if err := validateGeneratedCommandName("   "); err == nil {
		t.Error("expected validateGeneratedCommandName to reject blank name")
	}
	if err := validateGeneratedCommandName("../evil"); err == nil {
		t.Error("expected validateGeneratedCommandName to reject path traversal")
	}

	flagSpecs := []FlagSpec{
		{Name: "b1", Short: "b", Type: "bool", Default: "true", Description: "bool str"},
		{Name: "i1", Type: "int", Default: int64(3)},
		{Name: "i2", Type: "int", Default: float64(4)},
		{Name: "i3", Type: "int", Default: "5"},
		{Name: "f1", Type: "float64", Default: float64(1.5)},
		{Name: "f2", Type: "float", Default: int(2)},
		{Name: "f3", Type: "float", Default: int64(3)},
		{Name: "f4", Type: "float", Default: "4.5"},
		{Name: "d1", Type: "duration", Default: "10s"},
		{Name: "sa", Type: "string_array"},
		{Name: "ss", Type: "string_slice"},
		{Name: "st", Type: "string", Default: "hello"},
	}
	for _, fs := range flagSpecs {
		if code := generateFlagCode(fs); code == "" {
			t.Errorf("generateFlagCode(%+v) empty", fs)
		}
	}

	// GenerateCommandBuilderFromYAML errors + valid full spec.
	tmpDir := t.TempDir()
	outDir := filepath.Join(tmpDir, "gen")
	if err := GenerateCommandBuilderFromYAML(filepath.Join(tmpDir, "missing.yaml"), outDir); err == nil {
		t.Error("expected missing YAML error")
	}
	badYAML := filepath.Join(tmpDir, "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte(":\n\t[invalid"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := GenerateCommandBuilderFromYAML(badYAML, outDir); err == nil {
		t.Error("expected invalid YAML parse error")
	}
	validYAML := filepath.Join(tmpDir, "good.yaml")
	specDoc := "name: sample\nshort: Sample cmd\nhidden: true\naliases:\n  - smp\ncommon_flags: true\nflags:\n  - name: limit\n    type: int\n    default: 10\n"
	if err := fileutil.WriteFile(validYAML, []byte(specDoc), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := GenerateCommandBuilderFromYAML(validYAML, outDir); err != nil {
		t.Fatalf("GenerateCommandBuilderFromYAML failed: %v", err)
	}

	// CommandBuilder: applyCustomFlag types, resolveDurationFlagDefault, entitlement hook, ApplyBuilder.
	origEntitlement := CheckEntitlementFunc
	t.Cleanup(func() { CheckEntitlementFunc = origEntitlement })
	CheckEntitlementFunc = func(context.Context, string) error { return errors.New(covCLITestErr) }

	cb := NewCommandBuilder("demo").
		WithEntitlementBundle("pro").
		AddFlag(FlagConfig{Name: "ss", Type: FlagTypeStringSlice}).
		AddFlag(FlagConfig{Name: "map1", Shorthand: "m", Type: FlagTypeStringToString, Default: map[string]string{"a": "b"}}).
		AddFlag(FlagConfig{Name: "map2", Type: FlagTypeStringToString}).
		AddFlag(FlagConfig{Name: "fl", Type: FlagTypeFloat, Default: 1.2}).
		AddFlag(FlagConfig{Name: "dur", Type: FlagTypeDuration, Default: "5s", Required: true})
	built := cb.Build()
	if err := built.PersistentPreRunE(built, nil); err == nil {
		t.Error("expected entitlement check error")
	}
	if resolveDurationFlagDefault("bad") != 0 || resolveDurationFlagDefault(2*time.Second) != 2*time.Second {
		t.Error("resolveDurationFlagDefault mismatch")
	}
	merged := ApplyBuilder(built, &cobra.Command{
		Use: "override", Short: "s", Long: "l", Example: "ex",
		Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return nil },
		Run: func(*cobra.Command, []string) {}, PreRunE: func(*cobra.Command, []string) error { return nil },
		PreRun: func(*cobra.Command, []string) {}, PostRunE: func(*cobra.Command, []string) error { return nil },
		PostRun: func(*cobra.Command, []string) {}, Aliases: []string{"ov"},
	})
	if merged.Use != "override" || len(merged.Aliases) != 1 {
		t.Errorf("ApplyBuilder merge mismatch: use=%q aliases=%v", merged.Use, merged.Aliases)
	}
}

func TestCoverageElevationSpecBuilderAndTraitValidation(t *testing.T) {
	// CommandSpecBuilder: buildHelpBuilder multiline, inline subcommand, empty subcommand, external subcommand & resolveSpecPath.
	tmpRoot := t.TempDir()
	specsDir := filepath.Join(tmpRoot, paths.ProjectDataDir, paths.CLISpecsDir)
	if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	badSpecPath := filepath.Join(specsDir, "invalid.yaml")
	if err := fileutil.WriteFile(badSpecPath, []byte(":\n\t[bad"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	validSubPath := filepath.Join(specsDir, "child.yaml")
	if err := fileutil.WriteFile(validSubPath, []byte("name: child\nshort: Child cmd\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	parentSpec := &CommandSpec{
		Name: "parent", Short: "Parent",
		Help: &HelpSpec{
			Description:  []string{"Line 1", "Line 2"},
			Examples:     []HelpExampleSpec{{Comment: "run", Command: "zqk parent"}},
			ExcludeFlags: []string{"quiet"},
		},
		Subcommands: []SubcommandSpec{
			{Name: "inline", Spec: &CommandSpec{Name: "inline", Short: "Inline"}},
			{Name: "bare"},
			{Name: "ext", SpecRef: "child.yaml"},
		},
	}
	b := NewCommandSpecBuilder(parentSpec).WithProcessor(covStaticProcessor{root: tmpRoot})
	if cmd, err := b.Build(); err != nil || len(cmd.Commands()) != 3 {
		t.Fatalf("CommandSpecBuilder.Build = (%v, %v)", cmd, err)
	}

	// resolveSpecPath error paths + cwd fallback + loadSpecFromFile errors.
	if _, err := b.resolveSpecPath("   "); err == nil {
		t.Error("blank specRef should fail")
	}
	if _, err := b.resolveSpecPath("/etc/passwd"); err == nil {
		t.Error("absolute path outside project root should fail")
	}
	if _, err := b.buildExternalSubcommand("missing.yaml"); err == nil {
		t.Error("missing external spec should fail")
	}
	if _, err := b.buildExternalSubcommand("invalid.yaml"); err == nil {
		t.Error("invalid external YAML should fail")
	}
	cwdBuilder := NewCommandSpecBuilder(&CommandSpec{Name: "cwd", Short: "cwd"})
	if p, err := cwdBuilder.resolveSpecPath("rel.yaml"); err != nil || !strings.HasSuffix(p, "rel.yaml") {
		t.Errorf("cwd resolveSpecPath = (%q, %v)", p, err)
	}
	if crudB := NewCRUDCommandSpecBuilder(nil).WithProcessor(covStaticProcessor{root: tmpRoot}); crudB == nil {
		t.Error("CRUDCommandSpecBuilder WithProcessor returned nil")
	}

	// command_trait_validation.go: unknown kind, trait groups, conditional traits across all Go flag value types.
	if err := ValidateCommandTraits(&CommandSpec{Name: "op", RequiredTraits: []string{"any"}}, "unknown_kind_xyz_999"); err != nil {
		t.Errorf("unknown kind should pass gracefully, got %v", err)
	}
	if err := ValidateCommandTraits(&CommandSpec{Name: "op", RequiredTraitGroups: []string{"nonexistent_group_xyz"}}, covCLIGoal); err == nil {
		t.Error("unknown trait group should fail")
	}
	condSpec := &CommandSpec{
		Name: "op",
		ConditionalTraits: []ConditionalTrait{
			{Flag: "s_empty", Traits: []string{"missing_trait"}},
			{Flag: "slice_empty", Traits: []string{"missing_trait"}},
			{Flag: "bool_false", Traits: []string{"missing_trait"}},
			{Flag: "int_zero", Traits: []string{"missing_trait"}},
			{Flag: "any_nil", Traits: []string{"missing_trait"}},
			{Flag: "slice_set", Traits: []string{"missing_trait_xyz"}},
		},
	}
	flagsMap := map[string]any{
		"s_empty":     "",
		"slice_empty": []string{},
		"bool_false":  false,
		"int_zero":    0,
		"any_nil":     nil,
		"slice_set":   []string{"v"},
	}
	if err := ValidateCommandTraitsWithFlags(condSpec, covCLIGoal, flagsMap); err == nil {
		t.Error("expected missing conditional trait error when slice_set is non-empty")
	}
	if err := ValidateCommandTraitsWithFlags(&CommandSpec{Name: "op", ConditionalTraits: []ConditionalTrait{{Flag: "num", Traits: []string{"missing_trait_xyz"}}}}, covCLIGoal, map[string]any{"num": 5}); err == nil {
		t.Error("expected missing conditional trait error for non-zero int")
	}
	if err := ValidateCommandTraitsWithFlags(&CommandSpec{Name: "op", ConditionalTraits: []ConditionalTrait{{Flag: "flag", Traits: []string{"missing_trait_xyz"}}}}, covCLIGoal, map[string]any{"flag": true}); err == nil {
		t.Error("expected missing conditional trait error for true bool")
	}
	if err := ValidateCommandTraitsWithFlags(&CommandSpec{Name: "op", ConditionalTraits: []ConditionalTrait{{Flag: "custom", Traits: []string{"missing_trait_xyz"}}}}, covCLIGoal, map[string]any{"custom": struct{}{}}); err == nil {
		t.Error("expected missing conditional trait error for non-nil default type")
	}
}

func TestCoverageElevationMetricsStoreAndDataLoaders(t *testing.T) {
	// metrics_store.go + metrics_store_delta.go boundaries.
	if got, err := parseCompactMetricsDate("20261225"); err != nil || got != "20261225" {
		t.Errorf("parseCompactMetricsDate(8) = (%q, %v)", got, err)
	}
	if _, err := parseCompactMetricsDate("2026"); err == nil {
		t.Error("short date should fail")
	}
	if _, err := parseCompactMetricsDate("2026-99-99"); err == nil {
		t.Error("invalid calendar date should fail")
	}

	var nilStore *FileMetricsStore
	if nilStore.WindowDate() != "" || nilStore.validateStorePath() == nil {
		t.Error("nil metrics store guards failed")
	}
	releaseMetricsFileLock(nil)
	if deltaDayUTC(time.Time{}, "2026-12-25") != "2026-12-25" {
		t.Error("deltaDayUTC zero time fallback failed")
	}
	if !isEmptyDelta(commandMetricDelta{}) {
		t.Error("zero delta should be empty")
	}

	// Overflow series key.
	fullMetrics := make(map[string]*CommandMetrics, maxCommandMetricSeries)
	for i := 0; i < maxCommandMetricSeries; i++ {
		fullMetrics[strings.Repeat("k", 1)+string(rune('a'+(i%26)))+strings.Repeat("x", i/26)] = &CommandMetrics{}
	}
	if k, safeCmd := resolveSeriesKey(fullMetrics, "brand_new_cmd", "brand_new_cmd"); k != overflowCommandMetricSeries || safeCmd != overflowCommandMetricSeries {
		t.Errorf("expected overflow series key, got (%q, %q)", k, safeCmd)
	}

	// Store lifecycle: retention<=0 default, Save with pending delta + empty window, RollDay, chmod 0600 repair, rolled day Load.
	mDir := t.TempDir()
	mPath := filepath.Join(mDir, "command_metrics.json")
	chunksDir := filepath.Join(mDir, "chunks")
	store, err := NewFileMetricsStoreWithConfig(mPath, chunksDir, 0)
	if err != nil {
		t.Fatalf("NewFileMetricsStoreWithConfig: %v", err)
	}
	// Pre-create delta log with 0644 to exercise f.Chmod(0600) repair branch in appendDeltaRecord.
	if err := fileutil.WriteFile(store.deltaLogPath(), []byte{}, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.appendDeltaRecord(commandMetricDelta{
		Command:       "object list",
		NormalizedCmd: "object list",
		Duration:      10 * time.Millisecond,
		Timestamp:     time.Now().UTC(),
		Success:       true,
	}); err != nil {
		t.Fatalf("appendDeltaRecord: %v", err)
	}
	store.setInMemoryState(make(map[string]*CommandMetrics), "", 1)
	if err := store.Save(); err != nil {
		t.Fatalf("Save with pending delta: %v", err)
	}
	if err := store.RollDay(""); err != nil {
		t.Fatalf("RollDay empty dateStr: %v", err)
	}
	if err := store.archiveRolledMetrics(nil, "2026-12-25"); err != nil {
		t.Errorf("archiveRolledMetrics empty map: %v", err)
	}
	if err := store.archiveRolledMetrics(map[string]*CommandMetrics{"c": {}}, "bad-date"); err == nil {
		t.Error("archiveRolledMetrics invalid date should fail")
	}

	// Write yesterday's snapshot so Load() exercises state.rolled branch.
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	if err := store.saveMetrics(map[string]*CommandMetrics{"cmd": {Command: "cmd"}}, yesterday); err != nil {
		t.Fatal(err)
	}
	if err := store.Load(); err != nil {
		t.Fatalf("Load rolled day: %v", err)
	}
}

func TestCoverageElevationDataLoadersAndQueryFlags(t *testing.T) {
	mDir := t.TempDir()
	// data_loader.go + update_data_loader.go with non-fluent plain logger.
	plainLog := &covPlainLogger{}
	if got := ParseFieldStrings([]string{"=skip", "k=v"}); got["k"] != "v" || len(got) != 1 {
		t.Errorf("ParseFieldStrings = %v", got)
	}
	if got := ApplyFieldUpdates(nil, map[string]any{"a": 1}); got["a"] != 1 {
		t.Errorf("ApplyFieldUpdates nil target = %v", got)
	}
	if _, _, err := LoadObjectDataFromFile(filepath.Join(mDir, "absent.yaml"), plainLog); err == nil {
		t.Error("LoadObjectDataFromFile missing should fail")
	}
	badYamlFile := filepath.Join(mDir, "bad.yaml")
	if err := fileutil.WriteFile(badYamlFile, []byte(":\n\t[invalid"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadObjectDataFromFile(badYamlFile, plainLog); err == nil {
		t.Error("LoadObjectDataFromFile invalid yaml should fail")
	}
	if _, _, err := ParseFieldFlag("no_separator", plainLog); err == nil {
		t.Error("ParseFieldFlag missing sep should fail")
	}
	if _, _, err := ParseFieldFlag("  =val", plainLog); err == nil {
		t.Error("ParseFieldFlag blank name should fail")
	}
	updCmd := &cobra.Command{Use: "upd"}
	updCmd.Flags().String("file", badYamlFile, "")
	updCmd.Flags().String("data", ":\n\t[invalid", "")
	if _, err := LoadUpdatesFromFile(updCmd, plainLog); err == nil {
		t.Error("LoadUpdatesFromFile invalid yaml should fail")
	}
	if _, err := LoadUpdatesFromData(updCmd, plainLog); err == nil {
		t.Error("LoadUpdatesFromData invalid yaml should fail")
	}
	if got, err := loadUpdatesFromReader(nil, plainLog); err != nil || got != nil {
		t.Errorf("loadUpdatesFromReader(nil) = (%v, %v)", got, err)
	}
	if _, err := loadUpdatesFromReader(covErrReader{}, plainLog); err == nil {
		t.Error("loadUpdatesFromReader err reader should fail")
	}
	if _, err := loadUpdatesFromReader(strings.NewReader(":\n\t[bad"), plainLog); err == nil {
		t.Error("loadUpdatesFromReader bad yaml should fail")
	}
}

func TestCoverageElevationQuickBundleQueryFlagsAndCountOutput(t *testing.T) {
	// quick_bundle.go: invalid YAML, nil BLI, writer error, logger output, creator errors & blank IDs.
	if err := ProcessQuickBundle([]byte(":\n\t[bad"), func(string, map[string]any) (string, error) { return "id", nil }, nil, nil); err == nil {
		t.Error("invalid YAML bundle should fail")
	}
	if err := ProcessQuickBundle([]byte("criteria: []\n"), func(string, map[string]any) (string, error) { return "id", nil }, nil, nil); err == nil {
		t.Error("missing backlog_item should fail")
	}
	bundleYAML := []byte("backlog_item:\n  title: t\ncriteria:\n  - title: c\nagent_tasks:\n  - title: a\n")
	evLogger := logging.NewEventLogger(pkgctx.NewSystemContext())
	if err := ProcessQuickBundle(bundleYAML, func(kind string, _ map[string]any) (string, error) {
		return kind + "-1", nil
	}, covErrWriter{}, evLogger); err != nil {
		t.Fatalf("ProcessQuickBundle with logger+errWriter: %v", err)
	}
	for _, failKind := range []string{objects.KindBacklogItem, objects.KindCriteria, objects.KindAgentTask} {
		if err := ProcessQuickBundle(bundleYAML, func(kind string, _ map[string]any) (string, error) {
			if kind == failKind {
				return "", errors.New(covCLITestErr)
			}
			return kind + "-1", nil
		}, nil, nil); err == nil {
			t.Errorf("expected error when %s creation fails", failKind)
		}
		if err := ProcessQuickBundle(bundleYAML, func(kind string, _ map[string]any) (string, error) {
			if kind == failKind {
				return "   ", nil
			}
			return kind + "-1", nil
		}, nil, nil); err == nil {
			t.Errorf("expected error when %s returns blank ID", failKind)
		}
	}

	// query_flags.go: missing flags error, parseFilter error (fluent & plain logger), fields flag errors & normalization.
	if _, err := ParseQueryFlags(&cobra.Command{Use: "bare"}, nil, nil); err == nil {
		t.Error("ParseQueryFlags on bare command should fail")
	}
	if _, err := FieldsFromCmd(&cobra.Command{Use: "bare"}); err == nil {
		t.Error("FieldsFromCmd on bare command should fail")
	}
	qCmd := &cobra.Command{Use: "list"}
	AddQueryFlags(qCmd)
	if err := qCmd.Flags().Set("filter", "bad"); err != nil {
		t.Fatal(err)
	}
	badParser := func(string) (string, any, error) { return "", nil, errors.New(covCLITestErr) }
	if _, err := ParseQueryFlags(qCmd, evLogger, badParser); err == nil {
		t.Error("expected filter parse error with fluent logger")
	}
	if _, err := ParseQueryFlags(qCmd, &covPlainLogger{}, badParser); err == nil {
		t.Error("expected filter parse error with plain logger")
	}
	qBadFields := &cobra.Command{Use: "list"}
	AddQueryFlags(qBadFields)
	if err := qBadFields.Flags().Set("fields", "-bad"); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseQueryFlags(qBadFields, nil, nil); err == nil {
		t.Error("expected invalid --fields error")
	}
	norm, err := normalizeFieldsFlagValues([]string{" ,id:ID,:empty,id,title"})
	if err != nil || len(norm) != 2 || norm[0] != "id" || norm[1] != "title" {
		t.Errorf("normalizeFieldsFlagValues = (%v, %v)", norm, err)
	}

	// count_output.go: unknown format fallback, empty group key, empty kind, marshal errors.
	groupedRes := &CountResult{
		Groups: map[string][]map[string]any{"": {{"id": "1"}}},
		Meta:   map[string]any{countOutKeyTotalGroups: 1},
	}
	if out, err := OutputCount(groupedRes, "unknown_fmt", "", "status"); err != nil || !strings.Contains(string(out), "(empty)") {
		t.Errorf("OutputCount unknown format = (%q, %v)", string(out), err)
	}
	ungroupedRes := &CountResult{
		Objects: []map[string]any{{"id": "1"}},
		Meta:    map[string]any{"namespace_scope": "all"},
	}
	if out, err := OutputCountTable(ungroupedRes, "", ""); err != nil || !strings.Contains(string(out), "all") {
		t.Errorf("OutputCountTable empty kind = (%q, %v)", string(out), err)
	}
	if _, err := OutputCountJSON(ungroupedRes, ""); err != nil {
		t.Errorf("OutputCountJSON: %v", err)
	}
	if _, err := marshalIndentJSON(func() {}); err == nil {
		t.Error("marshalIndentJSON(func) should fail")
	}
	if _, err := OutputCountDirect(1, OutputFormatJSON, covCLIGoal, map[string]any{"bad": func() {}}); err == nil {
		t.Error("OutputCountDirect invalid JSON meta should fail")
	}
}

func TestCoverageElevationCRUDCommandSpecBuilder(t *testing.T) {
	// CRUDCommandSpecBuilder.Build() with all CRUD flags, help, args, RunE, entitlement, and orchestration annotations.
	if _, err := NewCRUDCommandSpecBuilder(&CRUDCommandSpec{}).Build(); err == nil {
		t.Error("invalid CRUDCommandSpec should fail validation")
	}
	falseVal := false
	minArgs := 1
	crudSpec := &CRUDCommandSpec{
		CommandSpec: CommandSpec{
			Name:                   "delete",
			Short:                  "Delete objects",
			Help:                   &HelpSpec{Description: []string{"Line A", "Line B"}, Examples: []HelpExampleSpec{{Comment: "del", Command: "zqk delete id"}}},
			Args:                   &ArgsSpec{Type: "minimum", Min: &minArgs},
			Flags:                  []FlagSpec{{Name: "extra", Type: "string", Description: "extra"}},
			RunE:                   "do_delete",
			CommonFlags:            false,
			QueryFlags:             true,
			EntitlementBundle:      "mesh",
			RequiresStorage:        &falseVal,
			RequiresSession:        &falseVal,
			RequiresSchedulerCheck: &falseVal,
		},
		OperationType:    "delete",
		DataInput:        true,
		UpdateFlags:      true,
		DryRun:           true,
		Cascade:          true,
		UnlinkReferences: true,
	}
	// Unregistered RunE fails cleanly.
	if _, err := NewCRUDCommandSpecBuilder(crudSpec).Build(); err == nil {
		t.Error("unregistered RunE should fail")
	}
	builder := NewCRUDCommandSpecBuilder(crudSpec)
	builder.RegisterRunE("do_delete", func(*cobra.Command, []string) error { return nil })
	cmd, err := builder.Build()
	if err != nil {
		t.Fatalf("CRUDCommandSpecBuilder.Build: %v", err)
	}
	if cmd.Annotations[annRequiresStorage] != annotationBoolFalse ||
		cmd.Annotations[annRequiresSession] != annotationBoolFalse ||
		cmd.Annotations[annRequiresSchedulerCheck] != annotationBoolFalse {
		t.Errorf("orchestration annotations missing: %v", cmd.Annotations)
	}
	applyOrchestrationFromSpec(nil, &falseVal, &falseVal, &falseVal)
}

func TestCoverageElevationSpecCoverageAndHelpBuilder(t *testing.T) {
	// command_spec_coverage.go: missing dir error, dynamic/admin skips, help child skip, baseline IO boundaries.
	if _, err := AnalyzeCommandSpecCoverage(&cobra.Command{Use: "zqk"}, filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("AnalyzeCommandSpecCoverage missing dir should fail")
	}
	specsDir := t.TempDir()
	adminSpec := filepath.Join(specsDir, "admin", "reset.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(adminSpec), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(adminSpec, []byte("name: reset\nshort: reset\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	root := &cobra.Command{Use: "zqk"}
	root.AddCommand(
		&cobra.Command{Use: "help [command]"},
		&cobra.Command{Use: "object", Short: "dynamic object commands"},
	)
	cov, err := AnalyzeCommandSpecCoverage(root, specsDir)
	if err != nil || cov.LoadedCommandCount != 1 {
		t.Fatalf("AnalyzeCommandSpecCoverage = (%+v, %v)", cov, err)
	}

	badBase := filepath.Join(t.TempDir(), "bad.json")
	if err := fileutil.WriteFile(badBase, []byte("{bad-json"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCommandSpecCoverageBaseline(badBase); err == nil {
		t.Error("LoadCommandSpecCoverageBaseline invalid JSON should fail")
	}
	goodBase := filepath.Join(t.TempDir(), "baseline.json")
	if err := WriteCommandSpecCoverageBaseline(goodBase, CommandSpecCoverage{}); err != nil {
		t.Fatalf("WriteCommandSpecCoverageBaseline nil slices: %v", err)
	}

	// help_builder.go: hidden/excluded/common flag filtering, narrow width clamping, blank paragraph wrap.
	hb := DynamicHelpBuilder("Short", "First paragraph\n\n   \n\nSecond paragraph").
		WithDescription("Appended description").
		ExcludeFlags("excluded-flag")
	hb.includeCommonFlags = false
	hb.terminalWidth = 10
	hCmd := &cobra.Command{Use: "demo"}
	hCmd.Flags().String("hidden-flag", "", "hidden")
	if err := hCmd.Flags().MarkHidden("hidden-flag"); err != nil {
		t.Fatal(err)
	}
	hCmd.Flags().String("excluded-flag", "", "excluded")
	hCmd.Flags().String("format", "table", "common format flag")
	hCmd.Flags().String("visible-flag", "", "visible flag")
	hCmd.AddCommand(&cobra.Command{Use: "very-long-subcommand-name", Short: "Short description for wrapping"})
	if text := hb.BuildForCommand(hCmd); !strings.Contains(text, "visible-flag") || strings.Contains(text, "hidden-flag") {
		t.Errorf("unexpected help output:\n%s", text)
	}
	if wrapped := hb.wrapText("a b c\n\n   ", 0, "                  "); wrapped == "" {
		t.Error("wrapText returned empty string")
	}
}
