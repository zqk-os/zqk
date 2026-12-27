package system

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const decomAgentFeedID = "AGF-1798400000000000000-dec0f001"

func seedDecomAgentFeed(t *testing.T, project testkit.IsolatedTempProject) string {
	t.Helper()
	obj := map[string]any{
		objects.FieldKeyID:                    decomAgentFeedID,
		objects.FieldKeyKind:                  objects.KindAgentFeed,
		objects.FieldKeyTitle:                 "Decommission feed binding",
		objects.FieldKeyDescription:           "Agent feed binding listed by system data-cells.",
		objects.FieldKeyEnabled:               true,
		objects.FieldKeyDeliveryMode:          "off",
		objects.FieldKeyContractSchemaVersion: "1",
	}
	ctx := storage.WithCLIOperation(context.Background())
	storage.CreateCASVisible(t, project.FileStorage, ctx, pkgctx.NewSystemSecurityContext(), obj, "")
	return decomAgentFeedID
}

func TestLoadAgentFeedBindingsSummary_ListsSeededFeedWithNilContext(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.data-cells.decom-feeds",
		SeedSchemaPlane: true,
	})
	id := seedDecomAgentFeed(t, project)

	var unsetCtx context.Context
	sum := loadAgentFeedBindingsSummary(unsetCtx, project.Root)
	if sum == nil {
		t.Fatal("expected agent feed bindings summary")
	}
	if sum.TotalCount != 1 || sum.Listed != 1 || sum.Truncated {
		t.Fatalf("summary counts = %+v", sum)
	}
	row := sum.Bindings[0]
	if row.ID != id || row.Title != "Decommission feed binding" || !row.Enabled || row.DeliveryMode != "off" {
		t.Fatalf("binding row = %+v, want id %q", row, id)
	}
	if foot := formatAgentFeedBindingsFooter(sum); !strings.Contains(foot, id) {
		t.Fatalf("footer missing %q:\n%s", id, foot)
	}
}

func TestDataCells_EnvelopeOmitsDecommissionedTestBundleSummary(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.data-cells.decom-envelope",
		SeedSchemaPlane: true,
	})
	staleDir := filepath.Join(project.Root, paths.ProjectDataDir, "stream_summary")
	if err := fileutil.MkdirAll(staleDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir stream_summary: %v", err)
	}
	stale := []byte(`{"schema":"test_bundle_health_stream_summary_v1","line_count":3}`)
	if err := fileutil.WriteFile(filepath.Join(staleDir, "test_bundle_health.json"), stale, 0600); err != nil {
		t.Fatalf("write stale summary: %v", err)
	}

	out, err := runDataCellsCommand(t, "--json", "--json-envelope")
	if err != nil {
		t.Fatalf("data-cells --json --json-envelope failed: %v\n%s", err, out)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("envelope JSON invalid: %v\n%s", err, out)
	}
	if _, ok := env["test_bundle_health_summary"]; ok {
		t.Fatalf("envelope still carries test_bundle_health_summary: %v", env)
	}
	if _, ok := env["agent_feed_bindings"]; !ok {
		t.Fatalf("envelope missing agent_feed_bindings: %v", env)
	}
}
