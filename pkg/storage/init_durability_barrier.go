package storage

import (
	"context"
	"errors"

	"github.com/zqk-os/zqk/pkg/storage/filecas"
	idgen "github.com/zqk-os/zqk/pkg/storage/id_generation"
)

// AcquireInitDurabilityBarrier defers per-allocation ID sequence fsyncs for a bulk project-init
// scope and returns the barrier that ends it. The barrier syncs every sequence file written during
// the scope once and drains the darwin CAS publish sync queue, so init pays one durability barrier
// instead of one F_FULLFSYNC per allocated ID. Writes outside an acquired scope keep their
// per-write fsync. The barrier is idempotent and must run before init reports success.
func AcquireInitDurabilityBarrier() func(ctx context.Context) error {
	releaseSequenceSync := idgen.AcquireDeferredSequenceSync()
	return func(ctx context.Context) error {
		seqErr := releaseSequenceSync()
		drainErr := filecas.DrainDarwinSyncQueueContext(ctx)
		return errors.Join(seqErr, drainErr)
	}
}
