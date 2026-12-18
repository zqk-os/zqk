package metrics

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestTimeSeries_WriteAndReadRange(t *testing.T) {
	dir := t.TempDir()
	cfg := TimeSeriesConfig{
		ChunkDuration: time.Hour,
		Dir:           dir,
		Series:        "object_volume_audit_event",
	}

	w, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter error: %v", err)
	}
	start := time.Unix(1_700_000_000, 0).UTC()
	points := []TimeSeriesPoint{
		{Ts: start, Value: 100},
		{Ts: start.Add(10 * time.Minute), Value: 150},
		{Ts: start.Add(20 * time.Minute), Value: 180},
		{Ts: start.Add(70 * time.Minute), Value: 200}, // next chunk
	}
	for _, p := range points {
		if err := w.Append(p); err != nil {
			t.Fatalf("Append error: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close error: %v", err)
	}

	// sanity: chunk files exist
	files, err := fileutil.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir error: %v", err)
	}
	if len(files) == 0 {
		t.Fatalf("expected at least one chunk file, got 0")
	}

	r := NewTimeSeriesReader(cfg)
	var got []TimeSeriesPoint
	from := start.Add(-time.Minute)
	to := start.Add(2 * time.Hour)
	if err := r.Range(from, to, func(p TimeSeriesPoint) error {
		got = append(got, p)
		return nil
	}); err != nil {
		t.Fatalf("Range error: %v", err)
	}
	if len(got) != len(points) {
		t.Fatalf("expected %d points, got %d", len(points), len(got))
	}
	for i := range points {
		if !points[i].Ts.Equal(got[i].Ts) || points[i].Value != got[i].Value {
			t.Fatalf("point %d mismatch: want %+v got %+v", i, points[i], got[i])
		}
	}
}

func TestTimeSeries_SanitizeSeriesName(t *testing.T) {
	name := sanitizeSeriesName("object/volume:audit-event")
	if name != "object_volume_audit_event" {
		t.Fatalf("unexpected sanitized name: %q", name)
	}
	if filepath.Base(name) != name {
		t.Fatalf("sanitizeSeriesName should produce basename-safe string: %q", name)
	}
}

func TestTimeSeries_CommandMetricsChunks(t *testing.T) {
	dir := t.TempDir()
	cfg := TimeSeriesConfig{
		ChunkDuration: 24 * time.Hour,
		Dir:           dir,
		Series:        "total_invocations",
	}

	w, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter error: %v", err)
	}

	d1 := time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 9, 11, 0, 0, 0, 0, time.UTC)

	_ = w.Append(TimeSeriesPoint{Ts: d1, Value: 42})
	_ = w.Append(TimeSeriesPoint{Ts: d2, Value: 58})
	_ = w.Close()

	r := NewTimeSeriesReader(cfg)
	var pts []TimeSeriesPoint
	err = r.Range(d1.Add(-time.Hour), d2.Add(time.Hour), func(p TimeSeriesPoint) error {
		pts = append(pts, p)
		return nil
	})
	if err != nil {
		t.Fatalf("Range error: %v", err)
	}
	if len(pts) != 2 {
		t.Fatalf("expected 2 points, got %d", len(pts))
	}
	if pts[0].Value != 42 || pts[1].Value != 58 {
		t.Errorf("unexpected values: %v", pts)
	}
}

// Acceptance evidence for BLI-1797491816588857000-588731c7 / BLI-1797584612150166000-18208ad6:
// F-OBS-010 delta prevValue recovery across reopen/append.
func TestTimeSeries_ReopenAndAppendPreservesDeltaBaseline(t *testing.T) {
	dir := t.TempDir()
	cfg := TimeSeriesConfig{
		ChunkDuration: time.Hour,
		Dir:           dir,
		Series:        "reopen_delta_fidelity",
	}
	base := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	batch1 := []TimeSeriesPoint{
		{Ts: base, Value: 100},
		{Ts: base.Add(5 * time.Minute), Value: 150},
		{Ts: base.Add(10 * time.Minute), Value: 80},
	}
	w1, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter 1: %v", err)
	}
	for _, p := range batch1 {
		if err := w1.Append(p); err != nil {
			t.Fatalf("w1.Append: %v", err)
		}
	}
	if err := w1.Close(); err != nil {
		t.Fatalf("w1.Close: %v", err)
	}

	batch2 := []TimeSeriesPoint{
		{Ts: base.Add(15 * time.Minute), Value: 120},
		{Ts: base.Add(20 * time.Minute), Value: -50},
		{Ts: base.Add(25 * time.Minute), Value: 200},
	}
	w2, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter 2: %v", err)
	}
	for _, p := range batch2 {
		if err := w2.Append(p); err != nil {
			t.Fatalf("w2.Append: %v", err)
		}
	}
	if err := w2.Close(); err != nil {
		t.Fatalf("w2.Close: %v", err)
	}

	batch3 := []TimeSeriesPoint{
		{Ts: base.Add(30 * time.Minute), Value: 200},
		{Ts: base.Add(35 * time.Minute), Value: 0},
	}
	w3, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter 3: %v", err)
	}
	for _, p := range batch3 {
		if err := w3.Append(p); err != nil {
			t.Fatalf("w3.Append: %v", err)
		}
	}
	if err := w3.Close(); err != nil {
		t.Fatalf("w3.Close: %v", err)
	}

	var want []TimeSeriesPoint
	want = append(want, batch1...)
	want = append(want, batch2...)
	want = append(want, batch3...)

	var got []TimeSeriesPoint
	r := NewTimeSeriesReader(cfg)
	if err := r.Range(base.Add(-time.Minute), base.Add(time.Hour), func(p TimeSeriesPoint) error {
		got = append(got, p)
		return nil
	}); err != nil {
		t.Fatalf("Range: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("Range got %d points, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !got[i].Ts.Equal(want[i].Ts) || got[i].Value != want[i].Value {
			t.Fatalf("Range point %d mismatch: got %+v want %+v", i, got[i], want[i])
		}
	}

	var queryGot []TimeSeriesPoint
	if err := QueryRangePoints(context.Background(), cfg, base, base.Add(time.Hour), func(p TimeSeriesPoint) error {
		queryGot = append(queryGot, p)
		return nil
	}); err != nil {
		t.Fatalf("QueryRangePoints: %v", err)
	}
	if len(queryGot) != len(want) {
		t.Fatalf("QueryRangePoints got %d points, want %d", len(queryGot), len(want))
	}
	for i := range want {
		if !queryGot[i].Ts.Equal(want[i].Ts) || queryGot[i].Value != want[i].Value {
			t.Fatalf("QueryRangePoints point %d mismatch: got %+v want %+v", i, queryGot[i], want[i])
		}
	}
}

