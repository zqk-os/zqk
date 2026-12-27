package system

import (
	stdcontext "context"
	"errors"
	"reflect"
	"strings"
	"testing"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/storage"
)

func cov85SpecFixCtx(root, id, kind string, props map[string]any) *AutoFixContext {
	return &AutoFixContext{
		Ctx:    cli.ContextForProjectAndProfile(root, "test"),
		Obj:    &parser.ParsedObject{ID: id, Kind: kind, Properties: props},
		Kind:   kind,
		Logger: logging.GetLoggerFromProfile("test"),
	}
}

func TestCov85CheckSpecFixDefaults_SourcePrecedenceAndProseRefusal(t *testing.T) {
	metric := objects.KindAuditAggregationMetric
	cases := []struct {
		name, kind, field string
		fieldMap          map[string]any
		want              any
		source            string
	}{
		{"checklist prose refused", objects.KindGoal, "title", map[string]any{"checklist": map[string]any{"default": "required at creation"}}, nil, ""},
		{"checklist default", objects.KindGoal, "title", map[string]any{"checklist": map[string]any{"default": "abc"}}, "abc", "field_checklist_default"},
		{"validation default after prose", objects.KindGoal, "title", map[string]any{
			"checklist":  map[string]any{"default": " optional "},
			"validation": map[string]any{"default": "v"},
		}, "v", "field_validation_default"},
		{"enum after prose validation default", objects.KindGoal, "level", map[string]any{
			"validation": map[string]any{"default": "TBD", "enum": []any{"x", "y"}},
		}, "x", "field_enum_first"},
		{"metric schema_version", metric, objects.FieldKeySchemaVersion, map[string]any{}, objects.DefaultSchemaVersion, "metric_safe_default"},
		{"metric metric_type", metric, storage.MetricFieldMetricType, map[string]any{}, storage.StorageMetricTypeSystem, "metric_safe_default"},
		{"metric window start never defaulted", metric, objects.FieldKeyAggregationWindowStart, map[string]any{}, nil, ""},
		{"metric unknown field", metric, "cov85_field", map[string]any{}, nil, ""},
		{"non-metric kind", objects.KindGoal, objects.FieldKeySchemaVersion, map[string]any{}, nil, ""},
		{"status without kind", "", objects.FieldKeyStatus, map[string]any{}, nil, ""},
	}
	for _, tc := range cases {
		got, source, detail := resolveRequiredFieldDefault(tc.kind, tc.field, tc.fieldMap)
		if !reflect.DeepEqual(got, tc.want) || source != tc.source {
			t.Errorf("%s: got (%v, %q), want (%v, %q)", tc.name, got, source, tc.want, tc.source)
		}
		if (source == "") != (detail == "") {
			t.Errorf("%s: detail %q inconsistent with source %q", tc.name, detail, source)
		}
	}
	if v, ok := safeDefaultForInternalMetricKind(metric, objects.FieldKeyEventTypeCounts); !ok || !reflect.DeepEqual(v, map[string]any{}) {
		t.Fatalf("event_type_counts safe default = (%v, %v)", v, ok)
	}
	if extractDefaultValue(map[string]any{"checklist": map[string]any{"default": "null"}}) != nil {
		t.Fatal(`checklist default "null" must not be used`)
	}
	if isDocumentationDefaultProse(42) || !isDocumentationDefaultProse("  tbd ") {
		t.Fatal("isDocumentationDefaultProse must accept trimmed prose strings only")
	}
}

