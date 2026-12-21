package validation

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeIDSpec(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseCoverageExtraIDPatternSpecLoading(t *testing.T) {
	specs := t.TempDir()
	writeIDSpec(t, filepath.Join(specs, "release_widget.yaml"), `ontology: release_widget
kind: release_widget
id_template: RW-{sequence}
id_prefixes:
  - RW-
title: ignored
description: |
  multiline text
fields:
  title:
    type: string
  id:
    type: string
    validation:
      pattern: "^RW-[0-9]+$"
`)
	writeIDSpec(t, filepath.Join(specs, "nested", "release_gadget.yml"), "kind: release_gadget\nid_template: RG-{sequence}\n")
	writeIDSpec(t, filepath.Join(specs, "release_pattern.yaml"), "ontology: release_pattern\nfields:\n  id:\n    validation:\n      pattern: \"^RP-[0-9]+$\"\n")
	writeIDSpec(t, filepath.Join(specs, "no_identity.yaml"), "title: no ontology\n")
	writeIDSpec(t, filepath.Join(specs, "broken.yaml"), "ontology: [\n")
	writeIDSpec(t, filepath.Join(specs, "._release_widget.yaml"), "ontology: appledouble\n")
	writeIDSpec(t, filepath.Join(specs, "notes.txt"), "ontology: ignored\n")
	writeIDSpec(t, filepath.Join(specs, "document.yaml"), "---\nontology: release_document\nid_prefixes:\n  - RD-\n")

	v := NewIDValidator(specs)
	if err := v.EnsurePatternForKind("release_widget"); err != nil {
		t.Fatalf("ensure widget pattern: %v", err)
	}
	v.mu.RLock()
	widget := v.patterns["release_widget"]
	v.mu.RUnlock()
	if widget == nil || widget.Pattern != "^RW-[0-9]+$" {
		t.Fatalf("widget pattern = %+v", widget)
	}
	if err := v.EnsurePatternForKind("release_widget"); err != nil {
		t.Fatalf("cached widget pattern: %v", err)
	}

	if got := findSpecFileForKind(specs, "release_gadget"); got != filepath.Join(specs, "nested", "release_gadget.yml") {
		t.Fatalf("nested spec path = %q", got)
	}
	if got := findSpecFileForKind(specs, "release_widget"); got != filepath.Join(specs, "release_widget.yaml") {
		t.Fatalf("direct spec path = %q", got)
	}
	if got := findSpecFileForKind(specs, "missing_kind"); got != "" {
		t.Fatalf("missing spec path = %q", got)
	}
	if got := findSpecFileForKind(filepath.Join(specs, "absent"), "release_widget"); got != "" {
		t.Fatalf("missing directory spec path = %q", got)
	}

	if err := v.EnsurePatternForKind("release_gadget"); err != nil {
		t.Fatalf("ensure nested gadget pattern: %v", err)
	}
	config, err := v.parseSpecFile(filepath.Join(specs, "nested", "release_gadget.yml"))
	if err != nil || config == nil || config.Kind != "release_gadget" || config.Template != "RG-{sequence}" {
		t.Fatalf("gadget config = %+v, err %v", config, err)
	}
	if len(config.Prefixes) == 0 || config.Prefixes[0] != "RG-" {
		t.Fatalf("gadget prefixes = %v", config.Prefixes)
	}
	config, err = v.parseSpecFile(filepath.Join(specs, "release_pattern.yaml"))
	if err != nil || config == nil || config.Pattern != "^RP-[0-9]+$" {
		t.Fatalf("pattern config = %+v, err %v", config, err)
	}
	config, err = v.parseSpecFile(filepath.Join(specs, "no_identity.yaml"))
	if err != nil || config != nil {
		t.Fatalf("spec without identity = %+v, err %v", config, err)
	}
	if _, err := v.parseSpecFile(filepath.Join(specs, "broken.yaml")); err == nil {
		t.Fatal("broken spec parsed")
	}
	if _, err := v.parseSpecFile(filepath.Join(specs, "missing.yaml")); err == nil {
		t.Fatal("missing spec parsed")
	}

	patterns, err := v.loadPatternsFromSpecsUnlocked(specs)
	if err != nil {
		t.Fatalf("load specs: %v", err)
	}
	for _, kind := range []string{"release_widget", "release_gadget", "release_pattern", "release_document"} {
		if patterns[kind] == nil {
			t.Errorf("pattern for %s was not loaded: %v", kind, patterns)
		}
	}
	if patterns["appledouble"] != nil {
		t.Fatal("AppleDouble file was loaded as a spec")
	}
	if _, err := v.loadPatternsFromSpecsUnlocked(filepath.Join(specs, "absent")); err == nil {
		t.Fatal("missing specs directory loaded")
	}

	if err := v.loadAndMergePatterns(func() (map[string]*IDPatternConfig, error) {
		return map[string]*IDPatternConfig{"merged_kind": {Kind: "merged_kind", Prefixes: []string{"MK-"}}}, nil
	}); err != nil {
		t.Fatalf("merge patterns: %v", err)
	}
	if v.patterns["merged_kind"] == nil {
		t.Fatal("merged pattern missing")
	}
	if err := v.loadPatternsFromSpecs(); err != nil {
		t.Fatalf("load patterns from specs: %v", err)
	}
	if err := v.EnsurePatternForKind(""); err != nil {
		t.Fatalf("ensure all patterns: %v", err)
	}
	if err := v.ReloadPatterns(); err != nil {
		t.Fatalf("reload patterns: %v", err)
	}

	missing := NewIDValidator(filepath.Join(specs, "absent"))
	if err := missing.doLoadPatterns(t.Context()); err == nil || !strings.Contains(err.Error(), "failed to load ID patterns") {
		t.Fatalf("missing specs load error = %v", err)
	}
}

func TestReleaseCoverageExtraIDSpecSnippetExtraction(t *testing.T) {
	for _, data := range []string{
		"---\nkind: goal\n",
		"kind: goal\nbase: <<: *base\n",
		"kind: goal\nanchor: &base\n",
		"kind: goal\nfields:\n\tid:\n",
	} {
		if _, ok := extractSpecIDYAMLSnippet([]byte(data)); ok {
			t.Errorf("snippet extracted from unsupported YAML:\n%s", data)
		}
	}
	snippet, ok := extractSpecIDYAMLSnippet([]byte("# comment\r\nkind: release_widget\r\ndescription: >\n  text\nid_prefixes:\n  - RW-\nfields:\n  title:\n    type: string\n  id:\n    validation:\n      pattern: \"^RW-\"\nstatus: active\n"))
	if !ok {
		t.Fatal("snippet was not extracted")
	}
	text := string(snippet)
	for _, want := range []string{"kind: release_widget", "id_prefixes:", "- RW-", "fields:", "pattern:"} {
		if !strings.Contains(text, want) {
			t.Errorf("snippet missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "title:") || strings.Contains(text, "status:") {
		t.Errorf("snippet retained unrelated fields:\n%s", text)
	}

	header, err := readSpecIDFile(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil {
		t.Fatalf("missing spec file read = %+v", header)
	}
	header, err = unmarshalSpecIDBytes([]byte("kind: release_widget\nid_prefixes: [RW-]\n"))
	if err != nil || header.Kind != "release_widget" || header.skip {
		t.Fatalf("unmarshaled header = %+v, err %v", header, err)
	}
	header, err = unmarshalSpecIDBytes([]byte("title: none\n"))
	if err != nil || !header.skip {
		t.Fatalf("header without identity = %+v, err %v", header, err)
	}
	if _, err := unmarshalSpecIDBytes([]byte("kind: [\n")); err == nil {
		t.Fatal("invalid YAML unmarshaled")
	}
}
