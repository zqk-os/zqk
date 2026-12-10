package cli

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestIsSafeGoTestTarget(t *testing.T) {
	safe := []string{
		"./pkg/cli",
		"./pkg/cli/...",
		"github.com/zqk-os/zqk/pkg/cli",
		"pkg/cli/auto_exec_test.go",
	}
	for _, target := range safe {
		if !isSafeGoTestTarget(target) {
			t.Errorf("expected %q to be accepted as a safe go test target", target)
		}
	}

	unsafe := []string{
		"",
		"-exec=/bin/sh",
		"--exec=/bin/sh",
		"-o=/tmp/out",
		"-v",
		"./pkg/cli -exec=/bin/sh",
		"./pkg/cli\t-v",
		"./pkg/cli\n-v",
		"./pkg/cli\x00",
	}
	for _, target := range unsafe {
		if isSafeGoTestTarget(target) {
			t.Errorf("expected %q to be rejected as an unsafe go test target", target)
		}
	}
}

func TestAutoExecPipeline_NilReceiverAndNilContext(t *testing.T) {
	var nilPipeline *AutoExecPipeline
	if _, err := nilPipeline.Execute(context.Background(), nil, AutoExecOptions{}); err == nil {
		t.Fatal("expected error for nil AutoExecPipeline receiver")
	}

	store := newAutoExecMemStore(
		map[string]any{
			objects.FieldKeyID:     "BLI-NILCTX-001",
			objects.FieldKeyKind:   objects.KindBacklogItem,
			objects.FieldKeyStatus: "planned",
			objects.FieldKeyTitle:  "Nil Context Test",
		},
	)
	p := NewAutoExecPipeline(store)
	// Passing nil context should not panic.
	res, err := p.Execute(context.TODO(), nil, AutoExecOptions{
		TargetID: "BLI-NILCTX-001",
		DryRun:   true,
	})
	if err != nil {
		t.Fatalf("unexpected error with nil sec: %v", err)
	}
	if res.Status != "dry_run" {
		t.Fatalf("expected dry_run, got %q", res.Status)
	}
}

func TestAutoExecPipeline_VerifyFailsClosedOnFlagInjectionAndEmptyTarget(t *testing.T) {
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	cases := []struct {
		name     string
		pathOrID string
	}{
		{name: "flag_injection", pathOrID: "-exec=sh -c true"},
		{name: "empty_target", pathOrID: "   "},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newAutoExecMemStore(
				map[string]any{
					objects.FieldKeyID:     "BLI-SAFE-001",
					objects.FieldKeyKind:   objects.KindBacklogItem,
					objects.FieldKeyStatus: "in_progress",
					objects.FieldKeyTitle:  "Safe Verify Item",
					"criteria_refs":        []any{"CRIT-SAFE-001"},
				},
				map[string]any{
					objects.FieldKeyID:     "CRIT-SAFE-001",
					objects.FieldKeyKind:   objects.KindCriteria,
					objects.FieldKeyStatus: "originated",
					objects.FieldKeyTitle:  "Safe Criteria",
				},
				map[string]any{
					objects.FieldKeyID:     "TST-SAFE-001",
					objects.FieldKeyKind:   objects.KindTestCase,
					objects.FieldKeyStatus: "originated",
					objects.FieldKeyTitle:  "Unsafe Target Test",
					"criteria_refs":        []any{"CRIT-SAFE-001"},
					"backlog_item_refs":    []any{"BLI-SAFE-001"},
					"path_or_id":           tc.pathOrID,
				},
			)

			p := NewAutoExecPipeline(store)
			res, err := p.Execute(ctx, sec, AutoExecOptions{
				TargetID:  "BLI-SAFE-001",
				Claimant:  "agent:test-seat",
				RunVerify: true,
			})
			if err != nil {
				t.Fatalf("unexpected execute error: %v", err)
			}
			if len(res.VerifiedTestIDs) != 0 {
				t.Fatalf("expected 0 verified tests for %q, got %v", tc.pathOrID, res.VerifiedTestIDs)
			}
			if len(res.LatchedCritIDs) != 0 {
				t.Fatalf("expected 0 latched criteria for %q, got %v", tc.pathOrID, res.LatchedCritIDs)
			}
			crit, _ := store.Read(ctx, sec, "CRIT-SAFE-001")
			if crit[objects.FieldKeyStatus] == objects.ObjectStatusComplete {
				t.Fatalf("criteria must not be latched complete for unsafe/empty target %q", tc.pathOrID)
			}
		})
	}
}
