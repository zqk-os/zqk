package id_generation

import (
	"context"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
)

func generateRefillBatch(generator *BatchIDGenerator, needed int) (ids []string, done bool, err error) {
	if needed <= 0 {
		return nil, true, nil
	}
	// Generate batch of IDs using underlying generator (outside lock - may do I/O)
	ids, err = generator.GenerateBatchIDs(needed)
	if err != nil {
		return nil, false, errfmt.Newf(ConstFailedToGenerateBatchIDs).Wrap(err)
	}
	return ids, false, nil
}

func (q *IDQueue) storeRefilledIDsLocked(ids []string, replace bool) {
	if replace {
		q.ids = append(q.ids[:0], ids...)
	} else {
		q.ids = append(q.ids, ids...)
	}
	q.lastRefill = time.Now()
	q.refillCount++
}

func (q *IDQueue) refillFromGenerator(generator *BatchIDGenerator, needed int, cancelCtx context.Context, replace bool) error {
	ids, done, err := generateRefillBatch(generator, needed)
	if done || err != nil {
		return err
	}
	if cancelCtx != nil {
		if err := cancelCtx.Err(); err != nil {
			return err
		}
	}
	runInLockLogged(&q.mu, locknames.LockNameIdQueueRefillAppend, func() {
		q.storeRefilledIDsLocked(ids, replace)
	})
	return nil
}
