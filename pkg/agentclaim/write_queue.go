package agentclaim

import (
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type checkinWriteRequest struct {
	projectRoot string
	timer       *CheckinTimer
}

type CheckinWriteQueue struct {
	mu         sync.Mutex
	items      map[string]checkinWriteRequest
	flushing   map[string]checkinWriteRequest
	tombstones map[string]struct{}
	shutdownCh chan chan struct{}
	doneCh     chan struct{}
}

var (
	globalQueue *CheckinWriteQueue
	queueOnce   sync.Once
)

func GetGlobalCheckinWriteQueue() *CheckinWriteQueue {
	queueOnce.Do(func() {
		globalQueue = &CheckinWriteQueue{
			items:      make(map[string]checkinWriteRequest),
			flushing:   make(map[string]checkinWriteRequest),
			tombstones: make(map[string]struct{}),
			shutdownCh: make(chan chan struct{}),
			doneCh:     make(chan struct{}),
		}
		goroutinelabels.NewGoroutine("checkin_write_queue", "batch agent checkin disk writes").StartSimple(globalQueue.worker)
	})
	return globalQueue
}

func (q *CheckinWriteQueue) Get(path string) (*CheckinTimer, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.tombstones != nil {
		if _, ok := q.tombstones[path]; ok {
			return nil, false
		}
	}
	if req, ok := q.items[path]; ok {
		cp := *req.timer
		return &cp, true
	}
	if req, ok := q.flushing[path]; ok {
		cp := *req.timer
		return &cp, true
	}
	return nil, false
}

func (q *CheckinWriteQueue) Enqueue(projectRoot string, timer *CheckinTimer) {
	q.mu.Lock()
	defer q.mu.Unlock()
	path := CheckinTimerPath(projectRoot, timer.TaskID)
	if q.tombstones != nil {
		delete(q.tombstones, path)
	}
	q.items[path] = checkinWriteRequest{projectRoot: projectRoot, timer: timer}
}

func (q *CheckinWriteQueue) Tombstone(path string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.items, path)
	delete(q.flushing, path)
	if q.tombstones == nil {
		q.tombstones = make(map[string]struct{})
	}
	q.tombstones[path] = struct{}{}
}

func (q *CheckinWriteQueue) IsTombstoned(path string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.tombstones == nil {
		return false
	}
	_, ok := q.tombstones[path]
	return ok
}

func (q *CheckinWriteQueue) FlushWait() {
	done := make(chan struct{})
	q.shutdownCh <- done
	<-done
}

func (q *CheckinWriteQueue) worker() {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	defer close(q.doneCh)

	for {
		select {
		case <-ticker.C:
			q.flush()
		case waitCh := <-q.shutdownCh:
			q.flush()
			if waitCh != nil {
				close(waitCh)
			} else {
				return
			}
		}
	}
}

func (q *CheckinWriteQueue) dropIfTombstoned(path string) bool {
	if q.tombstones == nil {
		return false
	}
	if _, ok := q.tombstones[path]; !ok {
		return false
	}
	delete(q.flushing, path)
	return true
}

func removeTombstonedTimer(path string) {
	if err := fileutil.Remove(path); err != nil && !fileutil.IsNotExist(err) {
		logging.LogSwallowedError(err)
	}
}

func (q *CheckinWriteQueue) flush() {
	q.mu.Lock()
	if len(q.items) == 0 {
		q.mu.Unlock()
		return
	}
	if q.flushing == nil {
		q.flushing = make(map[string]checkinWriteRequest)
	}
	for k, v := range q.items {
		q.flushing[k] = v
	}
	q.items = make(map[string]checkinWriteRequest)
	writes := make([]checkinWriteRequest, 0, len(q.flushing))
	for _, req := range q.flushing {
		writes = append(writes, req)
	}
	q.mu.Unlock()

	for _, req := range writes {
		path := CheckinTimerPath(req.projectRoot, req.timer.TaskID)
		q.mu.Lock()
		if _, ok := q.flushing[path]; !ok {
			q.mu.Unlock()
			continue
		}
		if q.dropIfTombstoned(path) {
			q.mu.Unlock()
			removeTombstonedTimer(path)
			continue
		}
		q.mu.Unlock()

		if err := q.writeDirect(req.projectRoot, req.timer); err != nil {
			logging.LogSwallowedError(err)
		}
		q.mu.Lock()
		if q.dropIfTombstoned(path) {
			q.mu.Unlock()
			removeTombstonedTimer(path)
			continue
		}
		delete(q.flushing, path)
		q.mu.Unlock()
	}
}

func (q *CheckinWriteQueue) writeDirect(projectRoot string, timer *CheckinTimer) error {
	path := CheckinTimerPath(projectRoot, timer.TaskID)
	if q.IsTombstoned(path) {
		return nil
	}
	return writeTimerJSON(path, timer)
}

func (q *CheckinWriteQueue) Stop() {
	q.shutdownCh <- nil
	<-q.doneCh
}