func TestCov85CheckSpecFix_EnumAndModelTierNormalization(t *testing.T) {
	if extractEnumValue(map[string]any{}) != nil || extractEnumValue(map[string]any{"validation": map[string]any{"enum": []any{}}}) != nil {
		t.Fatal("extractEnumValue must return nil without a non-empty enum")
	}
	if _, _, ok := normalizeLegacyModelTier(5); ok {
		t.Fatal("non-string model_tier must not normalize")
	}
	if _, _, ok := normalizeLegacyModelTier("quantum"); ok {
		t.Fatal("unknown model_tier must not normalize")
	}
	if canonical, changed, ok := normalizeLegacyModelTier("tier_1_complex"); !ok || !changed || canonical != string(router.TierHeavy) {
		t.Fatalf("legacy tier_1_complex = (%q, %v, %v)", canonical, changed, ok)
	}
	if _, changed, ok := normalizeLegacyModelTier(string(router.TierFast)); !ok || changed {
		t.Fatal("canonical tier must be an idempotent no-op")
	}
	if canAutoFixModelTier(nil) || !canAutoFixModelTier(map[string]any{objects.FieldKeyModelTier: "tier_3_light"}) {
		t.Fatal("canAutoFixModelTier must only accept legacy values")
	}

	enumMap := map[string]any{"validation": map[string]any{"enum": []any{"alpha", "beta"}}}
	if v, msg := resolveEnumValidationFix("goal", objects.FieldKeyModelTier, "tier_2_simple", enumMap); v != string(router.TierStandard) || !strings.Contains(msg, "legacy model_tier") {
		t.Fatalf("legacy model_tier fix = (%v, %q)", v, msg)
	}
	for _, current := range []any{string(router.TierHeavy), "quantum"} {
		if v, msg := resolveEnumValidationFix("goal", objects.FieldKeyModelTier, current, enumMap); v != nil || msg != "" {
			t.Fatalf("model_tier %v must not be rewritten, got (%v, %q)", current, v, msg)
		}
	}
	if v, msg := resolveEnumValidationFix("goal", "level", "zzz", enumMap); v != "alpha" || !strings.Contains(msg, "first allowed enum value") {
		t.Fatalf("enum fix = (%v, %q)", v, msg)
	}
	if v, msg := resolveEnumValidationFix("goal", "level", "zzz", map[string]any{}); v != nil || msg != "" {
		t.Fatalf("enum fix without enum = (%v, %q)", v, msg)
	}
	if v, msg := resolveMissingRequiredFieldFix("goal", "account_id", map[string]any{}); v != pkgctx.SystemAccountID || !strings.Contains(msg, "system account attribution") {
		t.Fatalf("account_id fix = (%v, %q)", v, msg)
	}
	if v, msg := resolveMissingRequiredFieldFix("goal", "cov85_field", map[string]any{}); v != nil || msg != "" {
		t.Fatalf("unfillable required field = (%v, %q)", v, msg)
	}
	if msg := describeWireTypeNormalization("goal_refs", "G-1", []any{"G-1"}); !strings.Contains(msg, "(reference ID wire type)") {
		t.Fatalf("ref wire-type message = %q", msg)
	}
}

func TestCov85CheckSpecFix_LengthAndPatternStrategies(t *testing.T) {
	saf := NewSpecBasedAutoFixer(cli.ContextForProjectRoot(t.TempDir()), logging.GetLoggerFromProfile("test"))
	strMin := map[string]any{"validation": map[string]any{"min_length": 4}}
	if v, msg := saf.resolveMinLengthFix("goal", "title", "too short", "ab", strMin); v != "ab  " || !strings.Contains(msg, "min_length") {
		t.Fatalf("string min-length fix = (%q, %q)", v, msg)
	}
	arrMin := map[string]any{objects.FieldKeyType: "list", "validation": map[string]any{"min_length": 2}}
	if v, msg := saf.resolveMinLengthFix("goal", "tags", "requires at least 2 items", []any{"a"}, arrMin); reflect.ValueOf(v).Len() != 2 || !strings.Contains(msg, "min_items") {
		t.Fatalf("array min-length fix = (%v, %q)", v, msg)
	}
	if v, msg := saf.resolveMinLengthFix("goal", "title", "too short", "abcd", strMin); v != nil || msg != "" {
		t.Fatalf("satisfied min-length must not change, got (%v, %q)", v, msg)
	}
	strMax := map[string]any{"validation": map[string]any{"max_length": 3}}
	if v, msg := saf.resolveMaxLengthFix("goal", "title", "too long", "abcdef", strMax); v != "abc" || !strings.Contains(msg, "max_length") {
		t.Fatalf("string max-length fix = (%q, %q)", v, msg)
	}
	arrMax := map[string]any{"validation": map[string]any{"max_length": 1}}
	if v, msg := saf.resolveMaxLengthFix("goal", "tags", "exceeds maximum of 1 items", []any{"a", "b"}, arrMax); !reflect.DeepEqual(v, []any{"a"}) || !strings.Contains(msg, "max_items") {
		t.Fatalf("array max-length fix = (%v, %q)", v, msg)
	}
	if v, msg := saf.resolveMaxLengthFix("goal", "title", "too long", "ab", strMax); v != nil || msg != "" {
		t.Fatalf("satisfied max-length must not change, got (%v, %q)", v, msg)
	}

	fixCtx := cov85SpecFixCtx(t.TempDir(), "G-COV85", objects.KindGoal, map[string]any{})
	objMap := map[string]any{"slug": "abc"}
	patternMap := map[string]any{"validation": map[string]any{"pattern": "^[a-z]+$"}}
	if fixed, msg := saf.attemptFixes(fixCtx, objects.KindGoal, "slug", "value does not match pattern", objMap, patternMap); !fixed || objMap["slug"] != "abc" || !strings.Contains(msg, "pattern") {
		t.Fatalf("pattern fix = (%v, %q), slug=%v", fixed, msg, objMap["slug"])
	}
	if fixed, msg := saf.attemptFixes(fixCtx, objects.KindGoal, "title", "display_length exceeds 40", objMap, map[string]any{}); fixed || msg != "" {
		t.Fatalf("display_length violations must not be auto-fixed, got (%v, %q)", fixed, msg)
	}
}

