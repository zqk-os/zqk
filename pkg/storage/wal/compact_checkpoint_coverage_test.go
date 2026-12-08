package wal

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCompactWAL_QuarantineCorruptLinesAndBoundaries(t *testing.T) {
	t.Run("empty project root returns error", func(t *testing.T) {
		if err := CompactWAL(""); err == nil {
			t.Fatal("expected error for empty projectRoot")
		}
	})

	t.Run("missing WAL file is a no-op", func(t *testing.T) {
		root := t.TempDir()
		if err := CompactWAL(root); err != nil {
			t.Fatalf("expected nil for missing WAL, got: %v", err)
		}
	})

	t.Run("appliedSeq zero keeps all records as no-op", func(t *testing.T) {
		root := t.TempDir()
		walDir := filepath.Join(root, paths.ProjectDataDir, paths.WalDir)
		if err := fileutil.MkdirAll(walDir, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		rec := WALRecord{Seq: 1, Op: "create", Kind: "goal", ID: "GOAL-1"}
		line, err := marshalCompactRecord(&rec)
		if err != nil {
			t.Fatal(err)
		}
		walPath := filepath.Join(walDir, objectWALFileName)
		if err := fileutil.WriteFile(walPath, append(line, '\n'), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if err := CompactWAL(root); err != nil {
			t.Fatalf("CompactWAL failed: %v", err)
		}
	})

	t.Run("compacts applied entries and quarantines corrupt lines", func(t *testing.T) {
		root := t.TempDir()
		walDir := filepath.Join(root, paths.ProjectDataDir, paths.WalDir)
		if err := fileutil.MkdirAll(walDir, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}

		rec1 := WALRecord{Seq: 1, Op: "create", Kind: "goal", ID: "GOAL-1"}
		rec2 := WALRecord{Seq: 2, Op: "update", Kind: "goal", ID: "GOAL-2"}
		line1, err := marshalCompactRecord(&rec1)
		if err != nil {
			t.Fatal(err)
		}
		line2, err := marshalCompactRecord(&rec2)
		if err != nil {
			t.Fatal(err)
		}

		content := string(line1) + "\n{corrupt-json-line\n" + string(line2) + "\n"
		walPath := filepath.Join(walDir, objectWALFileName)
		if err := fileutil.WriteFile(walPath, []byte(content), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if err := WriteAppliedSeq(root, 1); err != nil {
			t.Fatal(err)
		}

		if err := CompactWAL(root); err != nil {
			t.Fatalf("CompactWAL failed: %v", err)
		}

		compacted, err := fileutil.ReadFile(walPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(compacted), "GOAL-1") || strings.Contains(string(compacted), "corrupt-json-line") {
			t.Fatalf("expected GOAL-1 and corrupt line removed, got:\n%s", string(compacted))
		}
		if !strings.Contains(string(compacted), "GOAL-2") {
			t.Fatalf("expected GOAL-2 retained, got:\n%s", string(compacted))
		}

		quarantineDir := filepath.Join(walDir, "quarantine")
		entries, err := fileutil.ReadDir(quarantineDir)
		if err != nil || len(entries) == 0 {
			t.Fatalf("expected quarantine file created in %s, err=%v count=%d", quarantineDir, err, len(entries))
		}
	})
}

func TestWaitForWALProcessingCheckpoint_Boundaries(t *testing.T) {
	t.Run("empty root and non-positive timeout return nil", func(t *testing.T) {
		if err := WaitForWALProcessingCheckpoint("", time.Second, 1, 10*time.Millisecond); err != nil {
			t.Fatalf("unexpected error for empty root: %v", err)
		}
		if err := WaitForWALProcessingCheckpoint(t.TempDir(), 0, 1, 10*time.Millisecond); err != nil {
			t.Fatalf("unexpected error for zero timeout: %v", err)
		}
	})

	t.Run("missing or empty WAL file returns nil", func(t *testing.T) {
		root := t.TempDir()
		if err := WaitForWALProcessingCheckpoint(root, 50*time.Millisecond, 0, 0); err != nil {
			t.Fatalf("unexpected error for missing WAL: %v", err)
		}

		walPath := GetWALPath(root)
		if err := fileutil.EnsureDir(filepath.Dir(walPath)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(walPath, nil, paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if err := WaitForWALProcessingCheckpoint(root, 50*time.Millisecond, 1, 10*time.Millisecond); err != nil {
			t.Fatalf("unexpected error for empty WAL: %v", err)
		}
	})

	t.Run("fast path returns nil when appliedSeq already >= maxSeq", func(t *testing.T) {
		root := t.TempDir()
		walPath := GetWALPath(root)
		if err := fileutil.EnsureDir(filepath.Dir(walPath)); err != nil {
			t.Fatal(err)
		}
		rec := WALRecord{Seq: 5, Op: "create", Kind: "goal", ID: "GOAL-5"}
		line, err := marshalCompactRecord(&rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(walPath, append(line, '\n'), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if err := WriteAppliedSeq(root, 5); err != nil {
			t.Fatal(err)
		}
		if err := WaitForWALProcessingCheckpoint(root, 100*time.Millisecond, 1, 10*time.Millisecond); err != nil {
			t.Fatalf("expected fast-path nil, got: %v", err)
		}
	})

	t.Run("times out when checkpoint never advances", func(t *testing.T) {
		root := t.TempDir()
		walPath := GetWALPath(root)
		if err := fileutil.EnsureDir(filepath.Dir(walPath)); err != nil {
			t.Fatal(err)
		}
		rec := WALRecord{Seq: 10, Op: "create", Kind: "goal", ID: "GOAL-10"}
		line, err := marshalCompactRecord(&rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(walPath, append(line, '\n'), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if err := WriteAppliedSeq(root, 2); err != nil {
			t.Fatal(err)
		}
		err = WaitForWALProcessingCheckpoint(root, 40*time.Millisecond, 2, 10*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error when checkpoint never advances")
		}
	})
}
