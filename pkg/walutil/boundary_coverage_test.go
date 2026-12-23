package walutil

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type sampleWALEvent struct {
	Seq int64  `json:"seq"`
	Msg string `json:"msg"`
}

func parseSampleWALEvent(line []byte) (*sampleWALEvent, error) {
	var ev sampleWALEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		return nil, err
	}
	return &ev, nil
}

func TestJSONLineWAL_OpenAppendSyncAndScanBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Empty arguments fail closed.
	_, err := OpenJSONLineWAL[sampleWALEvent]("", "a.wal", ".ck", 1024)
	require.Error(t, err)
	_, err = OpenJSONLineWAL[sampleWALEvent](root, "", ".ck", 1024)
	require.Error(t, err)
	_, err = OpenJSONLineWAL[sampleWALEvent](root, "a.wal", "", 1024)
	require.Error(t, err)

	// nil nextSeqFn falls back to ReadLastSeqFromJSONLines and clamps nextSeq < 1 to 1.
	w, err := openJSONLineWALWithNextSeqAndSyncDir[sampleWALEvent](root, "nilfn.wal", ".ck", 1024, nil, func(string) error { return nil })
	require.NoError(t, err)
	assert.Equal(t, int64(1), w.nextSeq)
	require.NoError(t, w.Close())

	// nextSeqFn returning 0 clamps to 1; nextSeqFn error fails closed.
	wZero, err := openJSONLineWALWithNextSeqAndSyncDir[sampleWALEvent](root, "zero.wal", ".ck", 1024, func(string, string) (int64, error) { return 0, nil }, func(string) error { return nil })
	require.NoError(t, err)
	assert.Equal(t, int64(1), wZero.nextSeq)
	require.NoError(t, wZero.Close())

	_, err = openJSONLineWALWithNextSeqAndSyncDir[sampleWALEvent](root, "errfn.wal", ".ck", 1024, func(string, string) (int64, error) { return 0, errors.New("seq boom") }, func(string) error { return nil })
	require.Error(t, err)

	// Oversized line, closed WAL Append/Sync, and idempotent double Close.
	wLim, err := OpenJSONLineWAL[sampleWALEvent](root, "lim.wal", ".ck", 16)
	require.NoError(t, err)
	require.Error(t, wLim.Append(func(seq int64, _ time.Time) sampleWALEvent {
		return sampleWALEvent{Seq: seq, Msg: "this-payload-exceeds-sixteen-bytes"}
	}, 16))
	require.NoError(t, wLim.Close())
	require.NoError(t, wLim.Close())
	require.ErrorIs(t, wLim.Append(func(seq int64, _ time.Time) sampleWALEvent { return sampleWALEvent{Seq: seq} }, 1024), ErrWALClosed)
	require.ErrorIs(t, wLim.Sync(), ErrWALClosed)

	// Marshal failure in Append fails closed.
	wBad, err := OpenJSONLineWAL[map[string]any](root, "badmarshal.wal", ".ck", 1024)
	require.NoError(t, err)
	require.Error(t, wBad.Append(func(_ int64, _ time.Time) map[string]any {
		return map[string]any{"bad": func() {}}
	}, 1024))
	require.NoError(t, wBad.Close())

	// ScanFileLines handles missing file, default maxLineSize <= 0, and ExtractSeqFromJSON edges.
	require.NoError(t, ScanFileLines(filepath.Join(root, "missing.wal"), 0, func([]byte) {}))
	assert.Equal(t, int64(0), ExtractSeqFromJSON([]byte("not-json")))
	assert.Equal(t, int64(0), ExtractSeqFromJSON([]byte(`{"seq":"str"}`)))
	assert.Equal(t, int64(7), ExtractSeqFromJSON([]byte(`{"seq":7}`)))
	assert.Equal(t, int64(0), ExtractSeqFromAnyJSON(func() {}))
}