func TestCov85CheckSpecFix_UpdatesMapDemotionAndStorageGuards(t *testing.T) {
	updates := buildSpecFixUpdatesMap(map[string]any{"a": 1, "b": 2}, map[string]any{"a": 3})
	if updates["a"] != 3 || updates["b"] != storage.FieldUnset {
		t.Fatalf("updates map = %v", updates)
	}
	if n := countOriginalSpecValidationErrors(stdcontext.Background(), nil, objects.KindGoal, nil, nil); n != -1 {
		t.Fatalf("nil original object error count = %d, want -1", n)
	}

	root := t.TempDir()
	fixCtx := cov85SpecFixCtx(root, "G-COV85", objects.KindGoal, map[string]any{})
	if normalizeSpecFixStatusDemotion(fixCtx, map[string]any{}, map[string]any{objects.FieldKeyStatus: "active"}) {
		t.Fatal("non-error status is not a demotion")
	}
	alreadyError := map[string]any{objects.FieldKeyStatus: "error"}
	if normalizeSpecFixStatusDemotion(fixCtx, alreadyError, map[string]any{objects.FieldKeyStatus: "error"}) {
		t.Fatal("object already in error is not being demoted")
	}
	base := stdcontext.Background()
	demoted := map[string]any{objects.FieldKeyStatus: "error", objects.FieldKeyNotes: "cov85 broken ref"}
	updateCtx := buildSpecFixUpdateContext(base, objects.KindGoal, map[string]any{objects.FieldKeyStatus: "active"}, demoted, true)
	if got := pkgctx.GetLifecycleBreakGlassReason(updateCtx); got != "autofix demote to error: cov85 broken ref" {
		t.Fatalf("demotion break-glass reason = %q", got)
	}
	if buildSpecFixUpdateContext(base, objects.KindGoal, map[string]any{}, demoted, true) != base {
		t.Fatal("missing original status must not grant break-glass")
	}
	if applySpecFix(fixCtx, map[string]any{}, nil, &systemWave2FuncStorage{}) {
		t.Fatal("nil updated object must not be persisted")
	}

	prev := wave8StorageFactoryProvider
	wave8StorageFactoryProvider = func(stdcontext.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("cov85 storage factory unavailable")
	}
	t.Cleanup(func() { wave8StorageFactoryProvider = prev })
	if applySpecFix(fixCtx, map[string]any{}, map[string]any{"a": 1}, nil) {
		t.Fatal("spec fix must fail when no storage can be opened")
	}
}

