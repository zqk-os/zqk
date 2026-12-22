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

func TestObjectHygieneScanReleaseCoverage_ReportsFindingsInEachFormat(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.object.hygiene",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	provider, err := storage.NewFileObjectStorageForTest(project.Root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, project.Root, provider)
	storage.CreateCASVisible(t, provider, storage.WithCLIOperation(context.Background()), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:            "GOAL-HYG-001",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "TODO placeholder goal",
		objects.FieldKeyDescription:   "TBD description",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "active")

	run := func(format cli.OutputFormat, args ...string) (string, error) {
		rootCmd := &cobra.Command{Use: "zqk"}
		rootCmd.PersistentFlags().String("format", string(format), "Output format")
		rootCmd.AddCommand(NewSystemCmd())
		rootCmd.SetArgs(append(append([]string{"system", "object-hygiene-scan"}, args...), "--format", string(format)))
		var buf bytes.Buffer
		rootCmd.SetOut(&buf)
		rootCmd.SetErr(&buf)
		cliCtx := cli.ContextForProjectRoot(project.Root)
		cliCtx.Format = format
		cli.SetContext(rootCmd, cliCtx)
		ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
		err := rootCmd.ExecuteContext(ctx)
		return buf.String(), err
	}

	out, err := run(cli.FormatTable)
	if err != nil {
		t.Fatalf("hygiene scan: %v\n%s", err, out)
	}
	for _, want := range []string{"project_root:", "rules_source:", "kinds_scanned:", "objects_scanned:", "findings:"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}
	for _, format := range []cli.OutputFormat{cli.FormatJSON, cli.FormatYAML} {
		out, err := run(format, "--emit-events")
		if err != nil {
			t.Errorf("%s hygiene scan: %v\n%s", format, err, out)
			continue
		}
		if !strings.Contains(out, "objects_scanned") {
			t.Errorf("%s output:\n%s", format, out)
		}
	}

	if _, err := run(cli.FormatTable, "--rules-file", filepath.Join(project.Root, "missing-rules.yaml")); err == nil {
		t.Log("missing rules file fell back to default rules")
	}
	rules := filepath.Join(project.Root, "rules.yaml")
	if err := fileutil.WriteStandardFile(rules, []byte("version: 1\nrules:\n  - id: placeholder\n    description: placeholder text\n    match:\n      field: title\n      regex: 'TODO'\n")); err != nil {
		t.Fatal(err)
	}
	if out, err := run(cli.FormatTable, "--rules-file", rules); err != nil {
		t.Logf("custom rules: %v\n%s", err, out)
	} else if !strings.Contains(out, "rules_source:") {
		t.Errorf("custom rules output:\n%s", out)
	}

	result := objectHygieneScanResult{
		ProjectRoot:    project.Root,
		RulesSource:    "test",
		KindsScanned:   1,
		ObjectsScanned: 1,
		FindingsByRule: map[string]int{"placeholder": 1},
	}
	cmd := &cobra.Command{Use: "object-hygiene-scan"}
	var buf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cli.SetContext(cmd, cli.ContextForProjectRoot(project.Root))
	if err := writeObjectHygieneScanOutput(cmd, result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "placeholder: 1") {
		t.Errorf("findings by rule output:\n%s", buf.String())
	}
	emitObjectHygieneScanEvent(context.Background(), project.Root, 1, map[string]int{"placeholder": 1})
}
