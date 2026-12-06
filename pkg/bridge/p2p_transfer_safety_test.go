package bridge

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/infrastructure/hts"
)

type stubSpinalSpine struct{}

func (stubSpinalSpine) Publish(context.Context, infrastructure.Event) error { return nil }
func (stubSpinalSpine) Subscribe(context.Context, string, infrastructure.Handler) error {
	return nil
}
func (stubSpinalSpine) Replay(context.Context, int64, infrastructure.Handler) error { return nil }
func (stubSpinalSpine) Close() error                                                { return nil }

func TestP2PTransferProtocolNilAndInvalidMetadataGuards(t *testing.T) {
	var nilProto *P2PTransferProtocol
	if err := nilProto.Transfer(context.Background(), "src", "dst", nil); err == nil {
		t.Fatalf("expected error on nil protocol Transfer")
	}
	if err := nilProto.HandleTransfer(context.Background(), infrastructure.Event{}); err == nil {
		t.Fatalf("expected error on nil protocol HandleTransfer")
	}

	protoNoSpine := NewP2PTransferProtocol(nil, nil)
	if err := protoNoSpine.Transfer(context.Background(), "src", "dst", &hts.DataCell{}); err == nil {
		t.Fatalf("expected error on nil spine")
	}
	if err := protoNoSpine.HandleTransfer(context.Background(), infrastructure.Event{}); err == nil {
		t.Fatalf("expected error on nil event payload")
	}

	// Non-string or missing cell_id must return an error instead of panicking.
	protoWithSpine := NewP2PTransferProtocol(stubSpinalSpine{}, nil)
	if err := protoWithSpine.Transfer(context.Background(), "src", "dst", nil); err == nil {
		t.Fatalf("expected error on nil cell")
	}
	if err := protoWithSpine.Transfer(context.Background(), "src", "dst", &hts.DataCell{}); err == nil {
		t.Fatalf("expected error on nil metadata")
	}
	if err := protoWithSpine.Transfer(context.Background(), "src", "dst", &hts.DataCell{
		Metadata: map[string]any{"cell_id": 12345},
	}); err == nil {
		t.Fatalf("expected error on non-string cell_id")
	}
}