func TestReplayFromCursor_NegativeAndQuarantineBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Missing WAL returns empty stats cleanly without error.
	stats, err := ReplayFromCursor[sampleWALEvent](
		filepath.Join(root, "absent.wal"), 0, ReplayCursor{},
		parseSampleWALEvent, func(e *sampleWALEvent) int64 { return e.Seq }, func(*sampleWALEvent) error { return nil },
	)
	require.NoError(t, err)
	assert.Equal(t, 0, stats.Scanned)

	// CRLF lines, oversized line quarantine, and negative/past-EOF cursor reset.
	walPath := filepath.Join(root, "replay.wal")
	walBody := "{\"seq\":1,\"msg\":\"a\"}\r\n{\"seq\":2,\"msg\":\"this-is-an-oversized-line-for-quarantine\"}\n{\"seq\":3,\"msg\":\"b\"}\n"
	require.NoError(t, fileutil.WriteStandardFile(walPath, []byte(walBody)))

	var gotSeqs []int64
	stats, err = ReplayFromCursor[sampleWALEvent](
		walPath, 32, ReplayCursor{Seq: 0, Offset: 99999},
		parseSampleWALEvent, func(e *sampleWALEvent) int64 { return e.Seq },
		func(e *sampleWALEvent) error {
			gotSeqs = append(gotSeqs, e.Seq)
			return nil
		},
	)
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 3}, gotSeqs)
	assert.Equal(t, 1, stats.Oversized)

	// Verify precedingLineMatchesSeq(f, start, 0) and offsetAtLineBoundary on closed file.
	f, err := fileutil.Open(walPath)
	require.NoError(t, err)
	assert.True(t, precedingLineMatchesSeq(f, 1, 0))
	require.NoError(t, f.Close())
	assert.False(t, offsetAtLineBoundary(f, 1))
	assert.False(t, precedingLineMatchesSeq(f, 1, 1))

	// Unreadable WAL exercises idle stat-only skip (cursor.Offset == size) and open error (cursor.Offset != size).
	if os.Geteuid() != 0 {
		noReadPath := filepath.Join(root, "noread.wal")
		require.NoError(t, fileutil.WriteStandardFile(noReadPath, []byte("{\"seq\":1}\n")))
		info, statErr := fileutil.Stat(noReadPath)
		require.NoError(t, statErr)
		require.NoError(t, os.Chmod(noReadPath, 0o000))
		t.Cleanup(func() {
			assert.NoError(t, os.Chmod(noReadPath, 0o644))
		})

		idleStats, idleErr := ReplayFromCursor[sampleWALEvent](
			noReadPath, 1024, ReplayCursor{Seq: 1, Offset: info.Size()},
			parseSampleWALEvent, func(e *sampleWALEvent) int64 { return e.Seq }, func(*sampleWALEvent) error { return nil },
		)
		require.NoError(t, idleErr)
		assert.Equal(t, info.Size(), idleStats.Cursor.Offset)

		_, openErr := ReplayFromCursor[sampleWALEvent](
			noReadPath, 1024, ReplayCursor{Seq: 0, Offset: 0},
			parseSampleWALEvent, func(e *sampleWALEvent) int64 { return e.Seq }, func(*sampleWALEvent) error { return nil },
		)
		require.Error(t, openErr)
		require.Error(t, ScanFileLines(noReadPath, 1024, func([]byte) {}))
	}

	// quarantineCorruptedWALLine handles empty inputs and blocked quarantine directory gracefully.
	quarantineCorruptedWALLine("", []byte("x"), "empty-path")
	quarantineCorruptedWALLine(walPath, nil, "empty-payload")
	qBlockDir := filepath.Join(root, "qblock")
	require.NoError(t, fileutil.MkdirAll(qBlockDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(qBlockDir, "quarantine"), []byte("blocker")))
	quarantineCorruptedWALLine(filepath.Join(qBlockDir, "blocked.wal"), []byte("{bad"), "blocked-dir")

	// FormatReplayCursorCheckpoint round-trips through ParseReplayCursorCheckpoint.
	encoded := FormatReplayCursorCheckpoint(ReplayCursor{Seq: 9, Offset: 128})
	parsed, err := ParseReplayCursorCheckpoint(encoded)
	require.NoError(t, err)
	assert.Equal(t, ReplayCursor{Seq: 9, Offset: 128}, parsed)
}

