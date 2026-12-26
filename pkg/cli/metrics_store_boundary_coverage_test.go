package cli

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func mustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := fileutil.WriteStandardFile(path, data); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := fileutil.MkdirAll(path, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func newTempMetricsFile(t *testing.T) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	return tmp, filepath.Join(tmp, "metrics.json")
}

func TestFileMetricsStore_LoadSaveRollAndArchiveFaultBoundaries(t *testing.T) {
	t.Parallel()

	// NewFileMetricsStoreWithConfig fails when filePath is a directory (EISDIR during Load).
	dirAsFile := filepath.Join(t.TempDir(), "metrics.json")
	mustMkdir(t, dirAsFile)
	if _, err := NewFileMetricsStoreWithConfig(dirAsFile, t.TempDir(), 7); err == nil {
		t.Fatal("expected NewFileMetricsStoreWithConfig error when filePath is a directory")
	}

	// saveMetrics: parent blocked by regular file -> MkdirAll error; filePath dir -> WriteFileAtomic error.
	blockedParent := filepath.Join(t.TempDir(), "parent")
	mustWriteFile(t, blockedParent, []byte("file"))
	blockedStore := &FileMetricsStore{filePath: filepath.Join(blockedParent, "m.json")}
	if err := blockedStore.saveMetrics(map[string]*CommandMetrics{}, ""); err == nil {
		t.Fatal("expected saveMetrics error when parent is a file")
	}
	if err := blockedStore.withMetricsFileLock(func() error { return nil }); err == nil {
		t.Fatal("expected withMetricsFileLock error when parent is a file")
	}

	dirStore := &FileMetricsStore{filePath: dirAsFile, chunksDir: t.TempDir(), retentionDays: 7}
	dirStore.metrics.Store(map[string]*CommandMetrics{})
	if err := dirStore.saveMetrics(map[string]*CommandMetrics{}, ""); err == nil {
		t.Fatal("expected saveMetrics WriteFileAtomic error when filePath is a directory")
	}
	if err := dirStore.RollDay("2026-01-01"); err == nil {
		t.Fatal("expected RollDay error when filePath is a directory")
	}

	// archiveRolledMetrics: chunksDir is a file -> MkdirAll error; chunkFilePath is a directory -> WriteFileAtomic error.
	chunksAsFile := filepath.Join(t.TempDir(), "chunks-file")
	mustWriteFile(t, chunksAsFile, []byte("not-a-dir"))
	sample := map[string]*CommandMetrics{"cmd": {Command: "cmd", InvocationCount: 2}, "nil": nil}
	badChunksStore := &FileMetricsStore{filePath: filepath.Join(t.TempDir(), "m.json"), chunksDir: chunksAsFile, retentionDays: 7}
	if err := badChunksStore.archiveRolledMetrics(sample, "2026-01-02"); err == nil {
		t.Fatal("expected archiveRolledMetrics error when chunksDir is a file")
	}
	chunksDir := t.TempDir()
	mustMkdir(t, filepath.Join(chunksDir, "command_metrics_20260102.json"))
	collidingStore := &FileMetricsStore{filePath: filepath.Join(t.TempDir(), "m.json"), chunksDir: chunksDir, retentionDays: 7}
	if err := collidingStore.archiveRolledMetrics(sample, "2026-01-02"); err == nil {
		t.Fatal("expected archiveRolledMetrics error when chunk file path is a directory")
	}

	// writeTimeseriesPoints & writeTimeSeriesPoint edge guards and IO faults.
	(&FileMetricsStore{}).writeTimeseriesPoints(sample, "2026-01-02")
	badChunksStore.writeTimeseriesPoints(sample, "not-a-date")
	if err := writeTimeSeriesPoint("", "s", time.Now(), 1); err != nil {
		t.Fatalf("expected nil for empty dir in writeTimeSeriesPoint, got %v", err)
	}
	tsDir := t.TempDir()
	tsTime := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	mustMkdir(t, filepath.Join(tsDir, "my_series_20260102T0000.chunk"))
	if err := writeTimeSeriesPoint(tsDir, "my-series", tsTime, 5); err == nil {
		t.Fatal("expected writeTimeSeriesPoint OpenFile error when target chunk is a directory")
	}
}

