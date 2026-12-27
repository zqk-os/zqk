package scheduler

import (
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
)

const (
	minWaitHistoryProbeInterval = 250 * time.Millisecond
	waitScopeSource             = "source"
	waitSourceSchedulerHistory  = "scheduler_history"
)

// waitHistoryProbe resolves `scheduler wait` from the scheduler activity history (the source
// `scheduler history` reads). Jobs without callbacks never append the scheduler_callback WAL
// event, so the WAL alone cannot observe their completion.
type waitHistoryProbe struct {
	projectRoot string
	jobID       string
	waitStart   time.Time
	// pendingAtStart is true when a trigger for the job was still queued as the wait began;
	// only a run finishing after the wait started can then be the awaited one.
	pendingAtStart bool
}

func newWaitHistoryProbe(projectRoot, jobID string, waitStart time.Time) *waitHistoryProbe {
	pending, err := jobTriggerPending(projectRoot, jobID)
	logging.LogSwallowedError(err)
	return &waitHistoryProbe{
		projectRoot:    projectRoot,
		jobID:          jobID,
		waitStart:      waitStart,
		pendingAtStart: pending,
	}
}

func jobTriggerPending(projectRoot, jobID string) (bool, error) {
	requests, err := schedulerpkg.NewJobTriggerQueue(projectRoot).PeekTriggerRequests()
	if err != nil {
		return false, err
	}
	for _, r := range requests {
		if r.JobID == jobID {
			return true, nil
		}
	}
	return false, nil
}

func (p *waitHistoryProbe) probe() (*lifecycle.LifecycleEvent, bool) {
	entry, ok, err := schedulerpkg.ReadActivityCacheEntry(p.projectRoot, p.jobID)
	if err != nil {
		logging.LogSwallowedError(err)
		return nil, false
	}
	if !ok {
		return nil, false
	}
	since := entry.LastRequested
	if p.pendingAtStart {
		since = p.waitStart
	}
	return historyCompletionEvent(p.jobID, entry, since)
}

// historyCompletionEvent returns the job's latest finished run when it is not superseded by a
// run in flight and finished at or after since (the last trigger, or zero for an idle job).
func historyCompletionEvent(jobID string, entry *schedulerpkg.ActivityCacheEntry, since time.Time) (*lifecycle.LifecycleEvent, bool) {
	finished, status := entry.LastTerminal()
	if finished.IsZero() || entry.LastStarted.After(finished) || finished.Before(since) {
		return nil, false
	}
	scope := map[string]string{waitScopeSource: waitSourceSchedulerHistory}
	if entry.LastDefinitionRevision != emptyValue {
		scope[schedulerpkg.KeyDefinitionRevision] = entry.LastDefinitionRevision
	}
	return &lifecycle.LifecycleEvent{
		Ts:        finished,
		EventType: lifecycle.EventTypeSchedulerCallback,
		Kind:      objects.KindSchedulerJob,
		ID:        jobID,
		ToStatus:  status,
		Scope:     scope,
	}, true
}

func waitHistoryProbeInterval(pollInterval time.Duration) time.Duration {
	if pollInterval < minWaitHistoryProbeInterval {
		return minWaitHistoryProbeInterval
	}
	return pollInterval
}
