package id_generation

import (
	"errors"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// syncSequenceFileFn persists one sequence file write (F_FULLFSYNC on darwin).
var syncSequenceFileFn = func(f *fileutil.File) error { return f.Sync() }

var deferredSequenceSync struct {
	mu   sync.Mutex
	refs int
	open map[string]*fileutil.File
}

// AcquireDeferredSequenceSync starts a bulk-seeding scope (e.g. project init) in which each
// sequence file is opened once and its writes skip the per-allocation fsync. Allocation stays
// flock-serialized and visible to other processes through the page cache, so a process crash
// cannot hand out a duplicate ID; only power-loss durability is deferred to a single barrier.
// The returned release function is idempotent; the last release fsyncs and closes every sequence
// file used during the scope exactly once.
func AcquireDeferredSequenceSync() func() error {
	deferredSequenceSync.mu.Lock()
	deferredSequenceSync.refs++
	if deferredSequenceSync.open == nil {
		deferredSequenceSync.open = make(map[string]*fileutil.File)
	}
	deferredSequenceSync.mu.Unlock()

	var released atomic.Bool
	return func() error {
		if !released.CompareAndSwap(false, true) {
			return nil
		}
		deferredSequenceSync.mu.Lock()
		deferredSequenceSync.refs--
		if deferredSequenceSync.refs > 0 {
			deferredSequenceSync.mu.Unlock()
			return nil
		}
		open := deferredSequenceSync.open
		deferredSequenceSync.open = nil
		deferredSequenceSync.mu.Unlock()
		return syncAndCloseDeferredSequenceFiles(open)
	}
}

// IsSequenceSyncDeferred reports whether an AcquireDeferredSequenceSync scope is active.
func IsSequenceSyncDeferred() bool {
	deferredSequenceSync.mu.Lock()
	defer deferredSequenceSync.mu.Unlock()
	return deferredSequenceSync.refs > 0
}

// openSequenceFile opens seqPath for one allocation. Inside a deferred scope the descriptor is
// cached and reused; the returned closer is then a no-op and the barrier closes it.
// Callers must hold the per-path process mutex.
func openSequenceFile(seqPath string) (*fileutil.File, func(), error) {
	if cached := cachedSequenceFile(seqPath); cached != nil {
		return cached, func() {}, nil
	}
	file, err := fileutil.OpenFile(seqPath, fileutil.O_RDWR|fileutil.O_CREATE, paths.FilePerm600)
	if err != nil {
		return nil, nil, err
	}
	closeFile := func() { logging.LogSwallowedError(file.Close()) }
	deferredSequenceSync.mu.Lock()
	defer deferredSequenceSync.mu.Unlock()
	if deferredSequenceSync.refs > 0 {
		deferredSequenceSync.open[seqPath] = file
		return file, func() {}, nil
	}
	return file, closeFile, nil
}

func cachedSequenceFile(seqPath string) *fileutil.File {
	deferredSequenceSync.mu.Lock()
	defer deferredSequenceSync.mu.Unlock()
	if deferredSequenceSync.refs == 0 {
		return nil
	}
	return deferredSequenceSync.open[seqPath]
}

// syncSequenceFile fsyncs file now unless it is the scope-cached descriptor for seqPath, which
// the scope barrier syncs once.
func syncSequenceFile(file *fileutil.File, seqPath string) error {
	if cachedSequenceFile(seqPath) == file {
		return nil
	}
	return syncSequenceFileFn(file)
}

func syncAndCloseDeferredSequenceFiles(open map[string]*fileutil.File) error {
	seqPaths := make([]string, 0, len(open))
	for p := range open {
		seqPaths = append(seqPaths, p)
	}
	sort.Strings(seqPaths)
	var errs []error
	for _, seqPath := range seqPaths {
		if err := syncAndCloseSequenceFile(seqPath, open[seqPath]); err != nil {
			errs = append(errs, errfmt.Newf("%s %s", ConstSyncSequenceFile, seqPath).Wrap(err))
		}
	}
	return errors.Join(errs...)
}

func syncAndCloseSequenceFile(seqPath string, file *fileutil.File) error {
	procMu := getSeqFileMutex(seqPath)
	procMu.Lock()
	defer procMu.Unlock()
	syncErr := syncSequenceFileFn(file)
	if closeErr := file.Close(); closeErr != nil {
		logging.LogSwallowedError(closeErr)
	}
	return syncErr
}
