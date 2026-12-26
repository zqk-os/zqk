// Package clusterstatus is the cluster status plane (API-gateway shaped) for
// permeating job/task phase/progress/error across roots and nodes.
// See docs/architecture/SCHEDULER_HOST_SERVICE_AND_CLUSTER_STATUS.md.
package clusterstatus

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	PhaseRunning   = "running"
	PhaseSucceeded = "succeeded"
	PhaseFailed    = "failed"
	PhaseDegraded  = "degraded"
	PhaseStale     = "stale"

	DefaultTTL = 2 * time.Minute
	logRelPath = "logs/cluster_status/events.jsonl"
)

// Event is a normalized status plane record.
type Event struct {
	NodeID    string    `json:"node_id"`
	RootID    string    `json:"root_id"`
	JobID     string    `json:"job_id,omitempty"`
	TaskID    string    `json:"task_id,omitempty"`
	Phase     string    `json:"phase"`
	Progress  float64   `json:"progress,omitempty"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Watch matches a dependent's depends_on interest.
type Watch struct {
	RootID string
	JobID  string
	TaskID string
	TTL    time.Duration
}

type watchKey struct {
	rootID string
	jobID  string
	taskID string
}

// Bus is a minimal local status gateway (file-backed emit + in-memory latest).
type Bus struct {
	mu     sync.RWMutex
	latest map[watchKey]Event
	path   string
	ttl    time.Duration
}

// NewBus creates a bus rooted at projectRoot (writes under .zqk/logs/cluster_status/).
func NewBus(projectRoot string, ttl time.Duration) *Bus {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Bus{
		latest: make(map[watchKey]Event),
		path:   filepath.Join(projectRoot, paths.ProjectDataDir, logRelPath),
		ttl:    ttl,
	}
}

func eventWatchKey(e Event) watchKey {
	return watchKey{rootID: e.RootID, jobID: e.JobID, taskID: e.TaskID}
}

// Emit appends an event and updates the latest map.
func (b *Bus) Emit(e Event) error {
	if b == nil {
		return errfmt.Errorf("cluster status bus is nil")
	}
	if strings.TrimSpace(b.path) == "" {
		return errfmt.Errorf("cluster status bus log path is empty")
	}
	if math.IsNaN(e.Progress) || math.IsInf(e.Progress, 0) {
		return errfmt.Errorf("cluster status progress must be finite")
	}
	if e.UpdatedAt.IsZero() {
		e.UpdatedAt = time.Now().UTC()
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return errfmt.Newf("marshal cluster status event").Wrap(err)
	}
	payload = append(payload, '\n')

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.latest == nil {
		b.latest = make(map[watchKey]Event)
	}
	b.latest[eventWatchKey(e)] = e

	if err := fileutil.MkdirAll(filepath.Dir(b.path), paths.DirPerm755); err != nil {
		return errfmt.Newf("cluster status log dir").Wrap(err)
	}
	f, err := fileutil.OpenFile(b.path, fileutil.O_APPEND|fileutil.O_CREATE|fileutil.O_WRONLY, paths.FilePerm600)
	if err != nil {
		return errfmt.Newf("open cluster status log").Wrap(err)
	}
	defer f.Close()
	if _, err := f.Write(payload); err != nil {
		return errfmt.Newf("write cluster status log").Wrap(err)
	}
	return nil
}

// Latest returns the freshest event for a watch, or stale/degraded if beyond TTL.
func (b *Bus) Latest(w Watch) (Event, string, error) {
	if b == nil {
		return Event{RootID: w.RootID, JobID: w.JobID, TaskID: w.TaskID, Phase: PhaseStale}, PhaseStale, nil
	}
	ttl := w.TTL
	if ttl <= 0 {
		ttl = b.ttl
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	key := watchKey{rootID: w.RootID, jobID: w.JobID, taskID: w.TaskID}
	b.mu.RLock()
	e, ok := b.latest[key]
	b.mu.RUnlock()
	if !ok {
		return Event{RootID: w.RootID, JobID: w.JobID, TaskID: w.TaskID, Phase: PhaseStale}, PhaseStale, nil
	}
	if time.Since(e.UpdatedAt) > ttl {
		e.Phase = PhaseStale
		return e, PhaseStale, nil
	}
	return e, e.Phase, nil
}

// DependentDecision is fail-closed guidance for orchestration.
type DependentDecision struct {
	AllowForward bool
	Reason       string
	Phase        string
}

// Decide returns whether a dependent may advance given a watch.
func (b *Bus) Decide(w Watch) DependentDecision {
	e, phase, err := b.Latest(w)
	if err != nil {
		logging.LogSwallowedError(err)
		return DependentDecision{AllowForward: false, Reason: "peer status error (fail closed)", Phase: phase}
	}
	switch phase {
	case PhaseSucceeded:
		return DependentDecision{AllowForward: true, Reason: "peer succeeded", Phase: phase}
	case PhaseRunning:
		return DependentDecision{AllowForward: false, Reason: "peer still running", Phase: phase}
	case PhaseFailed:
		return DependentDecision{AllowForward: false, Reason: "peer failed: " + e.Error, Phase: phase}
	case PhaseStale, PhaseDegraded:
		return DependentDecision{AllowForward: false, Reason: "peer status " + phase + " (fail closed)", Phase: phase}
	default:
		return DependentDecision{AllowForward: false, Reason: "unknown peer phase", Phase: phase}
	}
}