func TestFileMetricsStore_QueryPruneAndListBoundaries(t *testing.T) {
	t.Parallel()

	var nilStore *FileMetricsStore
	if m, err := nilStore.GetMetricsForDate("2026-01-01"); err != nil || len(m) != 0 {
		t.Fatalf("nilStore.GetMetricsForDate = (%v, %v)", m, err)
	}
	noChunks := &FileMetricsStore{filePath: filepath.Join(t.TempDir(), "m.json"), retentionDays: 0}
	noChunks.metrics.Store(map[string]*CommandMetrics{})
	if err := noChunks.pruneChunks(); err != nil {
		t.Fatalf("pruneChunks retention<=0: %v", err)
	}
	if m, err := noChunks.GetMetricsForDate("2025-01-01"); err != nil || len(m) != 0 {
		t.Fatalf("noChunks.GetMetricsForDate = (%v, %v)", m, err)
	}
	if m, err := noChunks.GetAllTimeMetrics(); err != nil || len(m) != 0 {
		t.Fatalf("noChunks.GetAllTimeMetrics = (%v, %v)", m, err)
	}
	if dates, err := noChunks.ListRolledDates(); err != nil || len(dates) != 0 {
		t.Fatalf("noChunks.ListRolledDates = (%v, %v)", dates, err)
	}

	missingChunks := &FileMetricsStore{
		filePath:      filepath.Join(t.TempDir(), "m.json"),
		chunksDir:     filepath.Join(t.TempDir(), "missing-chunks"),
		retentionDays: 7,
	}
	missingChunks.metrics.Store(map[string]*CommandMetrics{})
	if m, err := missingChunks.GetAllTimeMetrics(); err != nil || len(m) != 0 {
		t.Fatalf("missingChunks.GetAllTimeMetrics = (%v, %v)", m, err)
	}
	if dates, err := missingChunks.ListRolledDates(); err != nil || len(dates) != 0 {
		t.Fatalf("missingChunks.ListRolledDates = (%v, %v)", dates, err)
	}

	fileAsChunks := filepath.Join(t.TempDir(), "chunks-is-file")
	mustWriteFile(t, fileAsChunks, []byte("x"))
	badDirStore := &FileMetricsStore{filePath: filepath.Join(t.TempDir(), "m.json"), chunksDir: fileAsChunks, retentionDays: 7}
	badDirStore.metrics.Store(map[string]*CommandMetrics{})
	if err := badDirStore.pruneChunks(); err == nil {
		t.Fatal("expected pruneChunks error when chunksDir is a file")
	}
	if _, err := badDirStore.GetAllTimeMetrics(); err == nil {
		t.Fatal("expected GetAllTimeMetrics error when chunksDir is a file")
	}
	if _, err := badDirStore.ListRolledDates(); err == nil {
		t.Fatal("expected ListRolledDates error when chunksDir is a file")
	}
}

func TestFileMetricsStore_CorruptChunksAndMixedEntries(t *testing.T) {
	t.Parallel()

	cDir := t.TempDir()
	mustMkdir(t, filepath.Join(cDir, "nested-dir"))
	mustWriteFile(t, filepath.Join(cDir, "ignore.txt"), []byte("hi"))
	mustMkdir(t, filepath.Join(cDir, "command_metrics_20250101.json"))
	mustWriteFile(t, filepath.Join(cDir, "command_metrics_20250102.json"), []byte("{corrupt"))
	mustWriteFile(t, filepath.Join(cDir, "command_metrics_20250103.json"), []byte(`{"metrics":null}`))

	s := &FileMetricsStore{filePath: filepath.Join(t.TempDir(), "m.json"), chunksDir: cDir, retentionDays: 7}
	s.metrics.Store(map[string]*CommandMetrics{})
	if err := s.pruneChunks(); err != nil {
		t.Fatalf("pruneChunks mixed entries: %v", err)
	}
	if m, err := s.GetMetricsForDate("2025-01-09"); err != nil || len(m) != 0 {
		t.Fatalf("GetMetricsForDate missing = (%v, %v)", m, err)
	}
	if _, err := s.GetMetricsForDate("2025-01-01"); err == nil {
		t.Fatal("expected GetMetricsForDate read error on directory chunk")
	}
	if _, err := s.GetMetricsForDate("2025-01-02"); err == nil {
		t.Fatal("expected GetMetricsForDate unmarshal error on corrupt chunk")
	}
	if m, err := s.GetMetricsForDate("2025-01-03"); err != nil || len(m) != 0 {
		t.Fatalf("GetMetricsForDate null metrics = (%v, %v)", m, err)
	}
	if _, err := s.GetAllTimeMetrics(); err != nil {
		t.Fatalf("GetAllTimeMetrics skipping bad chunks: %v", err)
	}
}

