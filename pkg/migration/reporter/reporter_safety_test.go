package reporter

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReporter_ConcurrentAccessAndSnapshotIsolation(t *testing.T) {
	t.Parallel()
	r := NewReporter()
	r.Start()

	var wg sync.WaitGroup
	const workers = 8
	const perWorker = 25
	for i := 0; i < workers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test", "concurrent reporter writer").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				r.RecordObjectScanned()
				r.RecordObjectMigrated()
				r.RecordError("parse", "ID-1", "goal", "bad | pipe\nline", "a.yaml")
				r.RecordWarning("warn")
				r.RecordUnresolvedReference("REF-1")
				_ = r.GetReport()
			}
		})
	}
	wg.Wait()
	r.Finish()

	snap := r.GetReport()
	if snap.ObjectsScanned != workers*perWorker {
		t.Fatalf("expected %d scanned, got %d", workers*perWorker, snap.ObjectsScanned)
	}
	// Mutating snapshot must not affect internal report.
	snap.Warnings[0] = "mutated"
	if r.GetReport().Warnings[0] != "warn" {
		t.Fatal("snapshot mutation leaked into internal reporter state")
	}

	mdPath := filepath.Join(t.TempDir(), "report.md")
	if err := r.GenerateMarkdown(mdPath); err != nil {
		t.Fatalf("GenerateMarkdown: %v", err)
	}
	mdBytes, err := fileutil.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(mdBytes), `bad \| pipe line`) {
		t.Fatalf("expected escaped markdown cell, got:\n%s", string(mdBytes))
	}
}

func TestReporter_NilAndZeroValueGuards(t *testing.T) {
	t.Parallel()

	var nilRep *Reporter
	nilRep.Start()
	nilRep.Finish()
	nilRep.RecordObjectScanned()
	nilRep.RecordObjectMigrated()
	nilRep.RecordDocumentCreated()
	nilRep.RecordEntityCreated()
	nilRep.RecordEdgeCreated()
	nilRep.RecordError("t", "id", "k", "m", "f")
	nilRep.RecordWarning("w")
	nilRep.RecordUnresolvedReference("r")
	nilRep.RecordOrphanedEntity("e")
	nilRep.RecordDuplicateID("d")
	nilRep.RecordInvalidEdgeType("x")
	nilRep.RecordMissingRequiredField("id", "k", "f", "p")
	if nilRep.GetReport() == nil {
		t.Fatal("expected non-nil empty report on nil receiver")
	}
	if err := nilRep.GenerateJSON("out.json"); err == nil {
		t.Fatal("expected error on nil receiver GenerateJSON")
	}
	if err := nilRep.GenerateMarkdown("out.md"); err == nil {
		t.Fatal("expected error on nil receiver GenerateMarkdown")
	}

	// Zero-value Reporter should lazy-initialize safely without panicking.
	var zero Reporter
	zero.RecordObjectScanned()
	zero.RecordUnresolvedReference("REF-Z")
	if err := zero.GenerateJSON("   "); err == nil {
		t.Fatal("expected error for blank outputPath in GenerateJSON")
	}
	if err := zero.GenerateMarkdown("   "); err == nil {
		t.Fatal("expected error for blank outputPath in GenerateMarkdown")
	}
	if zero.GetReport().ObjectsScanned != 1 {
		t.Fatal("expected zero-value reporter to record count safely")
	}
}
