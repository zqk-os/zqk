package eval

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReleaseCoverageEvalCommandConstruction(t *testing.T) {
	parity := newParityCmd()
	if parity.Name() != "parity" {
		t.Errorf("parity command name = %q", parity.Name())
	}
	if parity.RunE == nil {
		t.Error("parity command has no RunE")
	}
	reduce := newReduceCmd()
	if reduce.Name() != "reduce" {
		t.Errorf("reduce command name = %q", reduce.Name())
	}
	if reduce.RunE == nil {
		t.Error("reduce command has no RunE")
	}

	if err := runEvalParity(parity, nil); err == nil || !strings.Contains(err.Error(), "--targets is required") {
		t.Fatalf("parity without targets error = %v", err)
	}
	if err := parity.Flags().Set("targets", "ASK-1"); err != nil {
		t.Fatalf("set targets: %v", err)
	}
	if err := runEvalParity(parity, nil); err == nil || !strings.Contains(err.Error(), "--scenario-set is required") {
		t.Fatalf("parity without scenario set error = %v", err)
	}

	if err := runEvalReduce(reduce, nil); err == nil || !strings.Contains(err.Error(), "--skill is required") {
		t.Fatalf("reduce without skill error = %v", err)
	}
	if err := reduce.Flags().Set("skill", "ASK-1"); err != nil {
		t.Fatalf("set skill: %v", err)
	}
	if err := runEvalReduce(reduce, nil); err == nil || !strings.Contains(err.Error(), "--scenario-set is required") {
		t.Fatalf("reduce without scenario set error = %v", err)
	}

	got := splitCSVTargets(" ASK-1, ,ASK-2,, PER-1 ")
	if !reflect.DeepEqual(got, []string{"ASK-1", "ASK-2", "PER-1"}) {
		t.Fatalf("splitCSVTargets = %#v", got)
	}
}

func TestReleaseCoverageParityObjectSpecFromFiles(t *testing.T) {
	dir := t.TempDir()
	skillFile := filepath.Join(dir, "ASK-FILE.md")
	if err := fileutil.WriteFile(skillFile, []byte("# skill\n"), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}
	personaFile := filepath.Join(dir, "PER-REVIEWER.md")
	if err := fileutil.WriteFile(personaFile, []byte("# persona\n"), 0o644); err != nil {
		t.Fatalf("write persona: %v", err)
	}
	nested := filepath.Join(dir, "nested")
	if err := fileutil.MkdirAll(filepath.Join(nested, "ASK-NESTED"), 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	nestedSkill := filepath.Join(nested, "ASK-NESTED", "SKILL.md")
	if err := fileutil.WriteFile(nestedSkill, []byte("# nested\n"), 0o644); err != nil {
		t.Fatalf("write nested skill: %v", err)
	}
	cmd := &cobra.Command{Use: "parity"}

	spec, err := buildParityObjectSpec(cmd, dir, "ASK-FILE", skillFile, "prepared")
	if err != nil {
		t.Fatalf("file original dir: %v", err)
	}
	if spec.OriginalEntryPath != skillFile || spec.ObjectKind != objects.KindAgentSkill || spec.PreparedContextText != "prepared" {
		t.Fatalf("file spec = %+v", spec)
	}

	spec, err = buildParityObjectSpec(cmd, dir, "PER-REVIEWER", dir, "")
	if err != nil {
		t.Fatalf("directory original: %v", err)
	}
	if spec.OriginalEntryPath != personaFile || spec.ObjectKind != objects.KindPersona {
		t.Fatalf("persona spec = %+v", spec)
	}

	spec, err = buildParityObjectSpec(cmd, dir, "ASK-NESTED", nested, "")
	if err != nil {
		t.Fatalf("nested skill: %v", err)
	}
	if spec.OriginalEntryPath != nestedSkill {
		t.Fatalf("nested entry path = %q, want %q", spec.OriginalEntryPath, nestedSkill)
	}

	spec, err = buildParityObjectSpec(cmd, dir, skillFile, "", "")
	if err != nil {
		t.Fatalf("target file path: %v", err)
	}
	if spec.OriginalEntryPath != skillFile || spec.ObjectID != "ASK-FILE" {
		t.Fatalf("target path spec = %+v", spec)
	}

	if _, err := buildParityObjectSpec(cmd, dir, "ASK-DOES-NOT-EXIST", "", ""); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing target error = %v", err)
	}
}

