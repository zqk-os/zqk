package metrics

import (
	"fmt"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestSamplerRegistry_RegisterSampler_SystemMetrics_DistinctCapped(t *testing.T) {
	t.Parallel()

	reg := NewSamplerRegistry(storage.NewNoopObjectStorage())
	t.Cleanup(func() {
		_ = reg.StopAll() //nolint:errcheck // test cleanup
	})

	cfgTemplate := DefaultSamplerConfig()
	cfgTemplate.MetricType = MetricTypeSystem
	cfgTemplate.FieldName = ""
	cfgTemplate.FlushInterval = 0 // no flush ticker goroutine; cap is about distinct *Sampler instances

	for i := range maxSamplers {
		cfg := *cfgTemplate
		cfg.ObjectKind = fmt.Sprintf("kind_%d", i)
		if err := reg.RegisterSampler(&cfg); err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
	}

	stats := reg.GetStats()
	if dc, ok := stats["distinct_sampler_count"].(int); !ok || dc != maxSamplers {
		t.Fatalf("expected distinct_sampler_count %d, got %#v", maxSamplers, stats["distinct_sampler_count"])
	}

	// One more system sampler must alias an existing instance (no new distinct sampler).
	cfgExtra := *cfgTemplate
	cfgExtra.ObjectKind = "kind_overflow"
	if err := reg.RegisterSampler(&cfgExtra); err != nil {
		t.Fatalf("register overflow: %v", err)
	}
	stats = reg.GetStats()
	if dc, ok := stats["distinct_sampler_count"].(int); !ok || dc != maxSamplers {
		t.Fatalf("after overflow expected distinct_sampler_count still %d, got %#v (stats=%v)", maxSamplers, stats["distinct_sampler_count"], stats)
	}

	seen := make(map[*Sampler]struct{})
	for i := range maxSamplers {
		s := reg.GetSampler(fmt.Sprintf("kind_%d", i), "", MetricTypeSystem)
		if s == nil {
			t.Fatalf("nil sampler for kind_%d", i)
		}
		seen[s] = struct{}{}
	}
	over := reg.GetSampler("kind_overflow", "", MetricTypeSystem)
	if over == nil {
		t.Fatal("nil sampler for overflow kind")
	}
	seen[over] = struct{}{}
	if len(seen) != maxSamplers {
		t.Fatalf("expected %d unique *Sampler pointers across kinds+overflow, got %d", maxSamplers, len(seen))
	}
}

func TestSamplerRegistry_RegisterSampler_NonSystem_ReturnsErrorAtCap(t *testing.T) {
	t.Parallel()

	reg := NewSamplerRegistry(storage.NewNoopObjectStorage())
	t.Cleanup(func() {
		_ = reg.StopAll() //nolint:errcheck // test cleanup
	})

	cfg := DefaultSamplerConfig()
	cfg.MetricType = MetricTypeScalar
	cfg.FieldName = "f"
	cfg.FlushInterval = 0

	for i := range maxSamplers {
		c := *cfg
		c.ObjectKind = fmt.Sprintf("ob_%d", i)
		if err := reg.RegisterSampler(&c); err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
	}

	cExtra := *cfg
	cExtra.ObjectKind = "ob_overflow"
	if err := reg.RegisterSampler(&cExtra); err == nil {
		t.Fatal("expected error when registry is at capacity for non-system registration")
	}
}

func TestSamplerRegistry_PipelineSampleSampler_DoesNotGroupByObjectID(t *testing.T) {
	t.Parallel()
	reg := NewSamplerRegistry(storage.NewNoopObjectStorage())
	t.Cleanup(func() {
		_ = reg.StopAll() //nolint:errcheck // test cleanup
	})
	s, err := reg.GetOrCreatePipelineSampleSampler()
	if err != nil {
		t.Fatalf("GetOrCreatePipelineSampleSampler: %v", err)
	}
	if s.config.GroupByObjectID {
		t.Fatal("pipeline sample sampler GroupByObjectID must be false so system check events do not create one metric batch per object")
	}
}

func newTestSamplerRegistry(t *testing.T) *SamplerRegistry {
	t.Helper()
	reg := NewSamplerRegistry(storage.NewNoopObjectStorage())
	t.Cleanup(func() {
		if err := reg.StopAll(); err != nil {
			t.Errorf("StopAll cleanup: %v", err)
		}
	})
	return reg
}

func fillSamplerRegistry(t *testing.T, reg *SamplerRegistry, count int, metricType, fieldName, prefix string) {
	t.Helper()
	cfg := DefaultSamplerConfig()
	cfg.MetricType = metricType
	cfg.FieldName = fieldName
	cfg.FlushInterval = 0
	for i := range count {
		c := *cfg
		c.ObjectKind = fmt.Sprintf("%s_%d", prefix, i)
		if err := reg.RegisterSampler(&c); err != nil {
			t.Fatalf("fill register %d: %v", i, err)
		}
	}
}

func TestSamplerRegistry_GetOrCreateSampler_InvalidAndConcurrent(t *testing.T) {
	t.Parallel()
	reg := newTestSamplerRegistry(t)

	badCfg := DefaultSamplerConfig()
	badCfg.BatchSize = 0
	if err := reg.RegisterSampler(badCfg); err == nil {
		t.Fatal("expected error for invalid batch size")
	}

	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]*Sampler, workers)
	for i := range workers {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("sampler_registry_test_race", "concurrent GetOrCreateSampler test").StartSimple(func() {
			defer wg.Done()
			<-start
			s, err := reg.GetOrCreateSampler("race_kind", "f", MetricTypeScalar)
			if err != nil {
				t.Errorf("GetOrCreateSampler worker %d: %v", idx, err)
				return
			}
			results[idx] = s
		})
	}
	close(start)
	wg.Wait()

	for i := 1; i < workers; i++ {
		if results[i] != results[0] {
			t.Fatalf("expected shared sampler across concurrent GetOrCreateSampler calls")
		}
	}

	startFb := make(chan struct{})
	fbResults := make([]*Sampler, workers)
	for i := range workers {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("sampler_registry_test_fallback", "concurrent GetOrCreatePipelineSampleSampler test").StartSimple(func() {
			defer wg.Done()
			<-startFb
			s, err := reg.GetOrCreatePipelineSampleSampler()
			if err != nil {
				t.Errorf("GetOrCreatePipelineSampleSampler worker %d: %v", idx, err)
				return
			}
			fbResults[idx] = s
		})
	}
	close(startFb)
	wg.Wait()

	for i := 1; i < workers; i++ {
		if fbResults[i] != fbResults[0] {
			t.Fatalf("expected shared fallback sampler across concurrent calls")
		}
	}
}

