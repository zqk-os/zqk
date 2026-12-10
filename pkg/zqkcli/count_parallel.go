package internal

import (
	"runtime"
	"sync"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/storage"
)

func CountAllKindsParallel(proc *cli.Processor, storageProvider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, kinds []string, flags *CountFlags) (map[string]int, error) {
	if len(kinds) == 0 {
		return map[string]int{}, nil
	}
	if storageProvider == nil {
		return nil, errfmt.Errorf("count: storage provider is nil")
	}
	counts := make(map[string]int, len(kinds))
	results := make([]int, len(kinds))
	var wg sync.WaitGroup
	errCh := make(chan error, len(kinds))

	maxWorkers := runtime.GOMAXPROCS(0)
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	if maxWorkers > 8 {
		maxWorkers = 8
	}
	sem := make(chan struct{}, maxWorkers)

	for i, kind := range kinds {
		idx, k := i, kind
		sem <- struct{}{}
		goroutinelabels.NewGoroutine("zqkcli", "count-kind").WithWaitGroup(&wg).StartSimple(func() {
			defer func() { <-sem }()
			count, err := countKind(proc, storageProvider, secCtx, storageCtx, k, flags, false)
			if err != nil {
				errCh <- err
				return
			}
			results[idx] = count
		})
	}

	wg.Wait()
	close(errCh)
	if len(errCh) > 0 {
		return nil, <-errCh
	}
	for i, k := range kinds {
		counts[k] = results[i]
	}
	return counts, nil
}
