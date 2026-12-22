package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runDataCellsCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "zqk"}
	systemCmd := &cobra.Command{Use: "system"}
	systemCmd.AddCommand(NewDataCellsCmd())
	root.AddCommand(systemCmd)
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	root.SetArgs(append([]string{"system", "data-cells"}, args...))
	err := root.Execute()
	return buf.String(), err
}

func TestDataCells_TextOutputListsKindsAndHealthSummary(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.data-cells.text",
		SeedSchemaPlane: true,
	})
	summaryDir := filepath.Join(project.Root, ".zqk", "stream_summary")
	if err := fileutil.MkdirAll(summaryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(summaryDir, "test_bundle_health.json"), []byte(`{"line_count": 7, "updated_at_rfc3339": "2026-12-20T00:00:00Z"}`)); err != nil {
		t.Fatal(err)
	}

	out, err := runDataCellsCommand(t)
	if err != nil {
		t.Fatalf("data-cells failed: %v\n%s", err, out)
	}
	for _, want := range []string{
		"Data cells (from spec index; v1: cell_id = kind):",
		"STORAGE_PROFILE",
		"backlog_item",
		"Summary:",
		"Operational envelope (v1 summary by storage_profile):",
		"Agent chat channel (pilot):",
		"Steward coordinator (slice):",
		"Agent feed bindings (CAS / agent_feed): 0 total",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("data-cells text output missing %q\n%s", want, out)
		}
	}

	filtered, err := runDataCellsCommand(t, "--kind", "backlog_item")
	if err != nil {
		t.Fatalf("filtered data-cells failed: %v\n%s", err, filtered)
	}
	if !strings.Contains(filtered, `filtered to kind "backlog_item"`) || !strings.Contains(filtered, "Summary: 1 total kinds") {
		t.Errorf("filtered output = %s", filtered)
	}
}

func TestDataCells_JSONOutputsIncludeRowsAndEnvelope(t *testing.T) {
	testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.data-cells.json",
		SeedSchemaPlane: true,
	})

	out, err := runDataCellsCommand(t, "--json", "--kind", "backlog_item")
	if err != nil {
		t.Fatalf("data-cells --json failed: %v\n%s", err, out)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("JSON rows invalid: %v\n%s", err, out)
	}
	if len(rows) != 1 || rows[0]["kind"] != "backlog_item" || rows[0]["cell_id"] != "backlog_item" {
		t.Errorf("JSON rows = %#v", rows)
	}
	if path, _ := rows[0]["primary_path"].(string); path == "" {
		t.Errorf("JSON row missing primary_path: %#v", rows[0])
	}

	envOut, err := runDataCellsCommand(t, "--json", "--json-envelope")
	if err != nil {
		t.Fatalf("data-cells --json --json-envelope failed: %v\n%s", err, envOut)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(envOut), &env); err != nil {
		t.Fatalf("envelope JSON invalid: %v\n%s", err, envOut)
	}
	cells, ok := env["cells"].([]any)
	if !ok || len(cells) < 2 {
		t.Errorf("envelope cells = %#v", env["cells"])
	}
	for _, key := range []string{"agent_chat_channel", "steward_coordinator", "agent_feed_bindings"} {
		if _, ok := env[key]; !ok {
			t.Errorf("envelope missing %q: %v", key, env)
		}
	}

	dryRun, err := runDataCellsCommand(t, "--envelope-policy-dry-run")
	if err != nil {
		t.Fatalf("envelope policy dry run failed: %v\n%s", err, dryRun)
	}
	var reports any
	if err := json.Unmarshal([]byte(dryRun), &reports); err != nil {
		t.Fatalf("dry run output invalid JSON: %v\n%s", err, dryRun)
	}
}

func TestDataCells_RejectsInvalidFlagCombinations(t *testing.T) {
	testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.data-cells.flags",
		SeedSchemaPlane: true,
	})
	if _, err := runDataCellsCommand(t, "--json-envelope"); err == nil || !strings.Contains(err.Error(), "--json-envelope requires --json") {
		t.Errorf("--json-envelope without --json error = %v", err)
	}
	if _, err := runDataCellsCommand(t, "--envelope-policy-dry-run", "--json"); err == nil || !strings.Contains(err.Error(), "--envelope-policy-dry-run cannot be combined") {
		t.Errorf("dry run combined with --json error = %v", err)
	}
	if _, err := runDataCellsCommand(t, "--kind", "kind_that_does_not_exist"); err == nil {
		t.Error("unknown kind should fail")
	}
}

func TestDataCellsHelpers_FormatSummariesAndPrimaryPaths(t *testing.T) {
	root := t.TempDir()
	if _, ok := loadTestBundleHealthSummary(root); ok {
		t.Error("missing health summary should not load")
	}
	summaryDir := filepath.Join(root, ".zqk", "stream_summary")
	if err := fileutil.MkdirAll(summaryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(summaryDir, "test_bundle_health.json")
	if err := fileutil.WriteStandardFile(path, []byte("{invalid")); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadTestBundleHealthSummary(root); ok {
		t.Error("invalid health summary should not load")
	}
	if err := fileutil.WriteStandardFile(path, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadTestBundleHealthSummary(root); ok {
		t.Error("empty health summary should not load")
	}

	if formatTestBundleHealthSummaryFooter(testBundleHealthSummary{}, false) != "" {
		t.Error("footer for missing summary should be empty")
	}
	if formatAgentFeedBindingsFooter(nil) != "" {
		t.Error("footer for nil feed bindings should be empty")
	}
	footer := formatAgentFeedBindingsFooter(&agentFeedBindingsSummary{
		TotalCount: 3,
		Listed:     2,
		Truncated:  true,
		Bindings: []agentFeedBindingRow{
			{ID: "AF-1", Title: "Feed", Enabled: true, DeliveryMode: "push", Status: "active"},
			{ID: "AF-2"},
		},
	})
	for _, want := range []string{"3 total (showing 2 most recently updated)", "AF-1  Feed  enabled=true  delivery_mode=push  status=active", "AF-2  (no title)"} {
		if !strings.Contains(footer, want) {
			t.Errorf("feed footer missing %q:\n%s", want, footer)
		}
	}

	if operationalEnvelopeTableFooter(nil) != "" {
		t.Error("envelope footer without descriptors should be empty")
	}
	streamPath := primaryPathForDescriptor(root, datacell.CellKindDescriptor{Kind: "audit_event", ParsedProfile: datacell.ProfileStream})
	if streamPath != datacell.CellStreamOverlayKindDir(root, "audit_event") {
		t.Errorf("stream primary path = %q", streamPath)
	}
	casPath := primaryPathForDescriptor(root, datacell.CellKindDescriptor{Kind: "backlog_item"})
	if !strings.HasPrefix(casPath, root) {
		t.Errorf("CAS primary path = %q", casPath)
	}
	lightPath := primaryPathForDescriptor(root, datacell.CellKindDescriptor{Kind: "feature_flag", ParsedProfile: datacell.ProfileLightFile})
	if !strings.HasPrefix(lightPath, root) {
		t.Errorf("light file primary path = %q", lightPath)
	}
}
