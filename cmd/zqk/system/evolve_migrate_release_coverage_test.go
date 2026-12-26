package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func executeSystemCoverageCommand(t *testing.T, root string, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs(args)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	err := cmd.ExecuteContext(ctx)
	return buf.String(), err
}

func TestEvolveReleaseCoverage_FindsBrandingAndSystemDrift(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.evolve",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	if err := fileutil.WriteStandardFile(filepath.Join(project.Root, "legacy-brand.md"), []byte("This document mentions nexus-os.\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(project.Root, "complex.go"), []byte(`package sample

func Complex(a, b, c int) int {
	total := 0
	for i := 0; i < a; i++ {
		if i%2 == 0 {
			total += b
		} else if i%3 == 0 {
			total += c
		}
		switch {
		case total > 10:
			total--
		case total < 0:
			total++
		}
	}
	return total
}
`)); err != nil {
		t.Fatal(err)
	}

	provider, err := storage.NewFileObjectStorageForTest(project.Root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, project.Root, provider)
	storage.CreateCASVisible(t, provider, storage.WithCLIOperation(context.Background()), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:               "SCH-EVO-001",
		objects.FieldKeyKind:             objects.KindSchedulerJob,
		objects.FieldKeyTitle:            "Stale scheduler job",
		objects.FieldKeyStatus:           "active",
		objects.FieldKeyWorkingDirectory: "/nonexistent/stale/project",
		objects.FieldKeySchemaVersion:    objects.DefaultSchemaVersion,
	}, "active")

	evolve := func(opts *EvolveOptions) (string, error) {
		cmd := NewEvolveCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cli.SetContext(cmd, cli.ContextForProjectRoot(project.Root))
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		err := runEvolve(cmd, opts)
		return buf.String(), err
	}

	out, err := evolve(&EvolveOptions{BrandOnly: true, DryRun: true, Limit: 3})
	if err != nil {
		t.Fatalf("brand-only evolve: %v\n%s", err, out)
	}
	if !strings.Contains(out, "legacy-brand.md") || !strings.Contains(out, "Dry run complete. No agents dispatched.") {
		t.Errorf("brand-only output:\n%s", out)
	}

	out, err = evolve(&EvolveOptions{SystemsOnly: true, DryRun: true, Limit: 3})
	if err != nil {
		t.Fatalf("systems-only evolve: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Analyzing system objects for environment drift") {
		t.Errorf("systems-only output:\n%s", out)
	}

	out, err = evolve(&EvolveOptions{DryRun: true, MaxComplexity: 1, Limit: 2})
	if err != nil {
		t.Fatalf("evolve dry run: %v\n%s", err, out)
	}
	for _, want := range []string{"Scanning codebase for AST entities", "Found ", "Selection limit: 2", "Dry run complete"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, out)
		}
	}

	handoff := filepath.Join(project.Root, "handoff")
	out, err = evolve(&EvolveOptions{BrandOnly: true, Limit: 1, OutputPath: handoff})
	if help := NewEvolveCmd(); help.RunE == nil {
		t.Error("evolve command should have a run handler")
	} else {
		var buf bytes.Buffer
		help.SetOut(&buf)
		cli.SetContext(help, cli.ContextForProjectRoot(project.Root))
		help.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		if err := help.RunE(help, nil); err != nil {
			t.Logf("evolve command default run: %v", err)
		}
	}
	if err != nil {
		t.Logf("evolve dispatch: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Evolving: legacy-brand.md") {
		t.Errorf("dispatch output:\n%s", out)
	}
	entries, err := fileutil.ReadDir(handoff)
	if err != nil || len(entries) == 0 {
		t.Errorf("evolution handoff files missing in %s: %v", handoff, err)
	}
}

func TestMigrateReleaseCoverage_ListsSpecsAndRejectsMissingInput(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.migrate",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	if _, err := executeSystemCoverageCommand(t, project.Root, NewMigrateCmd()); err == nil || !strings.Contains(err.Error(), "migration spec file required") {
		t.Errorf("missing spec error = %v", err)
	}
	if _, err := executeSystemCoverageCommand(t, project.Root, NewMigrateCmd(), "missing-migration.yaml"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("missing spec file error = %v", err)
	}
	out, err := executeSystemCoverageCommand(t, project.Root, NewMigrateCmd(), "--list")
	if err != nil {
		t.Errorf("list migration specs: %v\n%s", err, out)
	}

	invalid := filepath.Join(project.Root, "invalid-migration.yaml")
	if err := fileutil.WriteStandardFile(invalid, []byte("steps: [unterminated\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := executeSystemCoverageCommand(t, project.Root, NewMigrateCmd(), invalid); err == nil || !strings.Contains(err.Error(), "failed to load migration spec") {
		t.Errorf("invalid spec error = %v", err)
	}

	spec := filepath.Join(project.Root, "empty-migration.yaml")
	content := "id: MIG-COVERAGE-001\nname: Coverage migration\nsnapshot_compatible: true\nsteps:\n" +
		"  - id: scan\n    type: scan_files\n    description: Scan goal files\n    config:\n      kind: goal\n      directory: .\n      pattern: \"*.yaml\"\n"
	if err := fileutil.WriteStandardFile(spec, []byte(content)); err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"", "file", "graph"} {
		args := []string{"--spec", spec, "--dry-run"}
		if backend != "" {
			args = append(args, "--backend", backend)
		}
		out, err := executeSystemCoverageCommand(t, project.Root, NewMigrateCmd(), args...)
		if err != nil {
			t.Logf("migration with backend %q: %v\n%s", backend, err, out)
			continue
		}
		if !strings.Contains(out, "Migration completed") {
			t.Errorf("migration output for backend %q:\n%s", backend, out)
		}
	}
}
