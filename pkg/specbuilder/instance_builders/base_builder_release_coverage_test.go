package instance_builders

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestBaseInstanceBuilder_BuildAppliesIdentityAndMetricDefaults(t *testing.T) {
	b := NewBaseInstanceBuilder(objects.KindBacklogItem, "1.0.0", nil, nil)
	if _, err := b.Build(); err == nil || !strings.Contains(err.Error(), "id is required") {
		t.Fatalf("Build without id error = %v", err)
	}

	b.SetID("BLI-BUILD-001")
	b.SetStatus("planned")
	b.SetTitle("Builder title")
	if b.GetKind() != objects.KindBacklogItem || b.GetSchemaVersion() != "1.0.0" {
		t.Errorf("kind/version = %q/%q", b.GetKind(), b.GetSchemaVersion())
	}
	event := b.ToEventMap()
	if event[objects.FieldKeyID] != "BLI-BUILD-001" || event[objects.FieldKeyStatus] != "planned" || event[objects.FieldKeyTitle] != "Builder title" {
		t.Errorf("event map = %#v", event)
	}
	if _, ok := event[objects.FieldKeyKind]; ok {
		t.Errorf("event map should not add kind: %#v", event)
	}

	instance, err := b.Build()
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if instance[objects.FieldKeyKind] != objects.KindBacklogItem || instance[objects.FieldKeySchemaVersion] != "1.0.0" {
		t.Errorf("built instance identity = %#v", instance)
	}
	for _, key := range []string{objects.FieldKeyCreatedAt, objects.FieldKeyUpdatedAt, objects.FieldKeyCreatedBy, objects.FieldKeyUpdatedBy} {
		if v, _ := instance[key].(string); v == "" {
			t.Errorf("built instance missing %s: %#v", key, instance)
		}
	}
	if _, err := b.Build(); err == nil {
		t.Error("Build should reset fields, so a second build without an id must fail")
	}

	metric := NewBaseInstanceBuilder(objects.KindCommandMetric, "1.0.0", nil, nil)
	metric.ID("CM-001")
	built, err := metric.Build()
	if err != nil {
		t.Fatalf("metric build failed: %v", err)
	}
	if built[objects.FieldKeyNamespaceID] != metricDefaultNamespaceID ||
		built[objects.FieldKeyOriginProject] != metricDefaultOriginValue ||
		built[objects.FieldKeyOriginSystem] != metricDefaultOriginValue ||
		built[objects.FieldKeyStatus] != metricDefaultStatus {
		t.Errorf("metric defaults = %#v", built)
	}

	custom := NewBaseInstanceBuilder(objects.KindBaseMetric, "1.0.0", nil, nil)
	custom.ID("BM-001")
	custom.Status("completed")
	custom.SetField(objects.FieldKeyCreatedBy, "acct:custom")
	built, err = custom.Build()
	if err != nil {
		t.Fatalf("custom metric build failed: %v", err)
	}
	if built[objects.FieldKeyStatus] != "completed" || built[objects.FieldKeyCreatedBy] != "acct:custom" {
		t.Errorf("explicit metric values were overwritten: %#v", built)
	}
}

