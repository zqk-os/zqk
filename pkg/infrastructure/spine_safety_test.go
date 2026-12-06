package infrastructure

import (
	"context"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestBufferedSpineConcurrentPublishAndDoubleCloseNoPanic(t *testing.T) {
	t.Parallel()

	s := NewBufferedSpine(nil, -5)
	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("pkg/infrastructure", "test-buffered-publish").Start(func() error {
		defer wg.Done()
		for range 50 {
			_ = s.Publish(context.Background(), Event{ObjectID: "OBJ-1"})
		}
		return nil
	})
	goroutinelabels.NewGoroutine("pkg/infrastructure", "test-buffered-close").Start(func() error {
		defer wg.Done()
		_ = s.Close()
		_ = s.Close()
		return nil
	})
	wg.Wait()

	if err := s.Publish(context.Background(), Event{ObjectID: "OBJ-AFTER"}); err == nil {
		t.Fatal("expected error publishing after Close")
	}
	if err := s.Subscribe(context.Background(), "k", nil); err == nil {
		t.Fatal("expected error subscribing with nil inner spine")
	}
	if err := s.Replay(context.Background(), 0, nil); err == nil {
		t.Fatal("expected error replaying with nil inner spine")
	}

	var nilSpine *BufferedSpine
	if err := nilSpine.Publish(context.Background(), Event{}); err == nil {
		t.Fatal("expected error on nil BufferedSpine.Publish")
	}
	if err := nilSpine.Close(); err != nil {
		t.Fatalf("expected nil on nil BufferedSpine.Close, got %v", err)
	}
}

func TestRegistryAndShadowSpineNilGuards(t *testing.T) {
	t.Parallel()

	var nilReg *Registry
	nilReg.RegisterDriver("kafka", nil)
	if _, err := nilReg.Engage(context.Background(), "a", "kafka", "", ""); err == nil {
		t.Fatal("expected error on nil Registry.Engage")
	}
	if _, err := nilReg.GetSpine("a"); err == nil {
		t.Fatal("expected error on nil Registry.GetSpine")
	}

	reg := &Registry{
		spines:  make(map[string]SpinalSpine),
		drivers: make(map[string]DriverFactory),
	}
	reg.RegisterDriver("nil-factory", nil)
	if _, err := reg.Engage(context.Background(), "a", "nil-factory", "", ""); err == nil {
		t.Fatal("expected error engaging nil factory")
	}

	shadow := NewShadowSpine(nil)
	if err := shadow.Subscribe(context.Background(), "k", nil); err == nil {
		t.Fatal("expected error on ShadowSpine.Subscribe with nil inner")
	}
	if err := shadow.Replay(context.Background(), 0, nil); err == nil {
		t.Fatal("expected error on ShadowSpine.Replay with nil inner")
	}
	if err := shadow.Close(); err != nil {
		t.Fatalf("expected nil on ShadowSpine.Close with nil inner, got %v", err)
	}
}
