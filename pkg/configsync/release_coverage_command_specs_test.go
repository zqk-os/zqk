package configsync

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReleaseCoverageCommandSpecsValidatorMetadata(t *testing.T) {
	v := NewCommandSpecsValidator(nil, false)
	if v.Name() != "command_specs" {
		t.Errorf("Name = %q", v.Name())
	}
	wantSource := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.CLISpecsDir))
	if v.ConfigSource() != wantSource {
		t.Errorf("ConfigSource = %q, want %q", v.ConfigSource(), wantSource)
	}
	if v.TruthSource() != "live cobra command tree + command_spec_coverage_baseline.json" {
		t.Errorf("TruthSource = %q", v.TruthSource())
	}
}

func TestReleaseCoverageCommandSpecsValidatorMissingDirectory(t *testing.T) {
	root := t.TempDir()

	optional, err := NewCommandSpecsValidator(nil, false).Validate(context.Background(), root)
	if err != nil {
		t.Fatalf("optional missing directory returned error: %v", err)
	}
	if len(optional) != 0 {
		t.Fatalf("optional missing directory findings = %+v", optional)
	}

	required, err := NewCommandSpecsValidator(nil, true).Validate(context.Background(), root)
	if err != nil {
		t.Fatalf("required missing directory returned error: %v", err)
	}
	if len(required) != 1 {
		t.Fatalf("required missing directory findings = %+v, want one", required)
	}
	if required[0].Kind != FindingMissing || required[0].Severity != SeverityError || required[0].Validator != "command_specs" {
		t.Fatalf("missing directory finding = %+v", required[0])
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewCommandSpecsValidator(nil, true).Validate(ctx, root); err == nil {
		t.Fatal("cancelled context should fail validation")
	}
}

func TestReleaseCoverageCommandSpecsValidatorDirectoryWithoutCommandTree(t *testing.T) {
	root := t.TempDir()
	specs := filepath.Join(root, paths.ProjectDataDir, paths.CLISpecsDir)
	if err := fileutil.MkdirAll(specs, 0o755); err != nil {
		t.Fatalf("create specs directory: %v", err)
	}

	findings, err := NewCommandSpecsValidator(nil, true).Validate(context.Background(), root)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("nil command tree findings = %+v", findings)
	}

	rootCmd := &cobra.Command{Use: "zqk"}
	rootCmd.AddCommand(&cobra.Command{Use: "version"})
	findings, err = NewCommandSpecsValidator(rootCmd, true).Validate(context.Background(), root)
	if err != nil {
		t.Fatalf("Validate with empty specs: %v", err)
	}
	if len(findings) != 1 || findings[0].Kind != FindingMissing {
		t.Fatalf("empty required specs directory findings = %+v, want missing finding", findings)
	}

	if err := fileutil.WriteFile(filepath.Join(specs, "version.yaml"), []byte("name: version\ncommand: version\n"), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	findings, err = NewCommandSpecsValidator(rootCmd, true).Validate(context.Background(), root)
	if err != nil {
		t.Fatalf("Validate with spec file: %v", err)
	}
	for _, f := range findings {
		if f.Validator != "command_specs" {
			t.Errorf("finding validator = %q", f.Validator)
		}
	}
}
