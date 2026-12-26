package storage

func (e *OperationExecutor) stopAcceptingWork() {
	// Stop new worker registration under the same lock that wakeWorkerIfNeeded
	// uses to register workers, so WaitGroup.Add cannot race the drain's Wait.
	e.workerMu.Lock()
	e.stopping.Store(true)
	e.cancel()
	e.workerMu.Unlock()
}
