package processing

import (
	"context"
	"strings"
	"testing"
)

func TestProcessor_ProcessReferenceFile_NilGuards(t *testing.T) {
	var nilProc *Processor
	if _, err := nilProc.ProcessReferenceFile(context.Background(), &ReferenceFile{Format: formatData}, true); err == nil || !strings.Contains(err.Error(), "processor is nil") {
		t.Fatalf("expected nil processor error, got %v", err)
	}

	proc := NewProcessor(nil, "system")
	if _, err := proc.ProcessReferenceFile(context.Background(), nil, true); err == nil || !strings.Contains(err.Error(), "reference file is nil") {
		t.Fatalf("expected nil reference file error, got %v", err)
	}

	if _, err := proc.ProcessReferenceFile(context.Background(), &ReferenceFile{Format: formatData}, false); err == nil || !strings.Contains(err.Error(), "storage provider is nil") {
		t.Fatalf("expected nil storage provider error when dryRun=false, got %v", err)
	}

	if _, err := proc.ProcessReferenceFile(context.Background(), &ReferenceFile{Format: formatTemplate}, true); err == nil || !strings.Contains(err.Error(), "nil template") {
		t.Fatalf("expected nil template error, got %v", err)
	}
}
