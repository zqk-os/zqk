package tde

import (
	"context"
	"testing"
	"time"
)

func TestIsHighRisk_CaseAndWhitespaceNormalization(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		env  Envelope
		want bool
	}{
		{name: "uppercase kind POLICY", env: Envelope{Kind: "POLICY", TargetID: "BLI-1"}, want: true},
		{name: "padded mixed-case kind Keystore", env: Envelope{Kind: "  KeyStore\t", TargetID: "BLI-1"}, want: true},
		{name: "lowercase prefix pol-", env: Envelope{Kind: "backlog_item", TargetID: "pol-001"}, want: true},
		{name: "padded mixed-case prefix req-", env: Envelope{Kind: "backlog_item", TargetID: " Req-42 "}, want: true},
		{name: "lowercase prefix goal-", env: Envelope{Kind: "backlog_item", TargetID: "goal-99"}, want: true},
		{name: "normal low-risk backlog_item", env: Envelope{Kind: "backlog_item", TargetID: "BLI-123"}, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isHighRisk(tc.env); got != tc.want {
				t.Fatalf("isHighRisk(%+v) = %v, want %v", tc.env, got, tc.want)
			}
		})
	}
}

func TestDaemon_IdempotentStopNonPositiveIntervalAndNilMutator(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	wal, err := NewStagingWAL(root)
	if err != nil {
		t.Fatalf("NewStagingWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	// Non-positive interval must default safely and double Stop() must not panic.
	d := NewDaemon(root, wal, nil, 0)
	if d.interval <= 0 {
		t.Fatalf("expected positive default interval, got %v", d.interval)
	}
	d.Start()
	d.Stop()
	d.Stop()

	// Expired low-risk envelope with nil mutator must return error instead of panicking.
	if err := wal.Stage(Envelope{
		ID:        "TDE-NIL-MUT",
		Kind:      "backlog_item",
		TargetID:  "BLI-1",
		ExecuteAt: time.Now().UTC().Add(-time.Minute),
	}); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if err := d.ProcessExpired(context.Background()); err == nil {
		t.Fatal("expected error when mutator is nil for expired low-risk envelope")
	}
}
