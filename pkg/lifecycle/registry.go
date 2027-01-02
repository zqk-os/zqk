// Package lifecycle: process-level registry for lifecycle event WAL per project root.
// Enables the lifecycle hook (in root) to append events without holding storage.

package lifecycle

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

func canonicalLifecycleRootKey(projectRoot string) string {
	trimmed := strings.TrimSpace(projectRoot)
	if trimmed == emptyValue {
		return emptyValue
	}
	return filepath.Clean(trimmed)
}

var (
	walCache   = make(map[string]*LifecycleEventWAL)
	walCacheMu sync.RWMutex
)

// GetOrCreateLifecycleWAL returns the lifecycle event WAL for projectRoot, creating it if needed.
// Caller must not hold locks that could block WAL append. Close is not required for process lifetime;
// the process typically exits after CLI/scheduler run.
func GetOrCreateLifecycleWAL(projectRoot string) (*LifecycleEventWAL, error) {
	key := canonicalLifecycleRootKey(projectRoot)
	if key == emptyValue {
		return nil, errfmt.Errorf("lifecycle WAL requires non-empty project root")
	}
	walCacheMu.RLock()
	w := walCache[key]
	walCacheMu.RUnlock()
	if w != nil {
		return w, nil
	}
	walCacheMu.Lock()
	defer walCacheMu.Unlock()
	if w := walCache[key]; w != nil {
		return w, nil
	}
	w, err := NewLifecycleEventWAL(key)
	if err != nil {
		return nil, err
	}
	walCache[key] = w
	return w, nil
}

// CloseLifecycleWAL closes and removes the cached lifecycle event WAL for projectRoot.
func CloseLifecycleWAL(projectRoot string) error {
	key := canonicalLifecycleRootKey(projectRoot)
	if key == emptyValue {
		return nil
	}
	walCacheMu.Lock()
	w := walCache[key]
	delete(walCache, key)
	walCacheMu.Unlock()
	if w != nil {
		return w.Close()
	}
	return nil
}

// ResetLifecycleWALCache closes all cached WALs and clears the map.
func ResetLifecycleWALCache() error {
	walCacheMu.Lock()
	cached := walCache
	walCache = make(map[string]*LifecycleEventWAL)
	walCacheMu.Unlock()

	var firstErr error
	for _, w := range cached {
		if w != nil {
			if err := w.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func appendLifecycleEvent(projectRoot string, ev *LifecycleEvent) {
	if projectRoot == emptyValue {
		return
	}
	wal, err := GetOrCreateLifecycleWAL(projectRoot)
	if err != nil {
		return
	}
	if appendErr := wal.Append(ev); appendErr != nil {
		logging.LogSwallowedError(appendErr)
	}
	if syncErr := wal.Sync(); syncErr != nil {
		logging.LogSwallowedError(syncErr)
	}
}

// AppendStatusTransition appends a status_transition event to the lifecycle WAL for projectRoot.
// No-op if projectRoot is empty or WAL cannot be created (e.g. one-shot CLI without .zqk).
func AppendStatusTransition(projectRoot, kind, id, fromStatus, toStatus string) {
	appendLifecycleEvent(projectRoot, &LifecycleEvent{
		EventType:  EventTypeStatusTransition,
		Kind:       kind,
		ID:         id,
		FromStatus: fromStatus,
		ToStatus:   toStatus,
	})
}

// EnsureStatusTransitionInWAL appends a status_transition event if the lifecycle WAL
// does not already record toStatus as the latest status for (kind, id).
// Storage's lifecycle hook normally journals transitions when cmd/zqk/app is bootstrapped;
// this fallback guarantees WAL parity for auto-completion and shockwave paths even when
// invoked without that hook.
func EnsureStatusTransitionInWAL(projectRoot, kind, id, fromStatus, toStatus string) {
	if strings.TrimSpace(projectRoot) == emptyValue ||
		strings.TrimSpace(kind) == emptyValue ||
		strings.TrimSpace(id) == emptyValue ||
		strings.TrimSpace(toStatus) == emptyValue ||
		strings.EqualFold(strings.TrimSpace(fromStatus), strings.TrimSpace(toStatus)) {
		return
	}
	InvalidateWALStatusCache(projectRoot)
	if st, found, err := LookupLatestWALState(projectRoot, kind, id); err == nil && found && strings.EqualFold(st.Status, toStatus) {
		return
	}
	AppendStatusTransition(projectRoot, kind, id, fromStatus, toStatus)
}

// AppendReferenceLinked appends a reference_linked event to the lifecycle WAL for projectRoot.
func AppendReferenceLinked(projectRoot, sourceKind, sourceID, targetKind, targetID, fieldName string) {
	appendLifecycleEvent(projectRoot, &LifecycleEvent{
		EventType:  EventTypeReferenceLinked,
		Kind:       sourceKind,
		ID:         sourceID,
		TargetKind: targetKind,
		TargetID:   targetID,
		FieldName:  fieldName,
	})
}
