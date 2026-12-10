package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubNonFluentLogger struct {
	infos  int
	warns  int
	errors int
}

func (l *stubNonFluentLogger) LogInfo(msg string, fields ...logging.Field) { l.infos++ }
func (l *stubNonFluentLogger) LogWarning(msg string, fields ...logging.Field) {
	l.warns++
}
func (l *stubNonFluentLogger) LogError(msg string, err error, fields ...logging.Field) {
	l.errors++
}

func TestCLILoaders_DryRunAndCRUDHelpersAllLoggerBranches(t *testing.T) {
	fluentLog := logging.NewEventLogger(pkgctx.NewSystemContext())
	nonFluent := &stubNonFluentLogger{}

	// Dry-run logging across fluent and non-fluent loggers.
	logDryRunAction(fluentLog, "created", "OBJ-1", "goal")
	logDryRunAction(nonFluent, "deleted", "OBJ-2", "")
	logDryRunAction(nonFluent, "created", "", "goal")
	logDryRunAction(nonFluent, "updated", "", "")
	if nonFluent.infos != 3 {
		t.Fatalf("expected 3 non-fluent dry-run info logs, got %d", nonFluent.infos)
	}

	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().Bool("dry-run", true, "")
	handled, res, err := HandleDryRun(cmd, map[string]any{"title": "t"}, "goal", fluentLog, "")
	if err != nil || !handled || res == nil || !strings.Contains(res.Message, "object") {
		t.Fatalf("unexpected HandleDryRun result: handled=%v res=%+v err=%v", handled, res, err)
	}

	// CleanupSourceFile across all branches.
	dir := t.TempDir()
	keepCmd := &cobra.Command{Use: "create"}
	keepCmd.Flags().Bool("keep-file", false, "")

	CleanupSourceFile(keepCmd, "", fluentLog)
	CleanupSourceFile(keepCmd, filepath.Join(dir, "normal.yaml"), fluentLog)

	tmp1 := filepath.Join(dir, "tmp-one.yaml")
	if err := fileutil.WriteStandardFile(tmp1, []byte("ok: true\n")); err != nil {
		t.Fatalf("write tmp1: %v", err)
	}
	CleanupSourceFile(keepCmd, tmp1, fluentLog)
	if _, err := fileutil.Stat(tmp1); err == nil {
		t.Fatalf("expected tmp1 to be removed")
	}

	tmp2 := filepath.Join(dir, "tmp_two.yaml")
	if err := fileutil.WriteStandardFile(tmp2, []byte("ok: true\n")); err != nil {
		t.Fatalf("write tmp2: %v", err)
	}
	CleanupSourceFile(keepCmd, tmp2, nonFluent)

	// Missing tmp files trigger warn branches on both fluent and non-fluent loggers.
	CleanupSourceFile(keepCmd, filepath.Join(dir, "tmp-missing-1.yaml"), fluentLog)
	CleanupSourceFile(keepCmd, filepath.Join(dir, "tmp_missing_2.yaml"), nonFluent)
	if nonFluent.warns == 0 {
		t.Fatalf("expected non-fluent warning on missing tmp file removal")
	}

	// logAndFormatSuccess across fluent and non-fluent loggers.
	msg1 := logAndFormatSuccess("OBJ-1", fluentLog, "Created", "Created OBJ-1", logging.KindField("goal"))
	msg2 := logAndFormatSuccess("OBJ-2", nonFluent, "Created", "Created OBJ-2", logging.KindField("goal"))
	msg3 := logAndFormatSuccess("", nonFluent, "Done", "Done")
	if !strings.Contains(msg1, "OBJ-1") || !strings.Contains(msg2, "OBJ-2") || !strings.Contains(msg3, "Done") {
		t.Fatalf("unexpected success messages: %q / %q / %q", msg1, msg2, msg3)
	}
}