func TestReplayFromCursor_RewriteSkipAndErrorBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	walPath := filepath.Join(root, "compacted.wal")
	line1 := "{\"seq\":1,\"msg\":\"one\"}\n"
	line2 := "{\"seq\":2,\"msg\":\"two\"}\n"
	line3 := "{\"seq\":3,\"msg\":\"three\"}\n"
	require.NoError(t, fileutil.WriteStandardFile(walPath, []byte(line1+line2+line3)))

	// Mismatched cursor.Seq at a valid line boundary forces fallback from offset 0 and cheap-skips seq <= cursor.Seq.
	var replayed []int64
	stats, err := ReplayFromCursor[sampleWALEvent](
		walPath, 1024, ReplayCursor{Seq: 2, Offset: int64(len(line1))},
		parseSampleWALEvent, func(e *sampleWALEvent) int64 { return e.Seq },
		func(e *sampleWALEvent) error {
			replayed = append(replayed, e.Seq)
			return nil
		},
	)
	require.NoError(t, err)
	assert.Equal(t, []int64{3}, replayed)
	assert.Equal(t, int64(3), stats.Cursor.Seq)

	// Callback error stops replay immediately and propagates the error.
	stopErr := errors.New("stop replay")
	_, err = ReplayFromCursor[sampleWALEvent](
		walPath, 1024, ReplayCursor{},
		parseSampleWALEvent, func(e *sampleWALEvent) int64 { return e.Seq },
		func(*sampleWALEvent) error { return stopErr },
	)
	require.ErrorIs(t, err, stopErr)

	// Preceding line without seq returns true from precedingLineMatchesSeq.
	noSeqPath := filepath.Join(root, "noseq.wal")
	noSeqLine := "{\"msg\":\"no-seq\"}\n"
	require.NoError(t, fileutil.WriteStandardFile(noSeqPath, []byte(noSeqLine+line2)))
	nf, err := fileutil.Open(noSeqPath)
	require.NoError(t, err)
	assert.True(t, precedingLineMatchesSeq(nf, int64(len(noSeqLine)), 5))
	require.NoError(t, nf.Close())

	// Read-only quarantine directory exercises WriteFile failure path cleanly.
	if os.Geteuid() != 0 {
		roBase := filepath.Join(root, "roq")
		roQuarantine := filepath.Join(roBase, "quarantine")
		require.NoError(t, fileutil.MkdirAll(roQuarantine, paths.DirPerm755))
		require.NoError(t, os.Chmod(roQuarantine, 0o555))
		t.Cleanup(func() {
			assert.NoError(t, os.Chmod(roQuarantine, 0o755))
		})
		quarantineCorruptedWALLine(filepath.Join(roBase, "events.wal"), []byte("{corrupt"), "readonly-quarantine")

		// Read-only projectRoot exercises MkdirAll error branch during OpenJSONLineWAL.
		roRoot := filepath.Join(root, "ro-project")
		require.NoError(t, fileutil.MkdirAll(roRoot, paths.DirPerm755))
		require.NoError(t, os.Chmod(roRoot, 0o555))
		t.Cleanup(func() {
			assert.NoError(t, os.Chmod(roRoot, 0o755))
		})
		_, mkErr := OpenJSONLineWAL[sampleWALEvent](roRoot, "x.wal", ".ck", 1024)
		require.Error(t, mkErr)
	}

	// Passing a directory to ReplayFromCursor exercises the non-EOF reader error branch.
	dirAsWAL := filepath.Join(root, "dir-as-wal")
	require.NoError(t, fileutil.MkdirAll(dirAsWAL, paths.DirPerm755))
	_, readDirErr := ReplayFromCursor[sampleWALEvent](
		dirAsWAL, 1024, ReplayCursor{},
		parseSampleWALEvent, func(e *sampleWALEvent) int64 { return e.Seq }, func(*sampleWALEvent) error { return nil },
	)
	require.Error(t, readDirErr)
}