func TestBaseInstanceBuilder_YAMLAndSequenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	b := NewBaseInstanceBuilder(objects.KindBacklogItem, "1.0.0", []string{"id", "title", "note"}, nil)

	yamlPath := filepath.Join(dir, "nested", "instance.yaml")
	instance := map[string]any{"id": "BLI-YAML-001", "title": "YAML title"}
	if err := b.WriteToYAML(instance, yamlPath); err != nil {
		t.Fatalf("WriteToYAML failed: %v", err)
	}
	loaded, err := b.LoadFromYAML(yamlPath)
	if err != nil {
		t.Fatalf("LoadFromYAML failed: %v", err)
	}
	if !reflect.DeepEqual(loaded, instance) {
		t.Errorf("YAML round trip = %#v, want %#v", loaded, instance)
	}

	if err := b.WriteToYAML(instance, " "); err == nil {
		t.Error("WriteToYAML with blank path should fail")
	}
	if _, err := b.LoadFromYAML(""); err == nil {
		t.Error("LoadFromYAML with blank path should fail")
	}
	if _, err := b.LoadFromYAML(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Error("LoadFromYAML with missing file should fail")
	}
	invalid := filepath.Join(dir, "invalid.yaml")
	if err := fileutil.WriteStandardFile(invalid, []byte("id: [unterminated\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.LoadFromYAML(invalid); err == nil {
		t.Error("LoadFromYAML with invalid YAML should fail")
	}
	emptyFile := filepath.Join(dir, "empty.yaml")
	if err := fileutil.WriteStandardFile(emptyFile, nil); err != nil {
		t.Fatal(err)
	}
	if loaded, err := b.LoadFromYAML(emptyFile); err != nil || loaded == nil || len(loaded) != 0 {
		t.Errorf("empty YAML = %#v, err=%v; want empty map", loaded, err)
	}

	seqPath := filepath.Join(dir, "seq", "instance.seq")
	seqInstance := map[string]any{
		"id":    "BLI-SEQ-001",
		"title": "a|b\\c\nd\re",
	}
	if err := b.WriteToSequence(seqInstance, seqPath); err != nil {
		t.Fatalf("WriteToSequence failed: %v", err)
	}
	raw, err := fileutil.ReadFile(seqPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "BLI-SEQ-001|a\\|b\\\\c\\nd\\re|\n" {
		t.Errorf("sequence file = %q", string(raw))
	}
	seqLoaded, err := b.LoadFromSequence(seqPath)
	if err != nil {
		t.Fatalf("LoadFromSequence failed: %v", err)
	}
	if seqLoaded["id"] != "BLI-SEQ-001" || seqLoaded["title"] != seqInstance["title"] || seqLoaded["note"] != "" {
		t.Errorf("sequence round trip = %#v", seqLoaded)
	}
	if err := b.WriteToSequence(seqInstance, ""); err == nil {
		t.Error("WriteToSequence with blank path should fail")
	}
	if _, err := b.LoadFromSequence(filepath.Join(dir, "missing.seq")); err == nil {
		t.Error("LoadFromSequence with missing file should fail")
	}
}

func TestSequenceEscaping_HandlesEscapesAndDelimiters(t *testing.T) {
	for _, value := range []string{"plain", "pipe|inside", `back\slash`, "line\nbreak", "cr\rreturn", `\|mixed`} {
		if got := unescapeSequenceValue(escapeSequenceValue(value)); got != value {
			t.Errorf("escape round trip of %q = %q", value, got)
		}
	}
	if got := unescapeSequenceValue(`unknown\q and trailing\`); got != `unknown\q and trailing\` {
		t.Errorf("unknown and trailing escapes = %q", got)
	}
	if got := splitSequenceLine(`a\|b|c\\d|`); !reflect.DeepEqual(got, []string{"a|b", `c\\d`, ""}) {
		t.Errorf("splitSequenceLine = %#v", got)
	}
}

func TestFieldPlaceholders_FollowFieldTypeAndName(t *testing.T) {
	required := func(v any) map[string]any { return map[string]any{"required": v} }
	cases := []struct {
		def  map[string]any
		want bool
	}{
		{map[string]any{}, false},
		{map[string]any{"validation": map[string]any{}}, false},
		{map[string]any{"validation": required(true)}, true},
		{map[string]any{"validation": required(false)}, false},
		{map[string]any{"validation": required("TRUE")}, true},
		{map[string]any{"validation": required("no")}, false},
		{map[string]any{"validation": required(1)}, false},
	}
	for _, tc := range cases {
		if got := fieldIsRequired(tc.def); got != tc.want {
			t.Errorf("fieldIsRequired(%#v) = %v, want %v", tc.def, got, tc.want)
		}
	}

	enum := map[string]any{"type": "enum", "validation": map[string]any{"enum": []any{"", 3, "active"}}}
	if got := placeholderValueForField("status", enum); got != "active" {
		t.Errorf("enum placeholder = %#v", got)
	}
	if got := placeholderValueForField("status", map[string]any{"type": "enum"}); got != templateLoremIpsum {
		t.Errorf("enum without values = %#v", got)
	}
	expectations := []struct {
		name string
		typ  string
		want any
	}{
		{"count", "integer", 0},
		{"count", "int", 0},
		{"ratio", "number", 0.0},
		{"ratio", "float", 0.0},
		{"enabled", "boolean", false},
		{"enabled", "bool", false},
		{"when", "timestamp", templatePlaceholderTime},
		{"when", "datetime", templatePlaceholderTime},
		{"ref", "id", templatePlaceholderID},
		{"ref", "identifier", templatePlaceholderID},
		{"created_at", "string", templatePlaceholderTime},
		{"owner_id", "string", templatePlaceholderID},
		{"title", "string", templateLoremIpsum},
	}
	for _, tc := range expectations {
		if got := placeholderValueForField(tc.name, map[string]any{"type": tc.typ}); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("placeholder for %s (%s) = %#v, want %#v", tc.name, tc.typ, got, tc.want)
		}
	}
	if got := placeholderValueForField("items", map[string]any{"type": "array"}); !reflect.DeepEqual(got, []any{templateLoremIpsum}) {
		t.Errorf("array placeholder = %#v", got)
	}
	if got := placeholderValueForField("meta", map[string]any{"type": "map"}); !reflect.DeepEqual(got, map[string]any{"example_key": templateLoremIpsum}) {
		t.Errorf("map placeholder = %#v", got)
	}
	if !IsChronoFieldName("updated_at") || IsChronoFieldName("title") {
		t.Error("IsChronoFieldName classification is incorrect")
	}
	if !IsIDFieldName("id") || !IsIDFieldName("goal_id") || IsIDFieldName("identity") {
		t.Error("IsIDFieldName classification is incorrect")
	}
}

func TestBuildRequiredTemplate_IncludesRequiredFieldsAndSerializes(t *testing.T) {
	b := NewBaseInstanceBuilder(objects.KindBacklogItem, "1.0.0", nil, nil)
	template, err := b.BuildRequiredTemplate()
	if err != nil {
		t.Fatalf("BuildRequiredTemplate failed: %v", err)
	}
	if template[objects.FieldKeyID] != templatePlaceholderID || template[objects.FieldKeyKind] != objects.KindBacklogItem || template[objects.FieldKeySchemaVersion] != "1.0.0" {
		t.Errorf("template identity fields = %#v", template)
	}
	if _, ok := template[objects.FieldKeyTitle]; !ok {
		t.Errorf("backlog item template should include required title: %#v", template)
	}

	yamlText, err := b.BuildRequiredTemplateYAML()
	if err != nil {
		t.Fatalf("BuildRequiredTemplateYAML failed: %v", err)
	}
	var fromYAML map[string]any
	if err := yaml.Unmarshal([]byte(yamlText), &fromYAML); err != nil {
		t.Fatalf("template YAML invalid: %v\n%s", err, yamlText)
	}
	if fromYAML[objects.FieldKeyID] != templatePlaceholderID {
		t.Errorf("template YAML = %s", yamlText)
	}

	jsonText, err := b.BuildRequiredTemplateJSON()
	if err != nil {
		t.Fatalf("BuildRequiredTemplateJSON failed: %v", err)
	}
	var fromJSON map[string]any
	if err := json.Unmarshal([]byte(jsonText), &fromJSON); err != nil {
		t.Fatalf("template JSON invalid: %v\n%s", err, jsonText)
	}
	if fromJSON[objects.FieldKeyKind] != objects.KindBacklogItem {
		t.Errorf("template JSON = %s", jsonText)
	}

	task := NewBaseInstanceBuilder(objects.KindAgentTask, "1.0.0", nil, nil)
	taskTemplate, err := task.BuildRequiredTemplate()
	if err != nil {
		t.Fatalf("agent task template failed: %v", err)
	}
	if _, ok := taskTemplate[objects.FieldKeyArtifacts]; !ok {
		t.Errorf("agent task template should include artifacts: %#v", taskTemplate)
	}

	missing := NewBaseInstanceBuilder("kind_without_spec_for_template", "1.0.0", nil, nil)
	if _, err := missing.BuildRequiredTemplate(); err == nil {
		t.Error("template for unknown kind should fail")
	}
	if _, err := missing.BuildRequiredTemplateYAML(); err == nil {
		t.Error("YAML template for unknown kind should fail")
	}
	if _, err := missing.BuildRequiredTemplateJSON(); err == nil {
		t.Error("JSON template for unknown kind should fail")
	}
}
