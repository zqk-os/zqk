package system

import (
	"bytes"
	"context"
	"strings"
	"testing"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCompactStreamStateReleaseCoverage_CompactsSelectedAndAllKinds(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.compact.stream",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	run := func(format cli.OutputFormat, kind string, all bool) (string, error) {
		cmd := NewCompactStreamStateCmd()
		if cmd.Flags().Lookup("kind") == nil {
			cmd.Flags().String("kind", "", "kind")
		}
		if cmd.Flags().Lookup("all") == nil {
			cmd.Flags().Bool("all", false, "all")
		}
		if err := cmd.Flags().Set("kind", kind); err != nil {
			t.Fatal(err)
		}
		if all {
			if err := cmd.Flags().Set("all", "true"); err != nil {
				t.Fatal(err)
			}
		}
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cliCtx := cli.ContextForProjectRoot(project.Root)
		cliCtx.Format = format
		cli.SetContext(cmd, cliCtx)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		err := runCompactStreamState(cmd, nil)
		return buf.String(), err
	}

	if _, err := run(cli.FormatTable, "", false); err == nil || !strings.Contains(err.Error(), "--kind <kind> or --all is required") {
		t.Errorf("missing selection error = %v", err)
	}
	if _, err := run(cli.FormatTable, objects.KindAuditEvent, true); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("conflicting selection error = %v", err)
	}
	if _, err := run(cli.FormatTable, "not_a_real_kind", false); err == nil {
		t.Error("unknown kind should fail")
	}

	for _, format := range []cli.OutputFormat{cli.FormatJSON, cli.FormatYAML, cli.FormatJSONL, cli.FormatTable} {
		if out, err := run(format, objects.KindAuditEvent, false); err != nil {
			t.Errorf("%s compaction of audit events: %v\n%s", format, err, out)
		}
	}
	if out, err := run(cli.FormatJSON, "", true); err != nil {
		t.Errorf("compact all: %v\n%s", err, out)
	}
}
