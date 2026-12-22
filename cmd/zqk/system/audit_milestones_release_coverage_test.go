package system

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func executeAuditMilestones(t *testing.T, root string, format cli.OutputFormat, args ...string) (string, error) {
	t.Helper()
	rootCmd := &cobra.Command{Use: "zqk"}
	rootCmd.PersistentFlags().String("format", string(format), "Output format")
	rootCmd.AddCommand(NewSystemCmd())
	rootCmd.SetArgs(append(append([]string{"system", "audit-milestones"}, args...), "--format", string(format)))
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	cliCtx := cli.ContextForProjectRoot(root)
	cliCtx.Format = format
	cli.SetContext(rootCmd, cliCtx)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	rootCmd.SetContext(ctx)
	err := rootCmd.ExecuteContext(ctx)
	return buf.String(), err
}

func TestAuditMilestonesReleaseCoverage_ReportsAndFixesUnlinkedItems(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.audit.milestones",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	provider, err := storage.NewFileObjectStorageForTest(project.Root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, project.Root, provider)
	ctx := storage.WithCLIOperation(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "MIL-AUD-001",
		objects.FieldKeyKind:          objects.KindMilestone,
		objects.FieldKeyTitle:         "Audit milestone",
		objects.FieldKeyStatus:        "in_progress",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "in_progress")
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-AUDM-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Linked backlog item",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeyMilestoneRefs: []string{"MIL-AUD-001"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "originated")
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-AUDM-002",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Unlinked backlog item",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "originated")

	out, err := executeAuditMilestones(t, project.Root, cli.FormatTable)
	if err != nil {
		t.Fatalf("audit milestones: %v\n%s", err, out)
	}
	for _, want := range []string{"Milestone Association Audit", "Unlinked Items:", "BLI-AUDM-002: Unlinked backlog item"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "BLI-AUDM-001: Linked backlog item") {
		t.Errorf("linked item listed as unlinked:\n%s", out)
	}

	out, err = executeAuditMilestones(t, project.Root, cli.FormatJSON)
	if err != nil {
		t.Fatalf("audit milestones json: %v\n%s", err, out)
	}
	var decoded map[string]any
	start := strings.Index(out, "{")
	if start < 0 || json.Unmarshal([]byte(out[start:]), &decoded) != nil {
		t.Fatalf("json output invalid:\n%s", out)
	}
	if decoded["unlinked_items"] != float64(1) || decoded["linked_items"] != float64(1) {
		t.Errorf("json counts = %v", decoded)
	}

	if _, err := executeAuditMilestones(t, project.Root, cli.FormatYAML); err != nil {
		t.Errorf("audit milestones yaml: %v", err)
	}

	if _, err := executeAuditMilestones(t, project.Root, cli.FormatTable, "--fix"); err == nil || !strings.Contains(err.Error(), "--default-milestone is required") {
		t.Errorf("fix without default milestone = %v", err)
	}

	out, err = executeAuditMilestones(t, project.Root, cli.FormatTable, "--fix", "--default-milestone", "MIL-AUD-001")
	if err != nil {
		t.Fatalf("fix audit milestones: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Fixed Items:") {
		t.Errorf("fix output:\n%s", out)
	}
	obj, err := provider.Read(ctx, secCtx, "BLI-AUDM-002")
	if err != nil {
		t.Fatalf("read fixed item: %v", err)
	}
	if refs, ok := obj[objects.FieldKeyMilestoneRefs]; !ok || refs == nil {
		t.Errorf("unlinked item was not associated with a milestone: %v", obj[objects.FieldKeyMilestoneRefs])
	}

	out, err = executeAuditMilestones(t, project.Root, cli.FormatJSON, "--fix", "--default-milestone", "MIL-AUD-001")
	if err != nil {
		t.Errorf("json fix: %v\n%s", err, out)
	}
}