func TestCLILoaders_IDLoaderAndQueryFlagsAllBranches(t *testing.T) {
	fluentLog := logging.NewEventLogger(pkgctx.NewSystemContext())
	nonFluent := &stubNonFluentLogger{}
	dir := t.TempDir()

	newIDCmd := func(idsVal, fileVal string) *cobra.Command {
		c := &cobra.Command{Use: "bulk"}
		c.Flags().String("ids", idsVal, "")
		c.Flags().String("file", fileVal, "")
		return c
	}

	// Neither flag -> error.
	if _, err := LoadIDsFromFlags(newIDCmd("", ""), fluentLog); err == nil {
		t.Fatalf("expected error when neither --ids nor --file provided")
	}

	// Missing file -> error on both loggers.
	missing := filepath.Join(dir, "nope.yaml")
	if _, err := LoadIDsFromFlags(newIDCmd("", missing), fluentLog); err == nil {
		t.Fatalf("expected error for missing file (fluent)")
	}
	if _, err := LoadIDsFromFlags(newIDCmd("", missing), nonFluent); err == nil {
		t.Fatalf("expected error for missing file (non-fluent)")
	}

	// Bad YAML -> error on both loggers.
	badYAML := filepath.Join(dir, "bad.yaml")
	if err := fileutil.WriteStandardFile(badYAML, []byte("not: [valid")); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, err := LoadIDsFromFlags(newIDCmd("", badYAML), fluentLog); err == nil {
		t.Fatalf("expected error for bad YAML (fluent)")
	}
	if _, err := LoadIDsFromFlags(newIDCmd("", badYAML), nonFluent); err == nil {
		t.Fatalf("expected error for bad YAML (non-fluent)")
	}

	// Valid YAML array -> success.
	goodYAML := filepath.Join(dir, "good.yaml")
	if err := fileutil.WriteStandardFile(goodYAML, []byte("- OBJ-1\n- OBJ-2\n")); err != nil {
		t.Fatalf("write good yaml: %v", err)
	}
	ids, err := LoadIDsFromFlags(newIDCmd("", goodYAML), fluentLog)
	if err != nil || len(ids) != 2 {
		t.Fatalf("expected 2 IDs from YAML, got %v, err=%v", ids, err)
	}

	// Query flags parsing using canonical CRUD query flags.
	qCmd := NewCRUDCommandBuilder("list", "list").WithQueryFlags().Build()
	if qCmd.Flags().Lookup("group-by") == nil {
		qCmd.Flags().String("group-by", "", "")
	}
	if qCmd.Flags().Lookup("group-limit") == nil {
		qCmd.Flags().Int("group-limit", 0, "")
	}
	if qCmd.Flags().Lookup("count") == nil {
		qCmd.Flags().Bool("count", false, "")
	}
	if qCmd.Flags().Lookup("fields") == nil {
		qCmd.Flags().StringArray("fields", nil, "")
	}
	_ = qCmd.Flags().Set("filter", "status=active")
	_ = qCmd.Flags().Set("sort-by", "created_at")
	_ = qCmd.Flags().Set("sort-asc", "true")
	_ = qCmd.Flags().Set("group-by", "priority")
	_ = qCmd.Flags().Set("group-limit", "5")
	_ = qCmd.Flags().Set("limit", "25")
	_ = qCmd.Flags().Set("offset", "10")
	_ = qCmd.Flags().Set("fields", "id,title")
	qf, err := ParseQueryFlags(qCmd, fluentLog, ParseFilterString)
	if err != nil {
		t.Fatalf("ParseQueryFlags failed: %v", err)
	}
	if qf.Limit != 25 || qf.Offset != 10 || qf.GroupLimit != 5 || qf.SortBy != "created_at" {
		t.Fatalf("unexpected QueryFlags: %+v", qf)
	}
}

func TestCLILoaders_MetricsStoreAndAnalyzerCoverage(t *testing.T) {
	store, err := NewFileMetricsStore(filepath.Join(t.TempDir(), "metrics.json"))
	if err != nil {
		t.Fatalf("NewFileMetricsStore failed: %v", err)
	}
	today := time.Now().UTC().Format("2006-01-02")
	for i := range 12 {
		if err := store.RecordCommandExecution(&CommandMetric{
			Command:       "zqk object list",
			NormalizedCmd: "object list",
			Duration:      time.Duration(i+1) * 500 * time.Millisecond,
			Timestamp:     time.Now().UTC(),
			Success:       i%3 == 0,
			TimedOut:      i%4 == 0,
			ExitCode:      i % 2,
		}); err != nil {
			t.Fatalf("RecordCommandExecution failed: %v", err)
		}
	}
	store.WaitForFlushes()

	got, err := store.GetMetricsForDate(today)
	if err != nil || len(got) == 0 {
		t.Fatalf("GetMetricsForDate(%s) = %d, err=%v", today, len(got), err)
	}
	if err := store.PruneOldChunks(); err != nil {
		t.Fatalf("PruneOldChunks failed: %v", err)
	}

	analyzer := NewMetricsAnalyzer(store)
	result, err := analyzer.Analyze()
	if err != nil || result == nil {
		t.Fatalf("Analyze failed: result=%v err=%v", result, err)
	}
	if report := analyzer.GenerateReport(result); !strings.Contains(report, "object list") {
		t.Fatalf("expected command in formatted metrics report:\n%s", report)
	}
	if _, err := analyzer.GenerateReportJSON(result); err != nil {
		t.Fatalf("GenerateReportJSON failed: %v", err)
	}
	if _, err := analyzer.GenerateReportYAML(result); err != nil {
		t.Fatalf("GenerateReportYAML failed: %v", err)
	}
}