func TestTimeSeries_RotateBackToExistingChunkPreservesDeltaBaseline(t *testing.T) {
	dir := t.TempDir()
	cfg := TimeSeriesConfig{
		ChunkDuration: time.Hour,
		Dir:           dir,
		Series:        "rotate_back_fidelity",
	}
	base := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	w, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter: %v", err)
	}
	seq := []TimeSeriesPoint{
		{Ts: base, Value: 100},
		{Ts: base.Add(70 * time.Minute), Value: 500},
		{Ts: base.Add(10 * time.Minute), Value: 140},
		{Ts: base.Add(80 * time.Minute), Value: 450},
	}
	for _, p := range seq {
		if err := w.Append(p); err != nil {
			t.Fatalf("Append(%+v): %v", p, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	var got []TimeSeriesPoint
	r := NewTimeSeriesReader(cfg)
	if err := r.Range(base.Add(-time.Minute), base.Add(3*time.Hour), func(p TimeSeriesPoint) error {
		got = append(got, p)
		return nil
	}); err != nil {
		t.Fatalf("Range: %v", err)
	}

	want := []TimeSeriesPoint{
		{Ts: base, Value: 100},
		{Ts: base.Add(10 * time.Minute), Value: 140},
		{Ts: base.Add(70 * time.Minute), Value: 500},
		{Ts: base.Add(80 * time.Minute), Value: 450},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d points, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !got[i].Ts.Equal(want[i].Ts) || got[i].Value != want[i].Value {
			t.Fatalf("point %d mismatch: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestTimeSeries_ReopenAfterPartialTrailingFrameRecoversBaseline(t *testing.T) {
	dir := t.TempDir()
	cfg := TimeSeriesConfig{
		ChunkDuration: time.Hour,
		Dir:           dir,
		Series:        "partial_tail_recovery",
	}
	base := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	w1, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter 1: %v", err)
	}
	if err := w1.Append(TimeSeriesPoint{Ts: base, Value: 100}); err != nil {
		t.Fatalf("Append 1: %v", err)
	}
	if err := w1.Append(TimeSeriesPoint{Ts: base.Add(5 * time.Minute), Value: 125}); err != nil {
		t.Fatalf("Append 2: %v", err)
	}
	if err := w1.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}

	chunkName := sanitizeSeriesName(cfg.Series) + "_" + base.UTC().Truncate(cfg.ChunkDuration).Format("20060102T1504") + ".chunk"
	chunkPath := filepath.Join(dir, chunkName)
	f, err := fileutil.OpenFile(chunkPath, fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	if _, err := f.Write([]byte{0x80}); err != nil {
		_ = f.Close()
		t.Fatalf("Write partial byte: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close chunk file: %v", err)
	}

	w2, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter 2: %v", err)
	}
	if err := w2.Append(TimeSeriesPoint{Ts: base.Add(10 * time.Minute), Value: 160}); err != nil {
		t.Fatalf("Append 3: %v", err)
	}
	if err := w2.Close(); err != nil {
		t.Fatalf("Close 2: %v", err)
	}

	var got []TimeSeriesPoint
	r := NewTimeSeriesReader(cfg)
	if err := r.Range(base, base.Add(time.Hour), func(p TimeSeriesPoint) error {
		got = append(got, p)
		return nil
	}); err != nil {
		t.Fatalf("Range: %v", err)
	}
	want := []TimeSeriesPoint{
		{Ts: base, Value: 100},
		{Ts: base.Add(5 * time.Minute), Value: 125},
		{Ts: base.Add(10 * time.Minute), Value: 160},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d points, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !got[i].Ts.Equal(want[i].Ts) || got[i].Value != want[i].Value {
			t.Fatalf("point %d mismatch: got %+v want %+v", i, got[i], want[i])
		}
	}
}
