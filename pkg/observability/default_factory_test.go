package observability

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestBoundedInMemoryRecorder_RingEvictionAndSnapshotIsolation(t *testing.T) {
	t.Parallel()

	// Positive floor invariant: non-positive maxRecords clamps to DefaultMaxRecords.
	clampedZero := NewBoundedInMemoryRecorder(true, 0)
	if got := clampedZero.MaxRecords(); got != DefaultMaxRecords {
		t.Fatalf("expected MaxRecords()=%d for maxRecords=0, got %d", DefaultMaxRecords, got)
	}
	clampedNeg := NewBoundedInMemoryRecorder(true, -7)
	if got := clampedNeg.MaxRecords(); got != DefaultMaxRecords {
		t.Fatalf("expected MaxRecords()=%d for negative maxRecords, got %d", DefaultMaxRecords, got)
	}
	defaultRec := NewInMemoryRecorder(true)
	if got := defaultRec.MaxRecords(); got != DefaultMaxRecords {
		t.Fatalf("expected NewInMemoryRecorder MaxRecords()=%d, got %d", DefaultMaxRecords, got)
	}

	// Ring capacity eviction: recording 7 entries into a capacity-3 recorder retains
	// only the 3 newest entries in chronological order and counts 4 drops.
	rec := NewBoundedInMemoryRecorder(true, 3)
	if got := rec.MaxRecords(); got != 3 {
		t.Fatalf("expected MaxRecords()=3, got %d", got)
	}

	for i := 1; i <= 7; i++ {
		op := fmt.Sprintf("op_%d", i)
		err := rec.Record(op, NewBuilder(op).WithField("seq", i).WithTags("ring"))
		if err != nil {
			t.Fatalf("Record(%s) failed: %v", op, err)
		}
	}

	if got := rec.DroppedCount(); got != 4 {
		t.Fatalf("expected DroppedCount()=4, got %d", got)
	}

	got := rec.Records()
	if len(got) != 3 {
		t.Fatalf("expected 3 retained records, got %d", len(got))
	}
	wantOps := []string{"op_5", "op_6", "op_7"}
	for idx, wantOp := range wantOps {
		if got[idx].Operation != wantOp {
			t.Errorf("record[%d] operation = %q, want %q", idx, got[idx].Operation, wantOp)
		}
		if got[idx].Fields["seq"] != idx+5 {
			t.Errorf("record[%d] seq = %v, want %d", idx, got[idx].Fields["seq"], idx+5)
		}
	}

	// Mutating returned snapshot must not mutate internal ring buffer.
	got[0].Fields["seq"] = 999
	got[0].Tags[0] = "corrupted"
	again := rec.Records()
	if again[0].Fields["seq"] != 5 {
		t.Fatalf("snapshot mutation leaked into ring buffer: got %v, want 5", again[0].Fields["seq"])
	}
	if again[0].Tags[0] != "ring" {
		t.Fatalf("snapshot tag mutation leaked into ring buffer: got %q, want ring", again[0].Tags[0])
	}

	// Clear resets buffer and dropped count.
	rec.Clear()
	if len(rec.Records()) != 0 {
		t.Fatalf("expected 0 records after Clear(), got %d", len(rec.Records()))
	}
	if rec.DroppedCount() != 0 {
		t.Fatalf("expected DroppedCount()=0 after Clear(), got %d", rec.DroppedCount())
	}
}