func TestReleaseCoverageLoadSkillForReduction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "review-skill", "SKILL.md")
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(path, []byte("Follow the review checklist.\n"), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}
	cmd := &cobra.Command{Use: "reduce"}
	id, text, imported, err := loadSkillForReduction(cmd, dir, path)
	if err != nil {
		t.Fatalf("load skill: %v", err)
	}
	if id != "review-skill" || text != "Follow the review checklist.\n" || imported {
		t.Fatalf("loaded id=%q text=%q imported=%v", id, text, imported)
	}

	plain := filepath.Join(dir, "plain.md")
	if err := fileutil.WriteFile(plain, []byte("plain"), 0o644); err != nil {
		t.Fatalf("write plain: %v", err)
	}
	id, _, _, err = loadSkillForReduction(cmd, dir, plain)
	if err != nil {
		t.Fatalf("load plain: %v", err)
	}
	if id != "plain" {
		t.Fatalf("plain id = %q", id)
	}

	if isObjectMarkedImported(nil) {
		t.Fatal("nil object marked imported")
	}
	if !isObjectMarkedImported(map[string]any{"imported": true}) {
		t.Fatal("imported flag ignored")
	}
	for _, key := range []string{"source_path", "imported_from", "origin_path"} {
		if !isObjectMarkedImported(map[string]any{key: "skills/source.md"}) {
			t.Errorf("%s did not mark object imported", key)
		}
	}
	if isObjectMarkedImported(map[string]any{"source_path": "  ", "imported": false}) {
		t.Fatal("blank source marked imported")
	}
}

func TestReleaseCoverageRenderEvalReports(t *testing.T) {
	parity := &eval.ParityEvalReport{
		Results: []eval.ObjectParityResult{{
			ObjectID:         "ASK-1",
			ObjectKind:       "agent_skill",
			Verdict:          "parity",
			ParityShown:      true,
			OriginalPassRate: 0.9,
			KernelPassRate:   0.8,
			SampleSize:       4,
			DeliveryDiff:     eval.DeliveryDiffRecord{Summary: "same delivery", OriginalWords: 10, KernelWords: 9},
			DifferingItems:   []eval.ParityItemDiff{{ScenarioID: "SCN-1", ItemID: "ITEM-1", Critical: true, OriginalPassRate: 1, KernelPassRate: 0.5, Delta: -0.5}},
			CauseNotes:       []string{"wording changed"},
		}},
	}
	probe := &eval.BaselineProbeReport{
		SkillID:                    "ASK-1",
		BaselinePassRate:           0.5,
		WithSkillPassRate:          0.75,
		RemovalOrContractCandidate: true,
		Recommendation:             "review",
		SizeEffect:                 eval.SkillSizeEffectRecord{Words: 20, EstimatedTokens: 27, ItemsMovedCount: 1},
		MovedItems:                 []eval.MovedRubricItem{{ScenarioID: "SCN-1", ItemID: "ITEM-1", BaselinePassRate: 0.2, WithSkillPassRate: 0.8, Delta: 0.6}},
		RegressedItems:             []eval.MovedRubricItem{{ScenarioID: "SCN-2", ItemID: "ITEM-2", Critical: true, BaselinePassRate: 0.9, WithSkillPassRate: 0.4, Delta: -0.5}},
	}
	reduction := &eval.SkillReductionResult{
		SkillID:           "ASK-1",
		Accepted:          true,
		Recommendation:    "accept",
		OriginalWords:     100,
		CandidateWords:    60,
		WordsSaved:        40,
		TokensSaved:       50,
		Reasons:           []string{"held-out rate preserved"},
		Ambiguity:         &eval.AmbiguityCheckReport{AmbiguityFlagged: true, RepeatsEvaluated: 3},
		PreservedSnapshot: &eval.SkillTextSnapshot{SnapshotID: "SNAP-1", RecoverablePath: "snapshots/SNAP-1.md"},
	}

	for _, format := range []string{"json", "yaml", "yml", "text"} {
		var out bytes.Buffer
		if err := renderParityReport(&out, format, parity); err != nil {
			t.Fatalf("parity %s: %v", format, err)
		}
		if !strings.Contains(out.String(), "ASK-1") {
			t.Errorf("parity %s output missing object: %s", format, out.String())
		}

		out.Reset()
		if err := renderBaselineProbeReport(&out, format, probe); err != nil {
			t.Fatalf("probe %s: %v", format, err)
		}
		if !strings.Contains(out.String(), "ASK-1") {
			t.Errorf("probe %s output missing skill: %s", format, out.String())
		}

		out.Reset()
		if err := renderReductionReport(&out, format, reduction); err != nil {
			t.Fatalf("reduction %s: %v", format, err)
		}
		if !strings.Contains(out.String(), "ASK-1") {
			t.Errorf("reduction %s output missing skill: %s", format, out.String())
		}
	}

	var text bytes.Buffer
	if err := renderParityReport(&text, "text", parity); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Import Parity Evaluation", "Item Diff", "Cause Note", "wording changed"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("parity text missing %q", want)
		}
	}
	text.Reset()
	if err := renderBaselineProbeReport(&text, "", probe); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Skill Baseline Probe", "candidate for removal", "+ Moved", "- Regressed"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("probe text missing %q", want)
		}
	}
	text.Reset()
	if err := renderReductionReport(&text, "TEXT", reduction); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Skill Reduction Evaluation", "Ambiguity Check", "Snapshot Saved", "held-out rate preserved"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("reduction text missing %q", want)
		}
	}
}
