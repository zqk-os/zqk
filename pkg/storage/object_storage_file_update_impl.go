package storage

import (
	"context"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func (f *FileObjectStorage) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if f.closed.Load() {
		return ErrStorageClosed
	}
	if err := f.CheckTestRepoWriteGuard(); err != nil {
		return err
	}
	handled, err := f.updateViaKernelIfNeeded(ctx, secCtx, id, updates)
	if err != nil || handled {
		return err
	}
	return f.withObjectUpdateLock(ctx, id, func() error {
		p, err := f.prepareAndMergeFileObjectUpdate(ctx, secCtx, id, updates)
		if err != nil {
			return err
		}
		return f.persistFileObjectUpdate(p)
	})
}

func (f *FileObjectStorage) prepareAndMergeFileObjectUpdate(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) (*fileObjectUpdatePrep, error) {
	p, err := f.prepareFileObjectUpdate(ctx, secCtx, id, updates)
	if err != nil {
		return nil, err
	}
	if err := f.mergeFileObjectUpdate(p); err != nil {
		return nil, err
	}
	if err := checkPreCommitContext(p.ctx); err != nil {
		return nil, err
	}
	return p, nil
}

// computeUpdatesMap returns a map of field names to new values for fields that were added or changed.
// Used when building change journal entries from previous and new full state (e.g. stream-backed apply).
