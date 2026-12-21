package system

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestUpdateSpecsHelpers_ParseAndValidateFlags(t *testing.T) {
	cmd := &cobra.Command{Use: "update-specs"}
	cmd.Flags().Bool("dry-run", false, "")
	cmd.Flags().Bool("trait-groups", false, "")
	cmd.Flags().StringSlice("files", nil, "")
	cmd.Flags().Bool("validate", false, "")
	cmd.Flags().Bool("verbose", false, "")
	cmd.Flags().String("field", "", "")
	cmd.Flags().String("operation", "", "")
	cmd.Flags().Bool("breaking-change", false, "")
	cmd.Flags().String("reason", "", "")
	cmd.Flags().String("migration-notes", "", "")
	cmd.Flags().String("replaced-by", "", "")
	if err := cmd.ParseFlags([]string{
		"--dry-run", "--trait-groups", "--files", "a.yaml,b.yaml", "--validate", "--verbose",
		"--field", "title", "--operation", "rename", "--breaking-change",
		"--reason", "cleanup", "--migration-notes", "rename title", "--replaced-by", "name",
	}); err != nil {
		t.Fatal(err)
	}
	flags := parseUpdateSpecsFlags(cmd)
	if !flags.DryRun || !flags.TraitGroups || !flags.Validate || !flags.Verbose || !flags.BreakingChange {
		t.Errorf("boolean flags = %+v", flags)
	}
	if len(flags.Files) != 2 || flags.Files[0] != "a.yaml" || flags.Files[1] != "b.yaml" {
		t.Errorf("files = %v", flags.Files)
	}
	if flags.FieldName != "title" || flags.Operation != "rename" || flags.Reason != "cleanup" ||
		flags.MigrationNotes != "rename title" || flags.ReplacedBy != "name" {
		t.Errorf("string flags = %+v", flags)
	}

	if err := validateUpdateSpecsInputs(&UpdateSpecsFlags{}); err == nil || !strings.Contains(err.Error(), "must specify --trait-groups") {
		t.Errorf("empty inputs error = %v", err)
	}
	for _, ok := range []*UpdateSpecsFlags{
		{TraitGroups: true},
		{Files: []string{"a.yaml"}},
		{FieldName: "title"},
		{Operation: "rename"},
	} {
		if err := validateUpdateSpecsInputs(ok); err != nil {
			t.Errorf("validateUpdateSpecsInputs(%+v) = %v", ok, err)
		}
	}
}

func TestUpdateSpecsHelpers_CollectSpecFiles(t *testing.T) {
	root := t.TempDir()
	if _, err := getSpecsDirectory(root); err == nil || !strings.Contains(err.Error(), "specs directory not found") {
		t.Errorf("missing specs directory error = %v", err)
	}
	specsDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	if err := fileutil.MkdirAll(filepath.Join(specsDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"goal.yaml", "requirement.yaml", "README.md", "._goal.yaml"} {
		if err := fileutil.WriteStandardFile(filepath.Join(specsDir, name), []byte("ontology: goal\n")); err != nil {
			t.Fatal(err)
		}
	}
	got, err := getSpecsDirectory(root)
	if err != nil || got != specsDir {
		t.Errorf("getSpecsDirectory = %q, %v", got, err)
	}

	logger := logging.GetLoggerFromProfile("system")
	all, err := collectFilesToProcess(specsDir, nil, logger)
	if err != nil {
		t.Fatalf("collect all: %v", err)
	}
	names := map[string]bool{}
	for _, f := range all {
		names[filepath.Base(f)] = true
	}
	if !names["goal.yaml"] || !names["requirement.yaml"] || names["README.md"] || names["._goal.yaml"] || len(all) != 2 {
		t.Errorf("all spec files = %v", all)
	}

	specific, err := collectFilesToProcess(specsDir, []string{"goal.yaml", "missing.yaml"}, logger)
	if err != nil {
		t.Fatalf("collect specific: %v", err)
	}
	if len(specific) != 1 || filepath.Base(specific[0]) != "goal.yaml" {
		t.Errorf("specific files = %v", specific)
	}

	if _, err := collectAllSpecFiles(filepath.Join(root, "does-not-exist")); err == nil {
		t.Error("collecting from a missing directory should fail")
	}
}

func TestUpdateSpecsHelpers_PreviewApplyAndDryRun(t *testing.T) {
	var out bytes.Buffer
	showUpdatePreview(nil, &out)
	if !strings.Contains(out.String(), "No updates needed") {
		t.Errorf("empty preview = %q", out.String())
	}

	dir := t.TempDir()
	target := filepath.Join(dir, "goal.yaml")
	if err := fileutil.WriteStandardFile(target, []byte("title: old\n")); err != nil {
		t.Fatal(err)
	}
	updates := []specUpdate{
		{filepath: target, specName: "goal", changes: []string{"add trait"}, oldContent: "title: old\n", content: "title: new\n"},
		{filepath: filepath.Join(dir, "unnamed.yaml"), changes: []string{"touch"}},
	}
	out.Reset()
	showUpdatePreview(updates, &out)
	for _, want := range []string{"Found 2 spec(s) to update", "goal.yaml (goal)", "unnamed.yaml (unnamed.yaml)", "✓ add trait"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("preview missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	handleDryRunMode(updates, false, &out)
	if !strings.Contains(out.String(), "Dry-run mode: no changes applied") || strings.Contains(out.String(), "Detailed changes") {
		t.Errorf("non-verbose dry run = %q", out.String())
	}
	out.Reset()
	handleDryRunMode(updates, true, &out)
	if !strings.Contains(out.String(), "Detailed changes") || !strings.Contains(out.String(), "--- goal.yaml ---") {
		t.Errorf("verbose dry run = %q", out.String())
	}
	if data, err := fileutil.ReadFile(target); err != nil || string(data) != "title: old\n" {
		t.Errorf("dry run changed file: %q, %v", data, err)
	}

	out.Reset()
	logger := logging.GetLoggerFromProfile("system")
	missing := specUpdate{filepath: filepath.Join(dir, "missing-dir", "x.yaml"), content: "x"}
	count, err := applyUpdates(append([]specUpdate{updates[0]}, missing), logger, true, &out)
	if err != nil {
		t.Fatalf("applyUpdates: %v", err)
	}
	if count != 1 {
		t.Errorf("updated count = %d, want 1", count)
	}
	if !strings.Contains(out.String(), "Updated: goal.yaml") {
		t.Errorf("apply output = %q", out.String())
	}
	if data, err := fileutil.ReadFile(target); err != nil || string(data) != "title: new\n" {
		t.Errorf("applied file = %q, %v", data, err)
	}

	out.Reset()
	if err := handleValidation(false, updates, dir, logger, &out); err != nil || out.Len() != 0 {
		t.Errorf("validation disabled: err=%v output=%q", err, out.String())
	}
}
