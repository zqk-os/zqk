package lifecycle

import (
	"bufio"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const initLifecycleWALScannerBufBytes = 64 * 1024

// WALObjectState captures the latest journaled lifecycle state for an object
// observed in .zqk/wal/lifecycle_events.wal.
type WALObjectState struct {
	Kind      string
	ID        string
	Status    string
	Seq       int64
	Timestamp time.Time
}

type walStatusSnapshot struct {
	modTimeUnixNano int64
	size            int64
	states          map[string]WALObjectState
}

var (
	walStatusCacheMu sync.RWMutex
	walStatusCache   = make(map[string]*walStatusSnapshot)
)

func walObjectKey(kind, id string) string {
	return strings.ToLower(strings.TrimSpace(kind)) + "\x00" + strings.TrimSpace(id)
}

// InvalidateWALStatusCache clears the cached lifecycle WAL snapshot for projectRoot
// (or all roots when projectRoot is empty).
func InvalidateWALStatusCache(projectRoot string) {
	walStatusCacheMu.Lock()
	defer walStatusCacheMu.Unlock()
	if projectRoot == emptyValue {
		walStatusCache = make(map[string]*walStatusSnapshot)
		return
	}
	delete(walStatusCache, filepath.Clean(projectRoot))
}

// LookupLatestWALStatus returns the latest journaled status_transition.to_status
// recorded for (kind, id) in <projectRoot>/.zqk/wal/lifecycle_events.wal.
//
// Returns ("", false, nil) when the WAL does not exist or has no status_transition
// record for the object. Results are cached per (projectRoot, mtime, size) so
// full-workspace checks scan the WAL at most once per run.
func LookupLatestWALStatus(projectRoot, kind, id string) (string, bool, error) {
	st, found, err := LookupLatestWALState(projectRoot, kind, id)
	if err != nil || !found {
		return emptyValue, false, err
	}
	return st.Status, true, nil
}

// LookupLatestWALState returns the full latest journaled status_transition state
// (including status, sequence, and timestamp) recorded for (kind, id) in
// <projectRoot>/.zqk/wal/lifecycle_events.wal.
func LookupLatestWALState(projectRoot, kind, id string) (WALObjectState, bool, error) {
	if strings.TrimSpace(projectRoot) == emptyValue || strings.TrimSpace(kind) == emptyValue || strings.TrimSpace(id) == emptyValue {
		return WALObjectState{}, false, nil
	}

	snap, ok, err := loadWALStatusSnapshot(projectRoot)
	if err != nil || !ok || snap == nil {
		return WALObjectState{}, false, err
	}

	st, exists := snap.states[walObjectKey(kind, id)]
	if !exists || strings.TrimSpace(st.Status) == emptyValue {
		return WALObjectState{}, false, nil
	}
	return st, true, nil
}

func loadWALStatusSnapshot(projectRoot string) (*walStatusSnapshot, bool, error) {
	cleanRoot := filepath.Clean(projectRoot)
	walPath := filepath.Join(cleanRoot, paths.ProjectDataDir, paths.WalDir, lifecycleWALFileName)

	info, err := fileutil.Stat(walPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}

	modNano := info.ModTime().UnixNano()
	size := info.Size()

	walStatusCacheMu.RLock()
	cached := walStatusCache[cleanRoot]
	walStatusCacheMu.RUnlock()
	if cached != nil && cached.modTimeUnixNano == modNano && cached.size == size {
		return cached, true, nil
	}

	states, err := scanLifecycleWALStatuses(walPath)
	if err != nil {
		return nil, false, err
	}

	snap := &walStatusSnapshot{
		modTimeUnixNano: modNano,
		size:            size,
		states:          states,
	}

	walStatusCacheMu.Lock()
	walStatusCache[cleanRoot] = snap
	walStatusCacheMu.Unlock()

	return snap, true, nil
}

func scanLifecycleWALStatuses(walPath string) (map[string]WALObjectState, error) {
	f, err := fileutil.Open(walPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	states := make(map[string]WALObjectState)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, initLifecycleWALScannerBufBytes), maxLifecycleWALLineSize)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var ev LifecycleEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		if ev.EventType != EventTypeStatusTransition {
			continue
		}
		if strings.TrimSpace(ev.Kind) == emptyValue || strings.TrimSpace(ev.ID) == emptyValue || strings.TrimSpace(ev.ToStatus) == emptyValue {
			continue
		}
		key := walObjectKey(ev.Kind, ev.ID)
		if prev, exists := states[key]; !exists || ev.Seq >= prev.Seq {
			states[key] = WALObjectState{
				Kind:      ev.Kind,
				ID:        ev.ID,
				Status:    ev.ToStatus,
				Seq:       ev.Seq,
				Timestamp: ev.Ts,
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return states, nil
}
