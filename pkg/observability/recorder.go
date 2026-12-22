package observability

import (
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	emptyValue = ""
	// DefaultMaxRecords is the default ring-buffer capacity for InMemoryRecorder
	// to guarantee bounded memory usage in long-running daemons and servers.
	DefaultMaxRecords = 4096
)

// Recorder is a factory-based metrics recorder that handles its own registration
// and enabled/disabled state. This provides a flexible, decoupled metrics API.
type Recorder interface {
	// IsEnabled returns whether metrics collection is enabled for this recorder
	IsEnabled() bool

	// Record records a metric operation with flexible fields
	// The builder pattern enforces conventions and validates required fields
	Record(operation string, builder Builder) error
}

// Builder provides a fluent builder pattern for constructing metrics
// Enforces conventions and validates required fields, failing fast on errors
type Builder interface {
	// WithField adds a key-value field to the metric
	// Field names should follow snake_case convention
	WithField(key string, value any) Builder

	// WithDuration sets the operation duration
	WithDuration(duration time.Duration) Builder

	// WithError sets the error (nil for success)
	WithError(err error) Builder

	// WithTags adds tags for categorization (e.g., ["infrastructure", "config", "copy"])
	WithTags(tags ...string) Builder

	// Build validates and returns the metric data
	// Fails fast if required fields are missing or invalid
	Build() (Data, error)
}

// Data represents the structured metric data
type Data struct {
	// Operation is the operation type (e.g., "bootstrap_config_copy", "profile_creation")
	Operation string

	// Duration is the operation duration
	Duration time.Duration

	// Success indicates whether the operation succeeded (err == nil)
	Success bool

	// Error is the error message if operation failed (empty if success)
	Error string

	// Tags are categorization tags (e.g., ["infrastructure", "config"])
	Tags []string

	// Fields are additional context fields (e.g., {"filename": "id_prefixes_config.yaml", "is_update": true})
	Fields map[string]any

	// Timestamp is when the metric was recorded
	Timestamp time.Time
}

// defaultBuilder is the default implementation of Builder
type defaultBuilder struct {
	operation string
	duration  time.Duration
	err       error
	tags      []string
	fields    map[string]any
}

// NewBuilder creates a new metric builder for the given operation
// Operation names should follow snake_case convention (e.g., "bootstrap_config_copy")
func NewBuilder(operation string) Builder {
	return &defaultBuilder{
		operation: operation,
		fields:    make(map[string]any),
		tags:      []string{}, // No default tags - caller should specify
	}
}

func (b *defaultBuilder) WithField(key string, value any) Builder {
	if b.fields == nil {
		b.fields = make(map[string]any)
	}
	b.fields[key] = value
	return b
}

func (b *defaultBuilder) WithDuration(duration time.Duration) Builder {
	b.duration = duration
	return b
}

func (b *defaultBuilder) WithError(err error) Builder {
	b.err = err
	return b
}

func (b *defaultBuilder) WithTags(tags ...string) Builder {
	b.tags = append(b.tags, tags...)
	return b
}

func (b *defaultBuilder) Build() (Data, error) {
	// Validate required fields
	if b.operation == emptyValue {
		return Data{}, errfmt.Errorf("metric operation is required")
	}

	// Clone tags and fields so subsequent builder mutations cannot alter built Data snapshots.
	tagsCopy := make([]string, len(b.tags))
	copy(tagsCopy, b.tags)
	fieldsCopy := make(map[string]any, len(b.fields))
	for k, v := range b.fields {
		fieldsCopy[k] = v
	}

	// Build metric data
	data := Data{
		Operation: b.operation,
		Duration:  b.duration,
		Success:   b.err == nil,
		Timestamp: time.Now(),
		Tags:      tagsCopy,
		Fields:    fieldsCopy,
	}

	if b.err != nil {
		data.Error = b.err.Error()
	}

	return data, nil
}

// noOpRecorder is a no-op implementation that always returns disabled
type noOpRecorder struct{}

func (n *noOpRecorder) IsEnabled() bool {
	return false
}

func (n *noOpRecorder) Record(operation string, builder Builder) error {
	return nil // No-op
}

// GetNoOpRecorder returns a no-op metric recorder
func GetNoOpRecorder() Recorder {
	return &noOpRecorder{}
}

// InMemoryRecorder records metrics in memory for inspection, testing, and telemetry pipelines.
// When maxRecords > 0, it operates as a bounded ring buffer that evicts the oldest record
// once capacity is reached so memory usage remains strictly O(maxRecords).
type InMemoryRecorder struct {
	mu           sync.RWMutex
	records      []Data
	enabled      bool
	maxRecords   int
	head         int
	droppedCount int64
}