func TestFileMetricsStore_DeltaRolloverAndCompactionFaultBoundaries(t *testing.T) {
	t.Parallel()

	tmp, filePath := newTempMetricsFile(t)
	store, err := NewFileMetricsStoreWithConfig(filePath, filepath.Join(tmp, "chunks"), 7)
	if err != nil {
		t.Fatalf("NewFileMetricsStoreWithConfig: %v", err)
	}

	if err := store.RecordCommandExecution(nil); err == nil {
		t.Fatal("expected error for nil metric")
	}

	rawStore := &FileMetricsStore{filePath: filePath}
	rawStore.metrics.Store((map[string]*CommandMetrics)(nil))
	rawStore.applyDeltaInMemory(commandMetricDelta{Command: "zqk test", NormalizedCmd: "test", Timestamp: time.Now().UTC()}, "2026-01-05", 10)

	mustWriteFile(t, filePath, nil)
	if m, wd, err := store.readBaselineSnapshot(); err != nil || len(m) != 0 || wd != "" {
		t.Fatalf("empty baseline = (%v, %q, %v)", m, wd, err)
	}
	legacyJSON := `{"metrics":{"a":{"command":"a","normalized_cmd":"a","invocation_count":1}},"updated":"2026-01-04T12:00:00Z"}`
	mustWriteFile(t, filePath, []byte(legacyJSON))
	if _, wd, err := store.readBaselineSnapshot(); err != nil || wd != "2026-01-04" {
		t.Fatalf("legacy baseline windowDate = %q err=%v", wd, err)
	}

	badChunksFile := filepath.Join(tmp, "chunks-blocker")
	mustWriteFile(t, badChunksFile, []byte("file"))
	rollStore := &FileMetricsStore{filePath: filePath, chunksDir: badChunksFile, retentionDays: 7}
	rollStore.metrics.Store(map[string]*CommandMetrics{})
	deltaLines := `{"c":"a","n":"a","d":100,"s":true,"t":"2026-01-04T10:00:00Z"}` + "\n" +
		`{"c":"b","n":"b","d":200,"s":true,"t":"2026-01-05T10:00:00Z"}` + "\n"
	mustWriteFile(t, rollStore.deltaLogPath(), []byte(deltaLines))
	if err := rollStore.compactUnlocked("2026-01-06"); err != nil {
		t.Fatalf("compactUnlocked multi-day rollover: %v", err)
	}
	mustWriteFile(t, rollStore.deltaLogPath(), []byte(deltaLines))
	if err := rollStore.Load(); err != nil {
		t.Fatalf("Load multi-day rollover: %v", err)
	}
}

func TestFileMetricsStore_DeltaIOCollisionFaults(t *testing.T) {
	t.Parallel()

	tmp, filePath := newTempMetricsFile(t)
	chunksBlocker := filepath.Join(tmp, "chunks-file")
	mustWriteFile(t, chunksBlocker, []byte("file"))

	store := &FileMetricsStore{filePath: filePath, chunksDir: chunksBlocker, retentionDays: 7}
	store.metrics.Store(map[string]*CommandMetrics{"x": {Command: "x", InvocationCount: 1}})
	store.windowDate = "2026-01-01"

	deltaDir := store.deltaLogPath()
	mustMkdir(t, filepath.Join(deltaDir, "child"))
	if err := store.RecordCommandExecution(&CommandMetric{Command: "x", NormalizedCmd: "x", Timestamp: time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)}); err == nil {
		t.Fatal("expected appendDeltaRecord error when delta log path is a directory")
	}
	if err := store.clearDeltaLog(); err == nil {
		t.Fatal("expected clearDeltaLog error on non-empty directory")
	}
	if _, _, err := store.readDeltaRecords(); err == nil {
		t.Fatal("expected readDeltaRecords error when delta log path is a directory")
	}
	if _, err := store.loadStateFromDiskUnlocked("2026-01-02"); err == nil {
		t.Fatal("expected loadStateFromDiskUnlocked error when delta log is a directory")
	}
	if err := store.compactUnlocked("2026-01-02"); err == nil {
		t.Fatal("expected compactUnlocked error when delta log is a directory")
	}
	if err := store.recordWithDayRolloverUnlocked(commandMetricDelta{Command: "x", NormalizedCmd: "x", Timestamp: time.Now().UTC()}, "2026-01-02"); err == nil {
		t.Fatal("expected recordWithDayRolloverUnlocked error when delta log is a directory")
	}

	if err := fileutil.RemoveAll(deltaDir); err != nil {
		t.Fatalf("remove deltaDir: %v", err)
	}
	store.windowDate = "2026-01-01"
	if err := store.recordWithDayRolloverUnlocked(commandMetricDelta{Command: "y", NormalizedCmd: "y", Timestamp: time.Date(2026, 1, 2, 1, 0, 0, 0, time.UTC)}, "2026-01-02"); err != nil {
		t.Fatalf("recordWithDayRolloverUnlocked valid inMemWindow: %v", err)
	}
	store.setInMemoryState(map[string]*CommandMetrics{"y": {Command: "y", InvocationCount: 1}}, "not-a-valid-date", 0)
	if err := fileutil.Remove(filePath); err != nil {
		t.Fatalf("remove filePath: %v", err)
	}
	if err := store.recordWithDayRolloverUnlocked(commandMetricDelta{Command: "z", NormalizedCmd: "z", Timestamp: time.Date(2026, 1, 3, 1, 0, 0, 0, time.UTC)}, "2026-01-03"); err != nil {
		t.Fatalf("recordWithDayRolloverUnlocked bad inMemWindow date: %v", err)
	}

	blocked := filepath.Join(tmp, "blocked-parent")
	mustWriteFile(t, blocked, []byte("file"))
	openErrStore := &FileMetricsStore{filePath: filepath.Join(blocked, "m.json")}
	if _, _, err := openErrStore.readDeltaRecords(); err == nil {
		t.Fatal("expected readDeltaRecords Open ENOTDIR error")
	}
}
