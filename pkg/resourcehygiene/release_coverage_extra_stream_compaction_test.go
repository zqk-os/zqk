package resourcehygiene

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeStreamFixture(t *testing.T, path string, lines int, mod time.Time) int64 {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&b, `{"sequence":%d,"metric":"value-%d","padding":"%s"}`+"\n", i, i, strings.Repeat("x", 40))
	}
	if err := fileutil.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
	return int64(b.Len())
}

func TestReleaseCoverageExtraMetricStreamClassification(t *testing.T) {
	for _, kind := range []string{"audit_event", "change_journal_entry", "guard_journal", "agent_instruction", "process_lifecycle"} {
		if !IsProtectedStreamKind(kind) || IsCompactableMetricStreamKind(kind) {
			t.Errorf("%s should be protected and not compactable", kind)
		}
	}
	for _, kind := range []string{"base_metric", "command_metric", "custom_metric", "custom_metrics", " Command_Metric "} {
		if !IsCompactableMetricStreamKind(kind) {
			t.Errorf("%s should be compactable", kind)
		}
	}
	for _, kind := range []string{"", "goal", "audit_event"} {
		if IsCompactableMetricStreamKind(kind) {
			t.Errorf("%s should not be compactable", kind)
		}
	}
	for _, name := range []string{"a_stream.json", "a.jsonl"} {
		if !isStreamSegmentFile(name) {
			t.Errorf("%s should be a stream segment", name)
		}
	}
	if isStreamSegmentFile("notes.txt") {
		t.Error("notes.txt should not be a stream segment")
	}

	if softMetricStreamBudgetBytes(0) != 0 || targetMetricStreamBudgetBytes(-1) != 0 || effectiveMetricStreamBudgetBytes(100, 0) != 0 {
		t.Error("non-positive budgets should disable thresholds")
	}
	if softMetricStreamBudgetBytes(1000) != 850 || targetMetricStreamBudgetBytes(1000) != 750 {
		t.Errorf("budget thresholds = %d and %d", softMetricStreamBudgetBytes(1000), targetMetricStreamBudgetBytes(1000))
	}
	if effectiveMetricStreamBudgetBytes(1100, 1000) != 750 || effectiveMetricStreamBudgetBytes(900, 1000) != 750 {
		t.Error("usage above the soft watermark should target headroom")
	}
	if effectiveMetricStreamBudgetBytes(100, 1000) != 0 {
		t.Error("usage below the soft watermark should not compact")
	}
	if kind, ok := streamKindFromSlashPath("/project/.zqk/streams/command_metric/a.jsonl"); ok && kind != "command_metric" {
		t.Errorf("stream kind = %q", kind)
	}
	if _, ok := streamKindFromSlashPath("/project/other/a.jsonl"); ok {
		t.Error("path outside streams directory reported a stream kind")
	}
}

