package tsdb

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileTSDB_WriteAndRead(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tsdb")
	db, err := OpenFileTSDB(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := context.Background()
	start := time.Unix(1_700_000_000, 0).UTC()
	points := []DataPoint{
		{Timestamp: start, Value: 42.5},
		{Timestamp: start.Add(10 * time.Minute), Value: 43.25},
		{Timestamp: start.Add(20 * time.Minute), Value: 44.0},
	}
	for _, p := range points {
		if err := db.Write(ctx, "cpu_usage", p); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}

	got, err := db.Read(ctx, "cpu_usage", start.Add(-time.Minute), start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(points) {
		t.Fatalf("got %d points want %d", len(got), len(points))
	}
	for i := range points {
		if !got[i].Timestamp.Equal(points[i].Timestamp) {
			t.Fatalf("ts %d: got %v want %v", i, got[i].Timestamp, points[i].Timestamp)
		}
		if math.Abs(got[i].Value-points[i].Value) > 0.001 {
			t.Fatalf("val %d: got %v want %v", i, got[i].Value, points[i].Value)
		}
	}
}

func TestOpen_MemoryAndFile(t *testing.T) {
	mem, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mem.(*MemoryTSDB); !ok {
		t.Fatalf("want MemoryTSDB, got %T", mem)
	}
	_ = mem.Close()

	file, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := file.(*FileTSDB); !ok {
		t.Fatalf("want FileTSDB, got %T", file)
	}
	_ = file.Close()
}

func TestMemoryTSDB_ContextCanceled(t *testing.T) {
	db := NewMemoryTSDB()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := db.Write(ctx, "m", DataPoint{Timestamp: time.Now(), Value: 1}); err == nil {
		t.Fatal("want canceled write error")
	}
}

// Acceptance evidence for BLI-1797491816588857000-588731c7 / BLI-1797584612150166000-18208ad6:
// F-OBS-010 non-destructive FileTSDB.Read.
func TestFileTSDB_NonDestructiveRepeatedReadsAndSubsequentWrites(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tsdb-nondestructive")
	db, err := OpenFileTSDB(root)
	if err != nil {
		t.Fatalf("OpenFileTSDB: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()

	ctx := context.Background()
	base := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	if err := db.Write(ctx, "cpu_usage", DataPoint{Timestamp: base, Value: 10.5}); err != nil {
		t.Fatalf("Write 1: %v", err)
	}
	if err := db.Write(ctx, "cpu_usage", DataPoint{Timestamp: base.Add(10 * time.Minute), Value: 25.25}); err != nil {
		t.Fatalf("Write 2: %v", err)
	}

	got1, err := db.Read(ctx, "cpu_usage", base, base.Add(time.Hour))
	if err != nil {
		t.Fatalf("Read 1: %v", err)
	}
	got2, err := db.Read(ctx, "cpu_usage", base, base.Add(time.Hour))
	if err != nil {
		t.Fatalf("Read 2: %v", err)
	}
	if len(got1) != 2 || len(got2) != 2 {
		t.Fatalf("expected 2 points on repeated reads, got %d and %d", len(got1), len(got2))
	}
	for i := range got1 {
		if !got1[i].Timestamp.Equal(got2[i].Timestamp) || math.Abs(got1[i].Value-got2[i].Value) > 0.001 {
			t.Fatalf("repeated read mismatch at %d: %+v vs %+v", i, got1[i], got2[i])
		}
	}

	// Verify active writer was preserved (not closed/deleted on Read).
	db.state.mu.Lock()
	activeWriter := db.state.writers["cpu_usage"]
	db.state.mu.Unlock()
	if activeWriter == nil {
		t.Fatal("expected active writer for cpu_usage to remain open after non-destructive Read")
	}

	entriesBefore, err := fileutil.ReadDir(root)
	if err != nil || len(entriesBefore) == 0 {
		t.Fatalf("expected chunk files in %s, err=%v", root, err)
	}
	chunkName := ""
	for _, ent := range entriesBefore {
		if strings.HasSuffix(ent.Name(), ".chunk") {
			chunkName = ent.Name()
			break
		}
	}
	if chunkName == "" {
		t.Fatalf("expected a .chunk file in %s, got %+v", root, entriesBefore)
	}
	infoBefore, err := fileutil.Stat(filepath.Join(root, chunkName))
	if err != nil {
		t.Fatalf("stat chunk before: %v", err)
	}

	// Write more points into the same chunk after repeated reads.
	if err := db.Write(ctx, "cpu_usage", DataPoint{Timestamp: base.Add(20 * time.Minute), Value: 15.75}); err != nil {
		t.Fatalf("Write 3: %v", err)
	}
	if err := db.Write(ctx, "cpu_usage", DataPoint{Timestamp: base.Add(30 * time.Minute), Value: 40.0}); err != nil {
		t.Fatalf("Write 4: %v", err)
	}

	want := []DataPoint{
		{Timestamp: base, Value: 10.5},
		{Timestamp: base.Add(10 * time.Minute), Value: 25.25},
		{Timestamp: base.Add(20 * time.Minute), Value: 15.75},
		{Timestamp: base.Add(30 * time.Minute), Value: 40.0},
	}

	got3, err := db.Read(ctx, "cpu_usage", base, base.Add(time.Hour))
	if err != nil {
		t.Fatalf("Read 3: %v", err)
	}
	got4, err := db.Read(ctx, "cpu_usage", base, base.Add(time.Hour))
	if err != nil {
		t.Fatalf("Read 4: %v", err)
	}
	for label, got := range map[string][]DataPoint{"Read 3": got3, "Read 4": got4} {
		if len(got) != len(want) {
			t.Fatalf("%s: got %d points want %d: %+v", label, len(got), len(want), got)
		}
		for i := range want {
			if !got[i].Timestamp.Equal(want[i].Timestamp) || math.Abs(got[i].Value-want[i].Value) > 0.001 {
				t.Fatalf("%s point %d mismatch: got %+v want %+v", label, i, got[i], want[i])
			}
		}
	}

	infoAfter, err := fileutil.Stat(filepath.Join(root, chunkName))
	if err != nil {
		t.Fatalf("stat chunk after: %v", err)
	}
	if infoAfter.Size() <= infoBefore.Size() {
		t.Fatalf("expected chunk file size to grow across subsequent writes, before=%d after=%d", infoBefore.Size(), infoAfter.Size())
	}
}

func TestFileTSDB_ReadBoundaryOffsetsAcrossChunks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tsdb-boundaries")
	db, err := OpenFileTSDB(root)
	if err != nil {
		t.Fatalf("OpenFileTSDB: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()

	ctx := context.Background()
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 12, 17, 10, 30, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 17, 10, 59, 59, 0, time.UTC)
	t3 := time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)
	t4 := time.Date(2026, 12, 17, 11, 45, 0, 0, time.UTC)

	all := []DataPoint{
		{Timestamp: t0, Value: 10.0},
		{Timestamp: t1, Value: 20.0},
		{Timestamp: t2, Value: 35.5},
		{Timestamp: t3, Value: 12.25},
		{Timestamp: t4, Value: 50.0},
	}
	for _, p := range all {
		if err := db.Write(ctx, "mem_mb", p); err != nil {
			t.Fatalf("Write(%+v): %v", p, err)
		}
	}

	assertPoints := func(name string, got, want []DataPoint) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: got %d points, want %d: %+v", name, len(got), len(want), got)
		}
		for i := range want {
			if !got[i].Timestamp.Equal(want[i].Timestamp) || math.Abs(got[i].Value-want[i].Value) > 0.001 {
				t.Fatalf("%s point %d mismatch: got %+v want %+v", name, i, got[i], want[i])
			}
		}
	}

	// Exact single-point offset inside first chunk (tests delta accumulation across skipped frame t0).
	gotMid, err := db.Read(ctx, "mem_mb", t1, t1)
	if err != nil {
		t.Fatalf("Read [t1, t1]: %v", err)
	}
	assertPoints("single midpoint [t1, t1]", gotMid, all[1:2])

	// Exact chunk boundary crossing [10:59:59, 11:00:00].
	gotBoundary, err := db.Read(ctx, "mem_mb", t2, t3)
	if err != nil {
		t.Fatalf("Read [t2, t3]: %v", err)
	}
	assertPoints("chunk boundary [t2, t3]", gotBoundary, all[2:4])

	// Second chunk exact bounds [t3, t4].
	gotSecond, err := db.Read(ctx, "mem_mb", t3, t4)
	if err != nil {
		t.Fatalf("Read [t3, t4]: %v", err)
	}
	assertPoints("second chunk [t3, t4]", gotSecond, all[3:5])

	// Open-start range (zero start time).
	gotOpenStart, err := db.Read(ctx, "mem_mb", time.Time{}, t2)
	if err != nil {
		t.Fatalf("Read [zero, t2]: %v", err)
	}
	assertPoints("open start [zero, t2]", gotOpenStart, all[0:3])

	// Inverted range [t4, t0] must return error and leave data intact.
	if _, err := db.Read(ctx, "mem_mb", t4, t0); err == nil {
		t.Fatal("expected error for inverted range [t4, t0]")
	}

	// Full range after all boundary reads must remain completely intact.
	gotAll, err := db.Read(ctx, "mem_mb", t0, t4)
	if err != nil {
		t.Fatalf("Read [t0, t4]: %v", err)
	}
	assertPoints("full range [t0, t4]", gotAll, all)
}