func TestCov85CheckSpecFixerMain_GuardsAndFixCommandFallthrough(t *testing.T) {
	root := t.TempDir()
	saf := NewSpecBasedAutoFixer(cli.ContextForProjectRoot(root), logging.GetLoggerFromProfile("test"))
	fixCtx := cov85SpecFixCtx(root, "G-COV85", objects.KindGoal, map[string]any{})
	store := &systemWave2FuncStorage{}

	if ok, msg := saf.ExecuteFixCommandOnly(fixCtx, Issue{}, store); ok || msg != "" {
		t.Fatalf("empty fix command must not execute, got (%v, %q)", ok, msg)
	}
	if ok, msg := saf.ExecuteFixCommandOnly(fixCtx, Issue{FixCommand: "zqk object update G-COV85"}, nil); ok || msg != "" {
		t.Fatalf("nil storage must not execute a fix command, got (%v, %q)", ok, msg)
	}
	if ok, msg, obj := saf.FixInstanceValidationIssueWithStorage(fixCtx, Issue{Category: "schema", Message: "title: is required"}, store); ok || msg != "" || obj != nil {
		t.Fatalf("non instance_validation issues are out of scope, got (%v, %q, %v)", ok, msg, obj)
	}
	bad := Issue{Category: "instance_validation", FixCommand: "not a parsable fix command", Message: "no colon here"}
	for _, sp := range []storage.ObjectStorageProvider{nil, store} {
		if ok, msg, obj := saf.FixInstanceValidationIssueWithStorage(fixCtx, bad, sp); ok || msg != "" || obj != nil {
			t.Fatalf("unparsable fix command and message must not fix (storage=%v)", sp != nil)
		}
	}

	prev := wave9StorageFactoryProvider
	wave9StorageFactoryProvider = func(stdcontext.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("cov85 storage factory unavailable")
	}
	t.Cleanup(func() { wave9StorageFactoryProvider = prev })
	if ok, msg, obj := saf.FixInstanceValidationIssue(fixCtx, Issue{Category: "instance_validation", Message: "no colon"}); ok || msg != "" || obj != nil {
		t.Fatalf("deprecated entry point must fall back to layer 1 and not fix, got (%v, %q, %v)", ok, msg, obj)
	}

	noKind := cov85SpecFixCtx(root, "", "", map[string]any{})
	if ok, msg, obj := saf.fixInstanceValidationIssueLayer1(noKind, Issue{Message: "title: is required"}); ok || msg != "" || obj != nil {
		t.Fatalf("object without a resolvable kind must not fix, got (%v, %q, %v)", ok, msg, obj)
	}
	unknown := cov85SpecFixCtx(root, "", "cov85_unknown_kind", map[string]any{})
	if ok, msg, obj := saf.fixInstanceValidationIssueLayer1(unknown, Issue{Message: "title: is required"}); ok || msg != "" || obj != nil {
		t.Fatalf("kind without a spec must not fix, got (%v, %q, %v)", ok, msg, obj)
	}
}

func TestCov85CheckSpecFixerMain_Layer1RepairsEnumFromSeededSpec(t *testing.T) {
	fixer, root := setupSpecAutoFixerTest(t)
	fixCtx := cov85SpecFixCtx(root, "COV85-JOB", objects.KindSchedulerJob, map[string]any{"log_level": "loud"})

	ok, msg, obj := fixer.fixInstanceValidationIssueLayer1(fixCtx, Issue{Message: `log_level: invalid value "loud", must be one of default, verbose, debug`})
	if !ok || obj["log_level"] != "default" || obj[objects.FieldKeyID] != "COV85-JOB" || obj[objects.FieldKeyKind] != objects.KindSchedulerJob {
		t.Fatalf("layer1 enum repair = (%v, %q, %v)", ok, msg, obj)
	}
	if ok, msg, obj := fixer.fixInstanceValidationIssueLayer1(fixCtx, Issue{Message: "cov85_not_a_field: is required"}); ok || msg != "" || obj != nil {
		t.Fatalf("field absent from spec must not fix, got (%v, %q, %v)", ok, msg, obj)
	}
	if ok, msg, obj := fixer.fixInstanceValidationIssueLayer1(fixCtx, Issue{Message: "log_level: something unrecognized"}); ok || msg != "" || obj != nil {
		t.Fatalf("message matching no strategy must not fix, got (%v, %q, %v)", ok, msg, obj)
	}
}
