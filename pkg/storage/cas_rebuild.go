package storage

import (
	"context"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
)

// RebuildKindIndexResult summarizes rebuilding both .<kind>.index and .<kind>.hashes
// from existing CAS YAML files on disk.
type RebuildKindIndexResult struct {
	Kind         string   `json:"kind"`
	KindDir      string   `json:"kind_dir"`
	DryRun       bool     `json:"dry_run"`
	FilesScanned int      `json:"files_scanned"`
	IndexedCount int      `json:"indexed_count"`
	HashesCount  int      `json:"hashes_count"`
	CorruptFiles []string `json:"corrupt_files,omitempty"`
}

// RebuildCASKindIndexAndHashes scans kindDir for existing CAS YAML files and rebuilds
// .<kind>.index and .<kind>.hashes without touching any object YAML or running init.
func RebuildCASKindIndexAndHashes(ctx context.Context, kindDir, kind string, dryRun bool) (*RebuildKindIndexResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cas := filecas.NewContentAddressableStorage(kindDir, kind)
	idxRes, rebuildErr := cas.RebuildIndexFromDisk(dryRun)
	if idxRes == nil {
		return nil, rebuildErr
	}

	out := &RebuildKindIndexResult{
		Kind:         kind,
		KindDir:      kindDir,
		DryRun:       dryRun,
		FilesScanned: idxRes.FilesScanned,
		IndexedCount: idxRes.IndexedCount,
		HashesCount:  len(idxRes.Hashes),
		CorruptFiles: idxRes.CorruptFiles,
	}

	if !dryRun && (len(idxRes.Hashes) > 0 || rebuildErr == nil) {
		hr := NewHashRegistry(ctx, kind, kindDir)
		hr.SetSkipShutdownCoordinatorCheck(true)
		defer func() {
			_ = hr.Drain(ctx)
		}()
		for filename, hash := range idxRes.Hashes {
			hr.SetHash(filename, hash)
		}
		if saveErr := hr.Save(); saveErr != nil {
			if rebuildErr != nil {
				return out, errfmt.Errorf("%v; save hash registry: %w", rebuildErr, saveErr)
			}
			return out, errfmt.Newf("save hash registry for kind %s", kind).Wrap(saveErr)
		}
	}

	return out, rebuildErr
}
