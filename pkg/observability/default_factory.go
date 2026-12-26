package observability

import (
	"os"
	"strings"
	"sync"
)

const (
	observabilityEnabledEnvVar = "ZQK_OBSERVABILITY_ENABLED"
	defaultComponentName       = "default"
)

type toggleableRecorder interface {
	SetEnabled(enabled bool)
}

type snapshotableRecorder interface {
	Records() []Data
}

// managedDefaultFactory backs the process-wide default telemetry registry.
// Every component recorder it creates is a bounded InMemoryRecorder whose
// enabled state tracks runtime EnableDefaultTelemetry toggles dynamically.
type managedDefaultFactory struct {
	mu         sync.RWMutex
	recorders  map[string]Recorder
	enabled    bool
	maxRecords int
}

func defaultTelemetryEnabledFromEnv() bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv(observabilityEnabledEnvVar)))
	return raw == "1" || raw == "true"
}

func newManagedDefaultFactory() *managedDefaultFactory {
	return &managedDefaultFactory{
		recorders:  make(map[string]Recorder),
		enabled:    defaultTelemetryEnabledFromEnv(),
		maxRecords: DefaultMaxRecords,
	}
}

var (
	processFactoryMu sync.RWMutex
	processFactory   = newManagedDefaultFactory()
)

func getProcessFactory() *managedDefaultFactory {
	processFactoryMu.RLock()
	f := processFactory
	processFactoryMu.RUnlock()
	return f
}

func normalizeComponentName(component string) string {
	trimmed := strings.TrimSpace(component)
	if trimmed == "" {
		return defaultComponentName
	}
	return trimmed
}

func (f *managedDefaultFactory) CreateRecorder(component string) Recorder {
	return f.getOrCreateRecorder(component)
}

func (f *managedDefaultFactory) withWriteLock(fn func()) {
	withRecorderMapLock(&f.mu, &f.recorders, fn)
}

func (f *managedDefaultFactory) RegisterRecorder(component string, recorder Recorder) {
	name := normalizeComponentName(component)
	f.withWriteLock(func() {
		if recorder == nil {
			delete(f.recorders, name)
			return
		}
		f.recorders[name] = recorder
	})
}

func (f *managedDefaultFactory) GetRecorder(component string) Recorder {
	name := normalizeComponentName(component)
	f.mu.RLock()
	rec, ok := f.recorders[name]
	f.mu.RUnlock()
	if ok && rec != nil {
		return rec
	}
	return GetNoOpRecorder()
}

func (f *managedDefaultFactory) getOrCreateRecorder(component string) Recorder {
	name := normalizeComponentName(component)
	f.mu.RLock()
	if rec, ok := f.recorders[name]; ok && rec != nil {
		f.mu.RUnlock()
		return rec
	}
	f.mu.RUnlock()

	var result Recorder
	f.withWriteLock(func() {
		if rec, ok := f.recorders[name]; ok && rec != nil {
			result = rec
			return
		}
		rec := NewBoundedInMemoryRecorder(f.enabled, f.maxRecords)
		f.recorders[name] = rec
		result = rec
	})
	return result
}

func (f *managedDefaultFactory) setEnabled(enabled bool) {
	f.mu.Lock()
	f.enabled = enabled
	targets := make([]toggleableRecorder, 0, len(f.recorders))
	for _, rec := range f.recorders {
		if t, ok := rec.(toggleableRecorder); ok {
			targets = append(targets, t)
		}
	}
	f.mu.Unlock()

	for _, t := range targets {
		t.SetEnabled(enabled)
	}
}

func (f *managedDefaultFactory) isEnabled() bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.enabled
}

func (f *managedDefaultFactory) snapshotAll() map[string][]Data {
	f.mu.RLock()
	sources := make(map[string]snapshotableRecorder, len(f.recorders))
	for name, rec := range f.recorders {
		if sr, ok := rec.(snapshotableRecorder); ok {
			sources[name] = sr
		}
	}
	f.mu.RUnlock()

	out := make(map[string][]Data, len(sources))
	for name, sr := range sources {
		recs := sr.Records()
		if len(recs) > 0 {
			out[name] = recs
		}
	}
	return out
}

// DefaultFactory returns the process-wide default metric recorder factory.
func DefaultFactory() Factory {
	return getProcessFactory()
}

// EnableDefaultTelemetry toggles telemetry retention across the process-wide
// default factory and all component recorders previously created by it.
func EnableDefaultTelemetry(enabled bool) {
	getProcessFactory().setEnabled(enabled)
}

// IsDefaultTelemetryEnabled reports whether the process-wide default telemetry
// registry is currently enabled.
func IsDefaultTelemetryEnabled() bool {
	return getProcessFactory().isEnabled()
}

// GetDefaultRecorder returns the bounded process-wide recorder for component,
// lazily registering it on first access. Its IsEnabled() state dynamically tracks
// EnableDefaultTelemetry without leaking memory.
func GetDefaultRecorder(component string) Recorder {
	return getProcessFactory().getOrCreateRecorder(component)
}

// SnapshotAll returns defensive copies of all recorded telemetry grouped by component.
func SnapshotAll() map[string][]Data {
	return getProcessFactory().snapshotAll()
}

// ResetDefaultFactoryForTest replaces the process-wide default factory with a
// fresh instance initialized from the current environment for hermetic tests.
func ResetDefaultFactoryForTest() {
	processFactoryMu.Lock()
	processFactory = newManagedDefaultFactory()
	processFactoryMu.Unlock()
}
