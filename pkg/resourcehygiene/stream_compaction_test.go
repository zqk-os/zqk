package resourcehygiene

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func buildMetricJSONL(prefix string, startIdx, count int) []byte {
	var buf bytes.Buffer
	for i := startIdx; i < startIdx+count; i++ {
		fmt.Fprintf(&buf, `{"id":"%s-%04d","kind":"%s","seq":%d,"payload":"%s"}`+"\n",
			prefix, i, prefix, i, strings.Repeat("m", 48))
	}
	return buf.Bytes()
}

func parseJSONLSeqs(t *testing.T, data []byte) []int {
	t.Helper()
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	if len(lines) == 1 && len(lines[0]) == 0 {
		return nil
	}
	seqs := make([]int, 0, len(lines))
	for i, line := range lines {
		if !json.Valid(line) {
			t.Fatalf("line %d is not valid JSON: %q", i+1, string(line))
		}
		var rec struct {
			Seq int `json:"seq"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("unmarshal line %d: %v", i+1, err)
		}
		seqs = append(seqs, rec.Seq)
	}
	return seqs
}

func TestStreamKindClassification(t *testing.T) {
	t.Parallel()

	protected := []string{
		"audit_event",
		"change_journal_entry",
		"guard_journal",
		"agent_instruction",
		"process_lifecycle",
		" AUDIT_EVENT ",
	}
	for _, kind := range protected {
		if !IsProtectedStreamKind(kind) {
			t.Errorf("IsProtectedStreamKind(%q) = false, want true", kind)
		}
		if IsCompactableMetricStreamKind(kind) {
			t.Errorf("IsCompactableMetricStreamKind(%q) = true, want false for protected kind", kind)
		}
	}

	compactable := []string{
		"base_metric",
		"scheduler_health_metric",
		"command_metric",
		"file_lock_metric",
		"audit_aggregation_metric",
		"code_quality_metric",
		"kind_mapping_metric",
		"custom_latency_metric",
		"runtime_metrics",
	}
	for _, kind := range compactable {
		if IsProtectedStreamKind(kind) {
			t.Errorf("IsProtectedStreamKind(%q) = true, want false", kind)
		}
		if !IsCompactableMetricStreamKind(kind) {
			t.Errorf("IsCompactableMetricStreamKind(%q) = false, want true", kind)
		}
	}

	nonMetric := []string{"", "mcp_session", "zqk_session", "unknown_stream"}
	for _, kind := range nonMetric {
		if IsCompactableMetricStreamKind(kind) {
			t.Errorf("IsCompactableMetricStreamKind(%q) = true, want false", kind)
		}
	}
}

func TestSweepFileBudgets_CompactsMetricStreamsAndPreservesAuditAndJournal(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	streamsDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir)
	for _, kind := range []string{"base_metric", "scheduler_health_metric", "audit_event", "change_journal_entry"} {
		if err := fileutil.MkdirAll(filepath.Join(streamsDir, kind), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", kind, err)
		}
	}

	now := time.Now().UTC()
	oldSegTime := now.Add(-48 * time.Hour)
	newSegTime := now.Add(-1 * time.Hour)
	ancientTime := now.Add(-60 * 24 * time.Hour) // older than 14d MaxAge!

	// Tamper-evident streams (including one older than MaxAge) — MUST NEVER be touched.
	auditPath := filepath.Join(streamsDir, "audit_event", "2026-10-01_pid100_stream.json")
	auditData := []byte(`{"id":"AUD-1","kind":"audit_event","prev_hash":"0000","entry_hash":"aaaa"}` + "\n" +
		`{"id":"AUD-2","kind":"audit_event","prev_hash":"aaaa","entry_hash":"bbbb"}` + "\n")
	if err := fileutil.WriteFile(auditPath, auditData, paths.FilePerm600); err != nil {
		t.Fatalf("write audit_event: %v", err)
	}
	_ = fileutil.Chtimes(auditPath, ancientTime, ancientTime)

	journalPath := filepath.Join(streamsDir, "change_journal_entry", "2026-10-01_pid100_stream.json")
	journalData := []byte(`{"id":"CHG-1","kind":"change_journal_entry","prev_hash":"0000","entry_hash":"cccc"}` + "\n" +
		`{"id":"CHG-2","kind":"change_journal_entry","prev_hash":"cccc","entry_hash":"dddd"}` + "\n")
	if err := fileutil.WriteFile(journalPath, journalData, paths.FilePerm600); err != nil {
		t.Fatalf("write change_journal_entry: %v", err)
	}
	_ = fileutil.Chtimes(journalPath, ancientTime, ancientTime)

	// High-frequency metric streams exceeding budget:
	// - base_metric has an older rotated segment + a newer active segment.
	// - scheduler_health_metric has an oversized legacy .jsonl segment.
	baseOldPath := filepath.Join(streamsDir, "base_metric", "2026-12-10_pid100_stream.json")
	baseNewPath := filepath.Join(streamsDir, "base_metric", "2026-12-13_pid200_stream.json")
	schedPath := filepath.Join(streamsDir, "scheduler_health_metric", "2026-12-13.jsonl")

	if err := fileutil.WriteFile(baseOldPath, buildMetricJSONL("base_metric", 1, 30), paths.FilePerm600); err != nil {
		t.Fatalf("write baseOld: %v", err)
	}
	_ = fileutil.Chtimes(baseOldPath, oldSegTime, oldSegTime)

	if err := fileutil.WriteFile(baseNewPath, buildMetricJSONL("base_metric", 31, 40), paths.FilePerm600); err != nil {
		t.Fatalf("write baseNew: %v", err)
	}
	_ = fileutil.Chtimes(baseNewPath, newSegTime, newSegTime)

	if err := fileutil.WriteFile(schedPath, buildMetricJSONL("scheduler_health_metric", 1, 40), paths.FilePerm600); err != nil {
		t.Fatalf("write sched: %v", err)
	}
	_ = fileutil.Chtimes(schedPath, newSegTime, newSegTime)

	const budgetBytes int64 = 3072
	policies := []FileBudgetPolicy{
		{
			Directory:    paths.StreamsDir,
			MaxBytes:     budgetBytes,
			MaxFileBytes: 2048,
			MaxAge:       14 * 24 * time.Hour,
			Policy:       PolicyCompactMetricStreams,
		},
	}

	// First verify dry-run does not mutate files.
	drySummary, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: DefaultTempOrphanAge,
		DryRun:        true,
	})
	if err != nil {
		t.Fatalf("dry-run sweep failed: %v", err)
	}
	if drySummary.Directories[paths.StreamsDir].BytesReclaimed <= 0 {
		t.Fatalf("expected dry-run to report reclaimable bytes, got %+v", drySummary.Directories[paths.StreamsDir])
	}
	if !fileutil.Exists(baseOldPath) {
		t.Fatal("dry-run must not remove baseOldPath")
	}

	// Real sweep compacts and evicts metric streams back within budget.
	summary, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: DefaultTempOrphanAge,
		DryRun:        false,
	})
	if err != nil {
		t.Fatalf("real sweep failed: %v", err)
	}

	tel := summary.Directories[paths.StreamsDir]
	if tel.OverBudget {
		t.Fatalf("expected streams dir within budget (%d <= %d), got over_budget=true (%+v)", tel.BytesAfter, budgetBytes, tel)
	}
	if tel.BytesAfter > budgetBytes {
		t.Fatalf("expected BytesAfter <= %d, got %d", budgetBytes, tel.BytesAfter)
	}
	if len(summary.OverBudgetDirs) != 0 {
		t.Fatalf("expected no OverBudgetDirs, got %v", summary.OverBudgetDirs)
	}

	// Older rotated base_metric segment should have been evicted.
	if fileutil.Exists(baseOldPath) {
		t.Fatalf("expected older rotated base_metric segment %s to be evicted", baseOldPath)
	}

	// Newest base_metric and scheduler_health_metric segments must contain only newest valid JSONL lines in order.
	baseAfter, err := fileutil.ReadFile(baseNewPath)
	if err != nil {
		t.Fatalf("read compacted base_metric: %v", err)
	}
	baseSeqs := parseJSONLSeqs(t, baseAfter)
	if len(baseSeqs) == 0 {
		t.Fatal("expected base_metric to preserve newest lines")
	}
	if baseSeqs[len(baseSeqs)-1] != 70 {
		t.Fatalf("expected newest base_metric seq=70 to be preserved, got %v", baseSeqs)
	}
	for i := 1; i < len(baseSeqs); i++ {
		if baseSeqs[i] != baseSeqs[i-1]+1 {
			t.Fatalf("expected contiguous chronological base_metric seqs, got %v", baseSeqs)
		}
	}

	schedAfter, err := fileutil.ReadFile(schedPath)
	if err != nil {
		t.Fatalf("read compacted scheduler_health_metric: %v", err)
	}
	schedSeqs := parseJSONLSeqs(t, schedAfter)
	if len(schedSeqs) == 0 {
		t.Fatal("expected scheduler_health_metric to preserve newest lines")
	}
	if schedSeqs[len(schedSeqs)-1] != 40 {
		t.Fatalf("expected newest scheduler_health_metric seq=40 to be preserved, got %v", schedSeqs)
	}

	// Protected audit_event and change_journal_entry MUST be byte-for-byte untouched.
	gotAudit, err := fileutil.ReadFile(auditPath)
	if err != nil {
		t.Fatalf("read audit_event after sweep: %v", err)
	}
	if !bytes.Equal(gotAudit, auditData) {
		t.Fatalf("audit_event stream was modified!\ngot:  %q\nwant: %q", gotAudit, auditData)
	}
	gotJournal, err := fileutil.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read change_journal_entry after sweep: %v", err)
	}
	if !bytes.Equal(gotJournal, journalData) {
		t.Fatalf("change_journal_entry stream was modified!\ngot:  %q\nwant: %q", gotJournal, journalData)
	}

	// Verify no orphaned .tmp files were left behind by atomic writes.
	for _, dir := range []string{filepath.Join(streamsDir, "base_metric"), filepath.Join(streamsDir, "scheduler_health_metric")} {
		entries, readErr := fileutil.ReadDir(dir)
		if readErr != nil {
			t.Fatalf("readdir %s: %v", dir, readErr)
		}
		for _, e := range entries {
			if IsTempFileName(e.Name()) {
				t.Fatalf("found leftover temp file %s in %s", e.Name(), dir)
			}
		}
	}

	// Idempotency: a second sweep when already within budget must be a strict no-op.
	baseInfoBefore, err := fileutil.Stat(baseNewPath)
	if err != nil {
		t.Fatalf("stat baseNewPath: %v", err)
	}
	secondSummary, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: DefaultTempOrphanAge,
		DryRun:        false,
	})
	if err != nil {
		t.Fatalf("second sweep failed: %v", err)
	}
	secondTel := secondSummary.Directories[paths.StreamsDir]
	if secondTel.BytesReclaimed != 0 || secondTel.FilesReclaimed != 0 {
		t.Fatalf("expected idempotent no-op on second sweep, got %+v", secondTel)
	}
	baseInfoAfter, err := fileutil.Stat(baseNewPath)
	if err != nil {
		t.Fatalf("stat baseNewPath after second sweep: %v", err)
	}
	if !baseInfoBefore.ModTime().Equal(baseInfoAfter.ModTime()) {
		t.Fatalf("expected base_metric file not to be rewritten on idempotent sweep")
	}
}

func TestSweepFileBudgets_ProtectedStreamsUntouchedEvenWhenAloneOverBudget(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	streamsDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir)
	for _, kind := range []string{"audit_event", "change_journal_entry", "base_metric"} {
		if err := fileutil.MkdirAll(filepath.Join(streamsDir, kind), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", kind, err)
		}
	}

	auditPath := filepath.Join(streamsDir, "audit_event", "2026-12-13_pid1_stream.json")
	auditPayload := buildMetricJSONL("audit_event", 1, 20)
	if err := fileutil.WriteFile(auditPath, auditPayload, paths.FilePerm600); err != nil {
		t.Fatalf("write audit_event: %v", err)
	}

	journalPath := filepath.Join(streamsDir, "change_journal_entry", "2026-12-13_pid1_stream.json")
	journalPayload := buildMetricJSONL("change_journal_entry", 1, 20)
	if err := fileutil.WriteFile(journalPath, journalPayload, paths.FilePerm600); err != nil {
		t.Fatalf("write change_journal_entry: %v", err)
	}

	metricPath := filepath.Join(streamsDir, "base_metric", "2026-12-13_pid1_stream.json")
	if err := fileutil.WriteFile(metricPath, buildMetricJSONL("base_metric", 1, 10), paths.FilePerm600); err != nil {
		t.Fatalf("write base_metric: %v", err)
	}

	// Budget is smaller than audit_event + change_journal_entry alone.
	policies := []FileBudgetPolicy{
		{
			Directory: paths.StreamsDir,
			MaxBytes:  512,
			MaxAge:    14 * 24 * time.Hour,
			Policy:    PolicyCompactMetricStreams,
		},
	}

	summary, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: DefaultTempOrphanAge,
		DryRun:        false,
	})
	if err != nil {
		t.Fatalf("sweep failed: %v", err)
	}

	// Protected streams must be untouched byte-for-byte; metric stream evicted; OverBudget accurately true.
	gotAudit, err := fileutil.ReadFile(auditPath)
	if err != nil || !bytes.Equal(gotAudit, auditPayload) {
		t.Fatalf("audit_event was modified or removed (err=%v)", err)
	}
	gotJournal, err := fileutil.ReadFile(journalPath)
	if err != nil || !bytes.Equal(gotJournal, journalPayload) {
		t.Fatalf("change_journal_entry was modified or removed (err=%v)", err)
	}
	if fileutil.Exists(metricPath) {
		t.Fatalf("expected metric stream to be evicted when protected streams already exceed budget")
	}
	if !summary.Directories[paths.StreamsDir].OverBudget {
		t.Fatalf("expected OverBudget=true when protected streams exceed budget")
	}
}

func TestCompactMetricStreamsToBudget_SoftWatermarkPreventsOverBudgetDrift(t *testing.T) {
	t.Parallel()

	streamsDir := filepath.Join(t.TempDir(), paths.StreamsDir)
	for _, kind := range []string{"base_metric", "scheduler_health_metric", "audit_event", "change_journal_entry"} {
		if err := fileutil.MkdirAll(filepath.Join(streamsDir, kind), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", kind, err)
		}
	}

	now := time.Now().UTC()
	oldTime := now.Add(-72 * time.Hour)
	newTime := now.Add(-1 * time.Hour)

	// Protected hash-chain streams must remain byte-identical after soft-watermark compaction.
	auditPath := filepath.Join(streamsDir, "audit_event", "2026-12-01_pid1_stream.json")
	auditData := []byte(`{"id":"AUD-soft-1","kind":"audit_event","prev_hash":"0000","entry_hash":"aaaa"}` + "\n" +
		`{"id":"AUD-soft-2","kind":"audit_event","prev_hash":"aaaa","entry_hash":"bbbb"}` + "\n")
	if err := fileutil.WriteFile(auditPath, auditData, paths.FilePerm600); err != nil {
		t.Fatalf("write audit_event: %v", err)
	}

	journalPath := filepath.Join(streamsDir, "change_journal_entry", "2026-12-01_pid1_stream.json")
	journalData := []byte(`{"id":"CHG-soft-1","kind":"change_journal_entry","prev_hash":"0000","entry_hash":"cccc"}` + "\n" +
		`{"id":"CHG-soft-2","kind":"change_journal_entry","prev_hash":"cccc","entry_hash":"dddd"}` + "\n")
	if err := fileutil.WriteFile(journalPath, journalData, paths.FilePerm600); err != nil {
		t.Fatalf("write change_journal_entry: %v", err)
	}

	baseOld := filepath.Join(streamsDir, "base_metric", "2026-12-10_pid100_stream.json")
	baseNew := filepath.Join(streamsDir, "base_metric", "2026-12-13_pid200_stream.json")
	schedOld := filepath.Join(streamsDir, "scheduler_health_metric", "2026-12-10_pid100_stream.json")
	schedNew := filepath.Join(streamsDir, "scheduler_health_metric", "2026-12-13_pid200_stream.json")

	for _, tc := range []struct {
		path string
		kind string
		from int
		n    int
		mod  time.Time
	}{
		{baseOld, "base_metric", 1, 40, oldTime},
		{baseNew, "base_metric", 41, 40, newTime},
		{schedOld, "scheduler_health_metric", 1, 40, oldTime},
		{schedNew, "scheduler_health_metric", 41, 40, newTime},
	} {
		if err := fileutil.WriteFile(tc.path, buildMetricJSONL(tc.kind, tc.from, tc.n), paths.FilePerm600); err != nil {
			t.Fatalf("write %s: %v", tc.path, err)
		}
		_ = fileutil.Chtimes(tc.path, tc.mod, tc.mod)
	}

	var beforeBytes int64
	for _, p := range []string{auditPath, journalPath, baseOld, baseNew, schedOld, schedNew} {
		info, err := fileutil.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		beforeBytes += info.Size()
	}

	// Hard budget sits above current footprint, but soft watermark (85%) is breached so
	// rolling eviction must reclaim toward the 75% target without touching protected chains.
	hardBudget := beforeBytes + 512
	softTrigger := softMetricStreamBudgetBytes(hardBudget)
	target := targetMetricStreamBudgetBytes(hardBudget)
	if beforeBytes <= softTrigger {
		t.Fatalf("precondition failed: beforeBytes=%d should exceed softTrigger=%d", beforeBytes, softTrigger)
	}
	if beforeBytes > hardBudget {
		t.Fatalf("precondition failed: beforeBytes=%d should be under hardBudget=%d", beforeBytes, hardBudget)
	}

	res, err := CompactMetricStreamsToBudget(streamsDir, hardBudget, 0, false)
	if err != nil {
		t.Fatalf("CompactMetricStreamsToBudget: %v", err)
	}
	if res.BytesAfter > target {
		t.Fatalf("expected soft-watermark compaction to land at/under target=%d, got bytes_after=%d (before=%d reclaimed=%d)",
			target, res.BytesAfter, res.BytesBefore, res.BytesReclaimed)
	}
	if res.FilesEvicted == 0 && res.FilesCompacted == 0 {
		t.Fatalf("expected soft-watermark to evict/compact metric segments, got %+v", res)
	}
	if fileutil.Exists(baseOld) || fileutil.Exists(schedOld) {
		t.Fatalf("expected older rotated metric segments to be evicted under soft watermark")
	}
	if !fileutil.Exists(baseNew) || !fileutil.Exists(schedNew) {
		t.Fatalf("expected newest metric segments to be retained")
	}

	gotAudit, err := fileutil.ReadFile(auditPath)
	if err != nil || !bytes.Equal(gotAudit, auditData) {
		t.Fatalf("audit_event hash chain mutated under soft watermark (err=%v)", err)
	}
	gotJournal, err := fileutil.ReadFile(journalPath)
	if err != nil || !bytes.Equal(gotJournal, journalData) {
		t.Fatalf("change_journal_entry hash chain mutated under soft watermark (err=%v)", err)
	}

	// Below soft trigger: directory-level eviction must remain a no-op.
	quietDir := filepath.Join(t.TempDir(), paths.StreamsDir)
	quietMetric := filepath.Join(quietDir, "base_metric")
	if err := fileutil.MkdirAll(quietMetric, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir quiet: %v", err)
	}
	quietPath := filepath.Join(quietMetric, "2026-12-13_pid1_stream.json")
	quietData := buildMetricJSONL("base_metric", 1, 5)
	if err := fileutil.WriteFile(quietPath, quietData, paths.FilePerm600); err != nil {
		t.Fatalf("write quiet: %v", err)
	}
	quietRes, err := CompactMetricStreamsToBudget(quietDir, int64(len(quietData))*10, 0, false)
	if err != nil {
		t.Fatalf("quiet CompactMetricStreamsToBudget: %v", err)
	}
	if quietRes.BytesReclaimed != 0 || quietRes.FilesEvicted != 0 || quietRes.FilesCompacted != 0 {
		t.Fatalf("expected no-op below soft watermark, got %+v", quietRes)
	}
	gotQuiet, err := fileutil.ReadFile(quietPath)
	if err != nil || !bytes.Equal(gotQuiet, quietData) {
		t.Fatalf("quiet metric stream mutated below soft watermark")
	}
}

func TestCompactMetricStreamsToBudget_SkipsMalformedLinesAndEdgeCases(t *testing.T) {
	t.Parallel()

	// Blank and missing directories are safe no-ops.
	if res, err := CompactMetricStreamsToBudget("   ", 1024, 512, false); err != nil || res.BytesReclaimed != 0 {
		t.Fatalf("blank streamsDir = (%+v, %v), want zero no-op", res, err)
	}
	if res, err := CompactMetricStreamsToBudget(filepath.Join(t.TempDir(), "nonexistent"), 1024, 512, false); err != nil || res.BytesReclaimed != 0 {
		t.Fatalf("missing streamsDir = (%+v, %v), want zero no-op", res, err)
	}

	streamsDir := filepath.Join(t.TempDir(), paths.StreamsDir)
	metricDir := filepath.Join(streamsDir, "base_metric")
	if err := fileutil.MkdirAll(metricDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Include blank lines and a truncated/corrupt trailing line alongside valid JSONL records.
	segPath := filepath.Join(metricDir, "2026-12-13_pid99_stream.json")
	var content bytes.Buffer
	content.Write(buildMetricJSONL("base_metric", 1, 20))
	content.WriteString("\n")
	content.WriteString(`{"id":"truncated-corrupt-line"`) // malformed JSON tail
	if err := fileutil.WriteFile(segPath, content.Bytes(), paths.FilePerm600); err != nil {
		t.Fatalf("write seg: %v", err)
	}

	res, err := CompactMetricStreamsToBudget(streamsDir, 600, 600, false)
	if err != nil {
		t.Fatalf("CompactMetricStreamsToBudget failed: %v", err)
	}
	if res.FilesCompacted != 1 || res.BytesReclaimed <= 0 || res.BytesAfter > 600 {
		t.Fatalf("unexpected compaction result: %+v", res)
	}

	after, err := fileutil.ReadFile(segPath)
	if err != nil {
		t.Fatalf("read compacted segment: %v", err)
	}
	seqs := parseJSONLSeqs(t, after)
	if len(seqs) == 0 || seqs[len(seqs)-1] != 20 {
		t.Fatalf("expected newest valid record seq=20 after skipping corrupt tail, got %v", seqs)
	}
}

func TestCompactMetricStreamsToBudget_AtomicConcurrentReaders(t *testing.T) {
	t.Parallel()

	streamsDir := filepath.Join(t.TempDir(), paths.StreamsDir)
	metricDir := filepath.Join(streamsDir, "scheduler_health_metric")
	if err := fileutil.MkdirAll(metricDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	segPath := filepath.Join(metricDir, "2026-12-13_pid42_stream.json")
	if err := fileutil.WriteFile(segPath, buildMetricJSONL("scheduler_health_metric", 1, 100), paths.FilePerm600); err != nil {
		t.Fatalf("write seg: %v", err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 8)

	// Spawn concurrent readers verifying every snapshot read is valid JSONL.
	for r := 0; r < 4; r++ {
		goroutinelabels.NewGoroutine("test_stream_compaction_reader", "concurrent JSONL snapshot reader").
			WithWaitGroup(&wg).
			StartSimple(func() {
				for {
					select {
					case <-stop:
						return
					default:
						data, err := fileutil.ReadFile(segPath)
						if err != nil {
							errCh <- err
							return
						}
						for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
							if len(line) == 0 {
								continue
							}
							if !json.Valid(line) {
								errCh <- fmt.Errorf("reader observed torn/invalid JSONL line: %q", string(line))
								return
							}
						}
					}
				}
			})
	}

	// Run successive compactions tightening the budget while readers are active.
	for _, capBytes := range []int64{4096, 2048, 1024} {
		if _, err := CompactMetricStreamsToBudget(streamsDir, capBytes, capBytes, false); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("CompactMetricStreamsToBudget(%d): %v", capBytes, err)
		}
	}

	close(stop)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent reader error: %v", err)
	}
}

func TestIsProtectedStewardFile_StreamKinds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		slashPath string
		name      string
		want      bool
	}{
		{"/repo/.zqk/streams/audit_event/2026-12-13_pid1_stream.json", "2026-12-13_pid1_stream.json", true},
		{"/repo/.zqk/streams/change_journal_entry/2026-12-13_pid1_stream.json", "2026-12-13_pid1_stream.json", true},
		{"/repo/.zqk/streams/guard_journal/journal.json", "journal.json", true},
		{"/repo/.zqk/streams/agent_instruction/2026-12-13_stream.json", "2026-12-13_stream.json", true},
		{"/repo/.zqk/streams/process_lifecycle/2026-12-13_stream.json", "2026-12-13_stream.json", true},
		{"/repo/.zqk/streams/base_metric/2026-12-13_pid1_stream.json", "2026-12-13_pid1_stream.json", false},
		{"/repo/.zqk/streams/scheduler_health_metric/2026-12-13.jsonl", "2026-12-13.jsonl", false},
	}
	for _, tc := range cases {
		if got := isProtectedStewardFile(tc.slashPath, tc.name); got != tc.want {
			t.Errorf("isProtectedStewardFile(%q, %q) = %v, want %v", tc.slashPath, tc.name, got, tc.want)
		}
	}
}