func TestReleaseCoverageExtraCompactMetricStreams(t *testing.T) {
	empty, err := CompactMetricStreamsToBudget("  ", 100, 10, false)
	if err != nil || empty.BytesBefore != 0 {
		t.Fatalf("blank directory result = %+v, err %v", empty, err)
	}
	missing, err := CompactMetricStreamsToBudget(filepath.Join(t.TempDir(), "missing"), 100, 10, false)
	if err != nil || missing.BytesBefore != 0 {
		t.Fatalf("missing directory result = %+v, err %v", missing, err)
	}

	root := t.TempDir()
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	auditPath := filepath.Join(root, "audit_event", "audit.jsonl")
	auditSize := writeStreamFixture(t, auditPath, 20, base)
	writeStreamFixture(t, filepath.Join(root, "command_metric", "notes.txt"), 5, base)
	writeStreamFixture(t, filepath.Join(root, "root.jsonl"), 5, base)

	oldMetric := filepath.Join(root, "command_metric", "2026-11_stream.json")
	newMetric := filepath.Join(root, "command_metric", "2026-12_stream.json")
	writeStreamFixture(t, oldMetric, 30, base)
	writeStreamFixture(t, newMetric, 30, base.Add(24*time.Hour))
	otherMetric := filepath.Join(root, "scheduler_health_metric", "health.jsonl")
	writeStreamFixture(t, otherMetric, 30, base.Add(48*time.Hour))

	within, err := CompactMetricStreamsToBudget(root, 1<<30, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if within.FilesCompacted != 0 || within.FilesEvicted != 0 || within.BytesBefore != within.BytesAfter {
		t.Fatalf("streams within budget changed: %+v", within)
	}

	dry, err := CompactMetricStreamsToBudget(root, 1<<30, 500, true)
	if err != nil {
		t.Fatal(err)
	}
	if dry.FilesCompacted == 0 || dry.BytesReclaimed == 0 {
		t.Fatalf("dry run did not report per-file compaction: %+v", dry)
	}
	if info, err := fileutil.Stat(newMetric); err != nil || info.Size() <= 500 {
		t.Fatalf("dry run modified %s: info=%v err=%v", newMetric, info, err)
	}

	capped, err := CompactMetricStreamsToBudget(root, 1<<30, 500, false)
	if err != nil {
		t.Fatal(err)
	}
	if capped.FilesCompacted == 0 {
		t.Fatalf("per-file cap did not compact metric streams: %+v", capped)
	}
	if info, err := fileutil.Stat(newMetric); err != nil || info.Size() > 500 {
		t.Fatalf("metric stream exceeds per-file cap: info=%v err=%v", info, err)
	}
	content, err := fileutil.ReadFile(newMetric)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), `"sequence":29`) {
		t.Errorf("compaction did not preserve the newest records:\n%s", content)
	}

	budgetRoot := t.TempDir()
	protected := filepath.Join(budgetRoot, "audit_event", "audit.jsonl")
	protectedSize := writeStreamFixture(t, protected, 40, base)
	older := filepath.Join(budgetRoot, "base_metric", "old.jsonl")
	newer := filepath.Join(budgetRoot, "base_metric", "new.jsonl")
	writeStreamFixture(t, older, 40, base)
	writeStreamFixture(t, newer, 40, base.Add(time.Hour))
	writeStreamFixture(t, filepath.Join(budgetRoot, "file_lock_metric", "locks.jsonl"), 40, base.Add(2*time.Hour))

	budget := protectedSize + 1500
	result, err := CompactMetricStreamsToBudget(budgetRoot, budget, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.BytesReclaimed == 0 || result.BytesAfter >= result.BytesBefore {
		t.Fatalf("directory budget did not reclaim space: %+v", result)
	}
	if info, err := fileutil.Stat(protected); err != nil || info.Size() != protectedSize {
		t.Fatalf("protected audit stream changed: info=%v err=%v", info, err)
	}
	if info, err := fileutil.Stat(auditPath); err != nil || info.Size() != auditSize {
		t.Fatalf("protected audit stream in first fixture changed: info=%v err=%v", info, err)
	}

	protectedHeavy := t.TempDir()
	writeStreamFixture(t, filepath.Join(protectedHeavy, "change_journal_entry", "journal.jsonl"), 100, base)
	metric := filepath.Join(protectedHeavy, "code_quality_metric", "quality.jsonl")
	writeStreamFixture(t, metric, 10, base)
	heavy, err := CompactMetricStreamsToBudget(protectedHeavy, 1000, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if heavy.FilesEvicted == 0 {
		t.Fatalf("metric segment was not scheduled for eviction when protected data exceeded budget: %+v", heavy)
	}
	if !fileutil.Exists(metric) {
		t.Fatal("dry run removed metric segment")
	}
	applied, err := CompactMetricStreamsToBudget(protectedHeavy, 1000, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if applied.FilesEvicted == 0 || fileutil.Exists(metric) {
		t.Fatalf("metric segment was not evicted: %+v", applied)
	}
	if !fileutil.Exists(filepath.Join(protectedHeavy, "change_journal_entry", "journal.jsonl")) {
		t.Fatal("protected journal was removed")
	}
}
