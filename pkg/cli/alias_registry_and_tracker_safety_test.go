package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/zqk-os/zqk/pkg/objectrecord"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestAliasRegistryNilAndBlankGuards(t *testing.T) {
	var nilReg *AliasRegistry
	nilReg.RegisterDefaults()
	nilReg.Register("goal", []string{"g"})
	if got := nilReg.Resolve("g"); len(got) != 0 {
		t.Fatalf("nil Resolve = %v, want empty", got)
	}
	if got := nilReg.GetAliases("goal"); len(got) != 0 {
		t.Fatalf("nil GetAliases = %v, want empty", got)
	}
	if nilReg.HasAlias("goal") {
		t.Fatalf("nil HasAlias = true, want false")
	}
	if err := nilReg.LoadAliasesFromSpecs(t.TempDir()); err == nil {
		t.Fatalf("nil LoadAliasesFromSpecs should fail")
	}

	// Zero-value registry lazily initializes maps and rejects blank canonical/aliases.
	zeroReg := &AliasRegistry{}
	zeroReg.Register("   ", []string{"task"})
	if zeroReg.HasAlias("task") || zeroReg.HasAlias("") {
		t.Fatalf("blank canonical must not register aliases")
	}
	zeroReg.Register("backlog_item", []string{"", "   ", "task", "TASK"})
	aliases := zeroReg.GetAliases("backlog_item")
	if len(aliases) != 1 || aliases[0] != "task" {
		t.Fatalf("GetAliases(backlog_item) = %v, want [task]", aliases)
	}
	if got := zeroReg.Resolve("   "); len(got) != 0 {
		t.Fatalf("Resolve(blank) = %v, want empty", got)
	}
}

func TestCommandExecutionTrackerNilAndContextSafety(t *testing.T) {
	var nilTracker *CommandExecutionTracker
	nilTracker.SetCommand("test", []string{"a"})
	nilTracker.SetNormalizedCommand("test")
	nilTracker.SetContext("PRI-1", "WS-1", "MS-1")
	nilTracker.SetActor("agent-1", []string{"tpm"})
	nilTracker.SetFlags(map[string]any{"format": "json"})
	nilTracker.RecordObjectCreated("BLI-1")
	nilTracker.RecordObjectUpdated("BLI-1")
	nilTracker.RecordObjectDeleted("BLI-1")
	nilTracker.SetOutcome(false, 1, errors.New("boom"), false)
	if nilTracker.ToCommandMetric() != nil {
		t.Fatalf("nil ToCommandMetric should return nil")
	}

	if got := ExtractFlagsFromCommand(nil); len(got) != 0 {
		t.Fatalf("ExtractFlagsFromCommand(nil) = %v, want empty", got)
	}
	if GetTrackerFromContext(nilContext) != nil {
		t.Fatalf("GetTrackerFromContext(nil) should return nil")
	}

	// WithTracker(nil, nil) must not panic and must not store a typed-nil Recorder.
	ctx := WithTracker(nilContext, nil)
	if GetTrackerFromContext(ctx) != nil {
		t.Fatalf("GetTrackerFromContext after WithTracker(nil, nil) should be nil")
	}
	if objectrecord.FromContext(ctx) != nil {
		t.Fatalf("objectrecord.FromContext after WithTracker(nil, nil) must be nil, not typed-nil")
	}

	// Valid tracker attaches cleanly even when parent ctx is nil.
	tracker := NewCommandExecutionTracker()
	ctx2 := WithTracker(context.Background(), tracker)
	if GetTrackerFromContext(ctx2) != tracker {
		t.Fatalf("expected tracker from context")
	}
	if objectrecord.FromContext(ctx2) == nil {
		t.Fatalf("expected non-nil recorder from context")
	}
}