// NewInMemoryRecorder creates a thread-safe in-memory metric recorder bounded to DefaultMaxRecords.
func NewInMemoryRecorder(enabled bool) *InMemoryRecorder {
	return NewBoundedInMemoryRecorder(enabled, DefaultMaxRecords)
}

// NewBoundedInMemoryRecorder creates a thread-safe in-memory metric recorder with an explicit
// ring-buffer capacity. Non-positive maxRecords defaults to DefaultMaxRecords.
func NewBoundedInMemoryRecorder(enabled bool, maxRecords int) *InMemoryRecorder {
	if maxRecords <= 0 {
		maxRecords = DefaultMaxRecords
	}
	return &InMemoryRecorder{
		records:    make([]Data, 0),
		enabled:    enabled,
		maxRecords: maxRecords,
	}
}

func (r *InMemoryRecorder) IsEnabled() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.enabled
}

func (r *InMemoryRecorder) SetEnabled(enabled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = enabled
}

// MaxRecords returns the configured ring-buffer capacity (0 if unbounded).
func (r *InMemoryRecorder) MaxRecords() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.maxRecords
}

// DroppedCount returns the number of oldest records evicted due to ring-buffer capacity limits.
func (r *InMemoryRecorder) DroppedCount() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.droppedCount
}

func (r *InMemoryRecorder) Record(operation string, builder Builder) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		return nil
	}
	if builder == nil {
		return errfmt.Errorf("metric builder is required")
	}
	data, err := builder.Build()
	if err != nil {
		return err
	}
	if data.Operation == "" && operation != "" {
		data.Operation = operation
	}
	if r.maxRecords > 0 && len(r.records) >= r.maxRecords {
		r.records[r.head] = data
		r.head = (r.head + 1) % r.maxRecords
		r.droppedCount++
		return nil
	}
	r.records = append(r.records, data)
	return nil
}

func cloneData(src Data) Data {
	dst := src
	if src.Tags != nil {
		dst.Tags = make([]string, len(src.Tags))
		copy(dst.Tags, src.Tags)
	}
	if src.Fields != nil {
		dst.Fields = make(map[string]any, len(src.Fields))
		for k, v := range src.Fields {
			dst.Fields[k] = v
		}
	}
	return dst
}

func (r *InMemoryRecorder) Records() []Data {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := len(r.records)
	out := make([]Data, n)
	if n == 0 {
		return out
	}
	if r.head == 0 {
		for i := 0; i < n; i++ {
			out[i] = cloneData(r.records[i])
		}
		return out
	}
	idx := 0
	for i := r.head; i < n; i++ {
		out[idx] = cloneData(r.records[i])
		idx++
	}
	for i := 0; i < r.head; i++ {
		out[idx] = cloneData(r.records[i])
		idx++
	}
	return out
}

func (r *InMemoryRecorder) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.records)
	r.records = r.records[:0]
	r.head = 0
	r.droppedCount = 0
}

// Factory creates and registers metric recorders
// This allows the metrics system to be self-registering and decoupled
type Factory interface {
	// CreateRecorder creates a metric recorder for the given component
	// The recorder handles its own enabled/disabled state
	CreateRecorder(component string) Recorder

	// RegisterRecorder registers a custom recorder for a component
	RegisterRecorder(component string, recorder Recorder)

	// GetRecorder retrieves a recorder for a component (returns no-op if not found)
	GetRecorder(component string) Recorder
}

// defaultFactory is the default implementation
type defaultFactory struct {
	mu        sync.RWMutex
	recorders map[string]Recorder
	enabled   bool
}

// NewFactory creates a new metric recorder factory
// enabled determines the default state for new recorders
func NewFactory(enabled bool) Factory {
	return &defaultFactory{
		recorders: make(map[string]Recorder),
		enabled:   enabled,
	}
}

func (f *defaultFactory) CreateRecorder(component string) Recorder {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.enabled {
		return GetNoOpRecorder()
	}
	if rec, ok := f.recorders[component]; ok {
		return rec
	}
	rec := NewInMemoryRecorder(true)
	f.recorders[component] = rec
	return rec
}

func withRecorderMapLock(mu *sync.RWMutex, recorders *map[string]Recorder, fn func()) {
	mu.Lock()
	defer mu.Unlock()
	if *recorders == nil {
		*recorders = make(map[string]Recorder)
	}
	fn()
}

func (f *defaultFactory) RegisterRecorder(component string, recorder Recorder) {
	withRecorderMapLock(&f.mu, &f.recorders, func() {
		f.recorders[component] = recorder
	})
}

func (f *defaultFactory) GetRecorder(component string) Recorder {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if recorder, ok := f.recorders[component]; ok {
		return recorder
	}
	return GetNoOpRecorder()
}
