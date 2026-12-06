package service

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/lifecycle"
)

func TestSynthesisService_NilGuards(t *testing.T) {
	t.Parallel()

	var nilSvc *SynthesisService
	if err := nilSvc.Run(context.Background()); err == nil {
		t.Fatal("expected error for nil SynthesisService")
	}

	if err := NewSynthesisService(nil, nil, nil).Run(context.Background()); err == nil {
		t.Fatal("expected error for nil WAL")
	}

	wal, err := lifecycle.NewLifecycleEventWAL(t.TempDir())
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL failed: %v", err)
	}
	if err := NewSynthesisService(wal, nil, nil).Run(context.Background()); err == nil {
		t.Fatal("expected error for nil manager")
	}
}
