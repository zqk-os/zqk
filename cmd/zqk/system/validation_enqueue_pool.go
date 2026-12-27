package system

import (
	stdcontext "context"
	"path/filepath"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
)

// Incremental validation after CUD is syscall-heavy (os.ReadFile per compose lookup).
// One StartSimple per object exhausted the CLI 512-thread cap during object promote
// (2026-09-13 dump: thousands of enqueue_validation_for_object Gs in syscall.Open).
const (
	incrementalValidationMaxWorkers = 8
	incrementalValidationQueue      = 128

	// incrementalValidationTeardownTimeout matches the storage teardown WAL/shutdown budget so a
	// wedged job is logged instead of stalling every later cleanup in the test binary.
	incrementalValidationTeardownTimeout = 45 * time.Second
)

func init() {
	storage.RegisterProjectTestTeardownHook(joinIncrementalValidationForProjectTeardown)
}

// joinIncrementalValidationForProjectTeardown waits for incremental validation on projectRoot and
// then for the background object ID cache build those jobs schedule. The build opens its own
// FileObjectStorage under the root, whose WAL replay recreates .zqk after the caller's storage
// has shut down, so the order matters: jobs first, then the build they may have started.
func joinIncrementalValidationForProjectTeardown(projectRoot string) {
	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), incrementalValidationTeardownTimeout)
	defer cancel()
	logging.LogSwallowedError(WaitIncrementalValidationForProject(ctx, projectRoot))
	logging.LogSwallowedError(WaitProjectCacheBackgroundWork(ctx, projectRoot))
}

var (
	incrementalValidationPoolOnce sync.Once
	incrementalValidationPoolInst *goroutinelabels.Pool
)

func incrementalValidationWorkerCount() int {
	n := incrementalValidationMaxWorkers
	if cfg := concurrency.GetGlobalConcurrencyConfig(); cfg != nil && cfg.ValidatorMaxWorkers > 0 && cfg.ValidatorMaxWorkers < n {
		n = cfg.ValidatorMaxWorkers
	}
	if n < 1 {
		return 1
	}
	return n
}

func incrementalValidationPool() *goroutinelabels.Pool {
	incrementalValidationPoolOnce.Do(func() {
		n := incrementalValidationWorkerCount()
		p := goroutinelabels.NewPool(
			goroutinelabels.DefaultBudget(),
			"incremental_validation",
			"incremental validation cache repopulation",
			n,
			incrementalValidationQueue,
		)
		p.Start(stdcontext.Background())
		incrementalValidationPoolInst = p
	})
	return incrementalValidationPoolInst
}

// incrementalValidationInFlight counts incremental validation jobs that were accepted by the pool
// for one project root and have not finished. A job may open storage under the root and schedule a
// background object ID cache build there, so it must be joined before the root is removed.
type incrementalValidationInFlight struct {
	mu   sync.Mutex
	cond *sync.Cond
	n    int
}

var incrementalValidationByRoot sync.Map // cleaned project root -> *incrementalValidationInFlight

func incrementalValidationRootKey(projectRoot string) string {
	return filepath.Clean(projectRoot)
}

func incrementalValidationStateFor(projectRoot string) *incrementalValidationInFlight {
	key := incrementalValidationRootKey(projectRoot)
	if v, ok := incrementalValidationByRoot.Load(key); ok {
		return v.(*incrementalValidationInFlight)
	}
	s := &incrementalValidationInFlight{}
	s.cond = sync.NewCond(&s.mu)
	if v, loaded := incrementalValidationByRoot.LoadOrStore(key, s); loaded {
		return v.(*incrementalValidationInFlight)
	}
	return s
}

func (s *incrementalValidationInFlight) add(delta int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n += delta
	if s.n <= 0 {
		s.n = 0
		s.cond.Broadcast()
	}
}

// WaitIncrementalValidationForProject blocks until every incremental validation job accepted for
// projectRoot by [EnqueueValidationForObject] has finished, or ctx is done.
func WaitIncrementalValidationForProject(ctx stdcontext.Context, projectRoot string) error {
	if projectRoot == emptyValue {
		return nil
	}
	v, ok := incrementalValidationByRoot.Load(incrementalValidationRootKey(projectRoot))
	if !ok {
		return nil
	}
	s := v.(*incrementalValidationInFlight)
	return concurrency.WaitCondContext(ctx, s.cond, &s.mu, func() bool { return s.n == 0 })
}
