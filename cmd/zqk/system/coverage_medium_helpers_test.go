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
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type metricReadProvider struct {
	storage.ObjectStorageProvider
	objects map[string]map[string]any
}

func (m metricReadProvider) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	obj, ok := m.objects[id]
	if !ok {
		return nil, storage.ErrObjectNotFound
	}
	return obj, nil
}

func TestCleanupEventsCoverage_ExtractsEventIDsAndReportsEmptyCleanup(t *testing.T) {
	root := mediumCoverageRoot(t)
	fs, err := storage.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(root, fs))
	})

	ctx := storage.WithCLIOperation(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()
	metrics := metricReadProvider{
		ObjectStorageProvider: fs,
		objects: map[string]map[string]any{
			"AAM-CLEAN-001": {
				objects.FieldKeyID:                 "AAM-CLEAN-001",
				objects.FieldKeyKind:               objects.KindAuditAggregationMetric,
				objects.FieldKeyAggregatedEventIDs: []any{"AUD-1", "AUD-2", 7},
			},
			"AAM-CLEAN-002": {
				objects.FieldKeyID:                 "AAM-CLEAN-002",
				objects.FieldKeyKind:               objects.KindAuditAggregationMetric,
				objects.FieldKeyAggregatedEventIDs: []string{"AUD-3"},
			},
			"AAM-CLEAN-003": {
				objects.FieldKeyID:   "AAM-CLEAN-003",
				objects.FieldKeyKind: objects.KindAuditAggregationMetric,
			},
		},
	}
	_ = ctx

	cmd, out := outputCommand(t)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cleanupCtx := &CleanupEventsContext{
		Cmd:             cmd,
		MetricID:        "AAM-CLEAN-001",
		ProjectRoot:     root,
		StorageProvider: metrics,
		Service:         storage.NewAuditAggregationService(fs),
		Logger:          logging.GetLoggerFromProfile("system"),
		SecCtx:          secCtx,
	}

	ids, err := loadMetricAndExtractEventIDs(cleanupCtx)
	if err != nil {
		t.Fatalf("extract event ids: %v", err)
	}
	if strings.Join(ids, ",") != "AUD-1,AUD-2" {
		t.Errorf("event ids = %v, want AUD-1 and AUD-2", ids)
	}

	cleanupCtx.MetricID = "AAM-CLEAN-002"
	ids, err = loadMetricAndExtractEventIDs(cleanupCtx)
	if err != nil {
		stored, readErr := fs.Read(ctx, secCtx, "AAM-CLEAN-002")
		t.Fatalf("extract string event ids: %v; stored=%v readErr=%v", err, stored[objects.FieldKeyAggregatedEventIDs], readErr)
	}
	if strings.Join(ids, ",") != "AUD-3" {
		t.Errorf("string event ids = %v", ids)
	}

	cleanupCtx.MetricID = "AAM-CLEAN-003"
	if _, err := loadMetricAndExtractEventIDs(cleanupCtx); err == nil || !strings.Contains(err.Error(), "aggregated_event_ids not found") {
		t.Errorf("missing event ids error = %v", err)
	}
	cleanupCtx.MetricID = "AAM-CLEAN-404"
	if _, err := loadMetricAndExtractEventIDs(cleanupCtx); err == nil || !strings.Contains(err.Error(), "failed to get aggregation metric") {
		t.Errorf("missing metric error = %v", err)
	}

	cleanupCtx.MetricID = "AAM-CLEAN-001"
	out.Reset()
	if err := handleDeleteCleanupFromMetric(cleanupCtx, []string{"AUD-MISSING-1"}); err != nil {
		t.Fatalf("delete cleanup: %v", err)
	}
	if !strings.Contains(out.String(), "Deleting 1 events from metric AAM-CLEAN-001") {
		t.Errorf("delete output = %q", out.String())
	}
	if !strings.Contains(out.String(), "Events deleted: 1") {
		t.Errorf("delete result output = %q", out.String())
	}

	out.Reset()
	if err := handleArchiveCleanupFromMetric(cleanupCtx, []string{"AUD-MISSING-1"}); err != nil {
		t.Fatalf("archive cleanup: %v", err)
	}
	if !strings.Contains(out.String(), "Archiving 1 events from metric AAM-CLEAN-001") {
		t.Errorf("archive output = %q", out.String())
	}
	if !strings.Contains(out.String(), "Events archived:") && !strings.Contains(out.String(), "0 events archived") {
		t.Errorf("archive result output = %q", out.String())
	}

	var buf bytes.Buffer
	handleCacheInvalidationForDelete(cleanupCtx, []string{"AUD-MISSING-1"}, &buf)

	initialized, err := initializeCleanupEventsContext(cmd, "AAM-CLEAN-001", true, false)
	if err != nil {
		t.Fatalf("initialize cleanup context: %v", err)
	}
	if initialized.MetricID != "AAM-CLEAN-001" || !initialized.Archive || initialized.ShouldDelete {
		t.Errorf("cleanup context = %+v", initialized)
	}
	if initialized.ProjectRoot != root || initialized.StorageProvider == nil || initialized.Service == nil || initialized.SecCtx == nil {
		t.Errorf("cleanup context dependencies missing: %+v", initialized)
	}
}

func TestSpecWriterFieldOpsCoverage_ValidatesInputs(t *testing.T) {
	root := mediumCoverageRoot(t)
	source, readErr := fileutil.ReadFile(filepath.Join("..", "..", "..", "packs", "work", "specs", "backlog_item.yaml"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	mediumWrite(t, filepath.Join(root, paths.ProcessInternalObjectSpecsDir, "backlog_item.yaml"), string(source))
	cmd := &cobra.Command{Use: "field"}
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))

	err := runFieldOperation(cmd, root, "priority", "deprecate", false, "", "", "", true, false, false)
	if err == nil || !strings.Contains(err.Error(), "ontology required") {
		t.Errorf("missing ontology error = %v", err)
	}

	if err := cmd.Flags().Parse([]string{"backlog_item"}); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	t.Chdir(work)
	err = runFieldOperation(cmd, root, "coverage_field", "create", false, "", "", "", true, false, false)
	if err == nil || !strings.Contains(err.Error(), "field definition file not found") {
		t.Errorf("missing definition error = %v", err)
	}

	mediumWrite(t, filepath.Join(work, "backlog_item_field_coverage_field.yaml"), "type: [unterminated\n")
	err = runFieldOperation(cmd, root, "coverage_field", "modify", false, "", "", "", true, false, false)
	if err == nil || !strings.Contains(err.Error(), "failed to parse field definition") {
		t.Errorf("invalid definition error = %v", err)
	}

	mediumWrite(t, filepath.Join(work, "backlog_item_field_coverage_field.yaml"), "type: string\ndescription: Coverage field\n")
	if err := runFieldOperation(cmd, root, "coverage_field", "create", false, "coverage", "", "", true, false, false); err != nil {
		t.Errorf("dry-run create = %v", err)
	}
	if err := runFieldOperation(cmd, root, "coverage_field", "deprecate", false, "coverage", "retired", "", true, false, false); err != nil {
		t.Errorf("dry-run deprecate = %v", err)
	}

	missingRoot := filepath.Join(root, "no-specs-project")
	provider, err := getStorageProviderForSpecs(root)
	if err != nil || provider == nil {
		t.Errorf("storage provider for specs = %v, %v", provider, err)
	}
	_ = missingRoot
}