func TestDefaultFactory_DisabledByDefaultAndDynamicToggle(t *testing.T) {
	t.Cleanup(ResetDefaultFactoryForTest)
	ResetDefaultFactoryForTest()

	// Static floor invariant: default telemetry is disabled in unit tests unless enabled.
	if IsDefaultTelemetryEnabled() {
		t.Fatal("expected default telemetry to be disabled by default")
	}

	rec := GetDefaultRecorder("scheduler")
	if rec == nil {
		t.Fatal("GetDefaultRecorder returned nil")
	}
	if rec.IsEnabled() {
		t.Fatal("expected default recorder to be disabled while default telemetry is disabled")
	}

	// Disabled zero-retention invariant: recording while disabled stores nothing.
	if err := rec.Record("ignored_op", NewBuilder("ignored_op").WithField("k", "v")); err != nil {
		t.Fatalf("unexpected error recording while disabled: %v", err)
	}
	if snap := SnapshotAll(); len(snap) != 0 {
		t.Fatalf("expected 0 retained telemetry components while disabled, got %d", len(snap))
	}

	// Dynamic toggle enables previously fetched component recorders immediately.
	EnableDefaultTelemetry(true)
	if !IsDefaultTelemetryEnabled() {
		t.Fatal("expected IsDefaultTelemetryEnabled() == true after EnableDefaultTelemetry(true)")
	}
	if !rec.IsEnabled() {
		t.Fatal("expected existing component recorder to become enabled dynamically")
	}

	// Negative boundary: nil builder fails closed when enabled.
	if err := rec.Record("nil_builder_op", nil); err == nil {
		t.Fatal("expected nil builder to fail closed with an error when enabled")
	}

	if err := rec.Record("active_op", NewBuilder("active_op").WithDuration(5*time.Millisecond).WithField("ok", true)); err != nil {
		t.Fatalf("unexpected error recording active_op: %v", err)
	}

	snap := SnapshotAll()
	recs := snap["scheduler"]
	if len(recs) != 1 || recs[0].Operation != "active_op" {
		t.Fatalf("expected 1 active_op record for scheduler, got %+v", recs)
	}

	// Defensive snapshot isolation: mutating SnapshotAll output does not alter stored data.
	recs[0].Fields["ok"] = false
	snapAgain := SnapshotAll()
	if snapAgain["scheduler"][0].Fields["ok"] != true {
		t.Fatalf("SnapshotAll mutation leaked into registry")
	}

	// Disabling stops further retention without losing existing records.
	EnableDefaultTelemetry(false)
	if rec.IsEnabled() {
		t.Fatal("expected recorder to reflect disabled toggle")
	}
	if err := rec.Record("after_disable", NewBuilder("after_disable")); err != nil {
		t.Fatalf("unexpected error recording after disable: %v", err)
	}
	if got := len(SnapshotAll()["scheduler"]); got != 1 {
		t.Fatalf("expected 1 record retained after disable, got %d", got)
	}
}

func TestDefaultFactory_EnvVarInitialization(t *testing.T) {
	t.Cleanup(ResetDefaultFactoryForTest)

	for _, envVal := range []string{"1", "true", "TRUE"} {
		t.Run("env_"+envVal, func(t *testing.T) {
			t.Setenv(observabilityEnabledEnvVar, envVal)
			ResetDefaultFactoryForTest()
			if !IsDefaultTelemetryEnabled() {
				t.Fatalf("expected default telemetry enabled for %s=%q", observabilityEnabledEnvVar, envVal)
			}
			rec := DefaultFactory().CreateRecorder("env_component")
			if !rec.IsEnabled() {
				t.Fatalf("expected recorder enabled for %s=%q", observabilityEnabledEnvVar, envVal)
			}
		})
	}
}

func TestDefaultFactory_ConcurrentRecordingAndSnapshotRaceFree(t *testing.T) {
	t.Cleanup(ResetDefaultFactoryForTest)
	ResetDefaultFactoryForTest()
	EnableDefaultTelemetry(true)

	const (
		workers    = 12
		iterations = 40
	)
	var wg sync.WaitGroup
	errCh := make(chan error, workers*iterations)

	for i := 0; i < workers; i++ {
		workerID := i
		goroutinelabels.NewGoroutine(
			fmt.Sprintf("obs_default_factory_worker_%d", workerID),
			"concurrent default factory recording and snapshot test",
		).WithWaitGroup(&wg).StartSimple(func() {
			comp := fmt.Sprintf("component_%d", workerID%4)
			rec := GetDefaultRecorder(comp)
			for j := 0; j < iterations; j++ {
				op := fmt.Sprintf("op_%d_%d", workerID, j)
				if err := rec.Record(op, NewBuilder(op).WithField("worker", workerID).WithField("iter", j)); err != nil {
					errCh <- err
					return
				}
				if j%10 == 0 {
					if snap := SnapshotAll(); snap == nil {
						errCh <- fmt.Errorf("SnapshotAll returned nil")
						return
					}
				}
			}
		})
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent record failed: %v", err)
	}

	snap := SnapshotAll()
	if len(snap) != 4 {
		t.Fatalf("expected 4 components in SnapshotAll, got %d", len(snap))
	}
	total := 0
	for comp, recs := range snap {
		if len(recs) == 0 {
			t.Errorf("expected non-empty records for %s", comp)
		}
		total += len(recs)
	}
	if total != workers*iterations {
		t.Fatalf("expected %d total records, got %d", workers*iterations, total)
	}
}

