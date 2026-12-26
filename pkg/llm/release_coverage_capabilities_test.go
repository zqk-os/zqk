package llm

import (
	"context"
	"reflect"
	"testing"
)

type releaseCapabilityReporter struct {
	caps []Capability
}

func (r releaseCapabilityReporter) Capabilities() []Capability {
	return r.caps
}

type releaseTextClient struct{}

func (releaseTextClient) GenerateCompletion(context.Context, string, string) (string, error) {
	return "ok", nil
}

func TestReleaseCoverageCapabilitiesOf(t *testing.T) {
	if got := CapabilitiesOf(nil); got != nil {
		t.Fatalf("CapabilitiesOf(nil) = %v", got)
	}

	reported := []Capability{CapabilityText, CapabilityStreaming}
	got := CapabilitiesOf(releaseCapabilityReporter{caps: reported})
	if !reflect.DeepEqual(got, reported) {
		t.Fatalf("reported capabilities = %v, want %v", got, reported)
	}
	got[0] = CapabilityVision
	if reported[0] != CapabilityText {
		t.Fatal("CapabilitiesOf returned the reporter's backing slice")
	}

	text := CapabilitiesOf(releaseTextClient{})
	if !reflect.DeepEqual(text, []Capability{CapabilityText}) {
		t.Fatalf("text client capabilities = %v", text)
	}

	primaryCaps := CapabilitiesOf(StaticMockClient{})
	wrapped := CapabilitiesOf(&ResilientClient{primary: StaticMockClient{}})
	if !reflect.DeepEqual(wrapped, primaryCaps) {
		t.Fatalf("resilient client capabilities = %v, want primary capabilities %v", wrapped, primaryCaps)
	}
	withoutPrimary := CapabilitiesOf(&ResilientClient{})
	if len(withoutPrimary) == 0 {
		t.Fatal("resilient client without a primary should report its own client capabilities")
	}
	seen := map[Capability]bool{}
	for _, capability := range withoutPrimary {
		if seen[capability] {
			t.Fatalf("duplicate capability %q in %v", capability, withoutPrimary)
		}
		seen[capability] = true
	}

	if got := CapabilitiesOf(struct{}{}); len(got) != 0 {
		t.Fatalf("client without capabilities = %v", got)
	}

	if _, err := AsStreamCompleter(nil); err == nil {
		t.Fatal("nil client should not support streaming")
	}
	if _, err := AsStreamCompleter(releaseTextClient{}); err == nil {
		t.Fatal("text client should not support streaming")
	}
	if _, err := AsAsyncInvoker(nil); err == nil {
		t.Fatal("nil client should not support async invocation")
	}
	if _, err := AsAsyncInvoker(releaseTextClient{}); err == nil {
		t.Fatal("text client should not support async invocation")
	}
}