func TestSamplerRegistry_GetOrCreateSampler_ConcurrentAtCapacity(t *testing.T) {
	t.Parallel()

	const workers = 8
	var wg sync.WaitGroup
	regSys := newTestSamplerRegistry(t)
	fillSamplerRegistry(t, regSys, maxSamplers-1, MetricTypeScalar, "f", "cap_sys")
	startSys := make(chan struct{})
	for i := range workers {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("sampler_registry_test_cap", "concurrent capacity GetOrCreateSampler test").StartSimple(func() {
			defer wg.Done()
			<-startSys
			if _, err := regSys.GetOrCreateSampler(fmt.Sprintf("race_sys_%d", idx), "", MetricTypeSystem); err != nil {
				t.Errorf("system GetOrCreateSampler worker %d: %v", idx, err)
			}
		})
	}
	close(startSys)
	wg.Wait()
}

func TestSamplerRegistry_Lifecycle_ReplaceUnregisterFlushAndStats(t *testing.T) {
	t.Parallel()
	reg := newTestSamplerRegistry(t)

	cfg := DefaultSamplerConfig()
	cfg.ObjectKind = "life_kind"
	cfg.FieldName = "f"
	cfg.MetricType = MetricTypeScalar
	cfg.FlushInterval = 0
	if err := reg.RegisterSampler(cfg); err != nil {
		t.Fatalf("RegisterSampler initial: %v", err)
	}
	cfg2 := *cfg
	if err := reg.RegisterSampler(&cfg2); err != nil {
		t.Fatalf("RegisterSampler replace: %v", err)
	}
	if err := reg.FlushAll(); err != nil {
		t.Fatalf("FlushAll: %v", err)
	}
	if err := reg.UnregisterSampler("missing_kind", "f", MetricTypeScalar); err != nil {
		t.Fatalf("UnregisterSampler missing: %v", err)
	}
	if err := reg.UnregisterSampler("life_kind", "f", MetricTypeScalar); err != nil {
		t.Fatalf("UnregisterSampler existing: %v", err)
	}
	if got := reg.GetSampler("life_kind", "f", MetricTypeScalar); got != nil {
		t.Fatalf("expected nil after unregister, got %v", got)
	}
}
