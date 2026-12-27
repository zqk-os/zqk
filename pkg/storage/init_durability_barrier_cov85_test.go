package storage

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/storage/filecas"
	idgen "github.com/zqk-os/zqk/pkg/storage/id_generation"
)

func TestAcquireInitDurabilityBarrier_DefersSequenceSyncUntilBarrier(t *testing.T) {
	if idgen.IsSequenceSyncDeferred() {
		t.Fatal("sequence sync deferred before the init scope was acquired")
	}

	barrier := AcquireInitDurabilityBarrier()
	if !idgen.IsSequenceSyncDeferred() {
		t.Fatal("init scope must defer per-allocation sequence fsyncs")
	}

	if err := barrier(t.Context()); err != nil {
		t.Fatalf("durability barrier: %v", err)
	}
	if idgen.IsSequenceSyncDeferred() {
		t.Fatal("barrier must end the deferred sequence sync scope")
	}
	if !filecas.IsDarwinSyncQueueDrained() {
		t.Fatal("barrier must drain the CAS publish sync queue")
	}
}

func TestAcquireInitDurabilityBarrier_IsIdempotentAndKeepsNestedScope(t *testing.T) {
	outer := AcquireInitDurabilityBarrier()
	inner := AcquireInitDurabilityBarrier()

	for range 2 {
		if err := inner(t.Context()); err != nil {
			t.Fatalf("inner barrier: %v", err)
		}
	}
	if !idgen.IsSequenceSyncDeferred() {
		t.Fatal("repeated inner barrier released the outer init scope")
	}
	if err := outer(t.Context()); err != nil {
		t.Fatalf("outer barrier: %v", err)
	}
	if idgen.IsSequenceSyncDeferred() {
		t.Fatal("outer barrier must end the deferred sequence sync scope")
	}
}