type emptyOpBuilder struct{}

func (b emptyOpBuilder) WithField(string, any) Builder      { return b }
func (b emptyOpBuilder) WithDuration(time.Duration) Builder { return b }
func (b emptyOpBuilder) WithError(error) Builder            { return b }
func (b emptyOpBuilder) WithTags(...string) Builder         { return b }
func (b emptyOpBuilder) Build() (Data, error)               { return Data{Success: true}, nil }

func TestDefaultFactory_RegisterGetAndNormalizeComponent(t *testing.T) {
	t.Cleanup(ResetDefaultFactoryForTest)
	ResetDefaultFactoryForTest()

	factory := DefaultFactory()
	unregistered := factory.GetRecorder("not_registered_yet")
	if unregistered == nil || unregistered.IsEnabled() {
		t.Fatalf("expected disabled no-op recorder for unregistered component, got %#v", unregistered)
	}

	custom := NewBoundedInMemoryRecorder(true, 4)
	factory.RegisterRecorder("  custom_comp  ", custom)
	if got := factory.GetRecorder("custom_comp"); got != custom {
		t.Fatalf("expected registered custom recorder, got %#v", got)
	}
	if got := factory.CreateRecorder("custom_comp"); got != custom {
		t.Fatalf("expected CreateRecorder to reuse registered recorder, got %#v", got)
	}

	// Registering nil deletes the component entry.
	factory.RegisterRecorder("custom_comp", nil)
	if afterDelete := factory.GetRecorder("custom_comp"); afterDelete == custom || afterDelete.IsEnabled() {
		t.Fatalf("expected no-op recorder after nil registration delete, got %#v", afterDelete)
	}

	// Empty and whitespace component names normalize to defaultComponentName.
	EnableDefaultTelemetry(true)
	emptyRec := GetDefaultRecorder("")
	spaceRec := GetDefaultRecorder("   \t ")
	if emptyRec != spaceRec {
		t.Fatal("expected empty and whitespace component names to share normalized default recorder")
	}
	if err := emptyRec.Record("norm_op", NewBuilder("norm_op")); err != nil {
		t.Fatalf("Record failed: %v", err)
	}
	if snap := SnapshotAll(); len(snap[defaultComponentName]) != 1 {
		t.Fatalf("expected 1 record under %q, got %+v", defaultComponentName, snap)
	}
}

func TestRecorder_DefensiveNilMapAndFallbackOperation(t *testing.T) {
	t.Parallel()

	// defaultBuilder with nil fields map lazily initializes on WithField.
	b := &defaultBuilder{operation: "lazy_fields"}
	data, err := b.WithField("k", "v").Build()
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if data.Fields["k"] != "v" {
		t.Fatalf("expected field k=v, got %+v", data.Fields)
	}

	// InMemoryRecorder.Record fills blank Data.Operation from operation parameter.
	rec := NewBoundedInMemoryRecorder(true, 4)
	if err := rec.Record("fallback_op", emptyOpBuilder{}); err != nil {
		t.Fatalf("Record with emptyOpBuilder failed: %v", err)
	}
	recs := rec.Records()
	if len(recs) != 1 || recs[0].Operation != "fallback_op" {
		t.Fatalf("expected fallback_op operation, got %+v", recs)
	}

	// defaultFactory with nil recorders map lazily initializes on RegisterRecorder.
	df := &defaultFactory{enabled: true}
	df.RegisterRecorder("alpha", rec)
	if got := df.GetRecorder("alpha"); got != rec {
		t.Fatalf("expected alpha recorder after nil-map registration, got %#v", got)
	}
}
