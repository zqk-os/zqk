package id_generation

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestIDGenerationEdgeCoverage_CollectorGeneratorAndQueue(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	gen := NewGenerator(validation.NewIDValidator(""), tmpDir)

	// collectExistingIDs: missing dir returns empty slice, no error.
	ids, err := gen.collectExistingIDs(filepath.Join(tmpDir, "missing"), "goal")
	if err != nil || len(ids) != 0 {
		t.Fatalf("expected empty ids for missing dir, got (%v, %v)", ids, err)
	}

	// collectExistingIDs: skips subdirs and non-yaml files, keeps .yaml and .yml.
	sampleDir := filepath.Join(tmpDir, "goals")
	if err := fileutil.MkdirAll(filepath.Join(sampleDir, "subdir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	_ = fileutil.WriteStandardFile(filepath.Join(sampleDir, "readme.txt"), []byte("ignore"))
	_ = fileutil.WriteStandardFile(filepath.Join(sampleDir, "GOAL-001.yaml"), []byte("id: GOAL-001\n"))
	_ = fileutil.WriteStandardFile(filepath.Join(sampleDir, "GOAL-002.yml"), []byte("id: GOAL-002\n"))
	ids, err = gen.collectExistingIDs(sampleDir, "goal")
	if err != nil || len(ids) != 2 {
		t.Fatalf("expected 2 collected ids, got (%v, %v)", ids, err)
	}

	// collectExistingIDs: regular file as kindDir returns read error.
	blocker := filepath.Join(tmpDir, "blocker")
	_ = fileutil.WriteStandardFile(blocker, []byte("x"))
	if _, err := gen.collectExistingIDs(blocker, "goal"); err == nil {
		t.Fatalf("expected error reading regular file as directory")
	}

	// Generator.GenerateNextID: unknown strategy and unknown kind errors.
	if _, err := gen.GenerateNextID(context.Background(), "goal", StrategyConfig{Strategy: "nonexistent-strategy"}); err == nil {
		t.Fatalf("expected error for unknown strategy")
	}
	if _, err := gen.GenerateNextID(context.Background(), "nonexistent_kind_xyz", StrategyConfig{}); err == nil {
		t.Fatalf("expected error for unknown object kind")
	}

	// Generator.GenerateNextID: sequential with params (min_digits, start_at, buffer_size) and uuid with params.
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir, "process", "goals"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process goals: %v", err)
	}
	seqID, err := gen.GenerateNextID(context.Background(), "goal", StrategyConfig{
		Strategy: "sequential",
		Params: map[string]any{
			"min_digits":  4,
			"start_at":    10,
			"buffer_size": 4,
		},
	})
	if err != nil || seqID == "" {
		t.Fatalf("expected sequential ID with params, got (%q, %v)", seqID, err)
	}

	uuidID, err := gen.GenerateNextID(context.Background(), "goal", StrategyConfig{
		Strategy: "uuid",
		Params:   map[string]any{"length": 8},
	})
	if err != nil || uuidID == "" {
		t.Fatalf("expected uuid ID with params, got (%q, %v)", uuidID, err)
	}

	// BatchIDGenerator: GetMaxSequence, SetSequenceFileDir, GenerateBatchIDs, and cancelled scanDirectory.
	batchDir := filepath.Join(tmpDir, "batch-goals")
	_ = fileutil.MkdirAll(batchDir, paths.DirPerm755)
	_ = fileutil.WriteStandardFile(filepath.Join(batchDir, "GOAL-005.yaml"), []byte("id: GOAL-005\n"))
	bg := NewBatchIDGenerator(context.Background(), batchDir, "goal", "GOAL", 3, 1)
	seqDir := filepath.Join(tmpDir, "seq-files")
	_ = fileutil.MkdirAll(seqDir, paths.DirPerm755)
	bg.SetSequenceFileDir(seqDir)

	maxSeq, err := bg.GetMaxSequence()
	if err != nil || maxSeq < 5 {
		t.Fatalf("expected maxSeq >= 5, got (%d, %v)", maxSeq, err)
	}
	// Second call hits cache path.
	if maxSeq2, err := bg.GetMaxSequence(); err != nil || maxSeq2 < 5 {
		t.Fatalf("expected cached maxSeq >= 5, got (%d, %v)", maxSeq2, err)
	}
	batch, err := bg.GenerateBatchIDs(3)
	if err != nil || len(batch) != 3 {
		t.Fatalf("expected 3 batch IDs, got (%v, %v)", batch, err)
	}
	if singleBatch, err := bg.GenerateBatchIDs(0); err != nil || len(singleBatch) != 1 {
		t.Fatalf("expected 1 clamped batch ID for count=0, got (%v, %v)", singleBatch, err)
	}

	// Cancelled context on fresh dir hits scanDirectory cancellation error.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	bgCancel := NewBatchIDGenerator(cancelCtx, filepath.Join(tmpDir, "cancel-dir"), "goal", "GOAL", 3, 1)
	if err := bgCancel.scanDirectory(); err == nil {
		t.Fatalf("expected scanDirectory error on cancelled context")
	}

	// QueueManager: GetPendingCount, IsDrained, Drain, Stop.
	mgr := NewQueueManager(context.Background())
	defer mgr.Stop()
	if !mgr.IsDrained() || mgr.GetPendingCount() != 0 {
		t.Fatalf("expected fresh QueueManager to be drained with 0 pending")
	}
	q := mgr.GetOrCreateQueue(batchDir, "goal", "GOAL", 3, 1, 4)
	if q == nil {
		t.Fatalf("expected non-nil IDQueue from GetOrCreateQueue")
	}
	_ = mgr.GetPendingCount()
	_ = mgr.IsDrained()
	_ = mgr.Drain(context.Background())
}
