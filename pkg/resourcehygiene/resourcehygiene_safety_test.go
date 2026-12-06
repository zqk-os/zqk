//go:build !windows

package resourcehygiene

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestClampRlimitToInt_HandlesInfinityWithoutOverflow(t *testing.T) {
	t.Parallel()

	if got := clampRlimitToInt(^uint64(0)); got != math.MaxInt {
		t.Fatalf("expected math.MaxInt for RLIM_INFINITY, got %d", got)
	}
	if got := clampRlimitToInt(uint64(math.MaxInt) + 1); got != math.MaxInt {
		t.Fatalf("expected math.MaxInt for MaxInt+1, got %d", got)
	}
	if got := clampRlimitToInt(uint64(math.MaxInt)); got != math.MaxInt {
		t.Fatalf("expected math.MaxInt for MaxInt, got %d", got)
	}
	if got := clampRlimitToInt(1024); got != 1024 {
		t.Fatalf("expected 1024, got %d", got)
	}
}

func TestWhitespaceProjectRootFailsClosed(t *testing.T) {
	t.Parallel()

	cnt, bytesReclaimed, reaped, err := ReapOrphanedTempFiles("   \t ", time.Second, true)
	if err != nil || cnt != 0 || bytesReclaimed != 0 || len(reaped) != 0 {
		t.Fatalf("expected zero no-op for whitespace projectRoot in ReapOrphanedTempFiles, got (%d,%d,%v,%v)", cnt, bytesReclaimed, reaped, err)
	}

	lockCnt, lockReaped, err := ReapStaleLocks("   ", time.Second, true)
	if err != nil || lockCnt != 0 || len(lockReaped) != 0 {
		t.Fatalf("expected zero no-op for whitespace projectRoot in ReapStaleLocks, got (%d,%v,%v)", lockCnt, lockReaped, err)
	}

	report, err := InspectIOResources(context.Background(), "  \n ")
	if err != nil || report == nil {
		t.Fatalf("expected non-nil report for whitespace projectRoot, got (%v, %v)", report, err)
	}
	if report.TotalZqkFiles != 0 || report.TotalZqkBytes != 0 {
		t.Fatalf("expected empty filesystem stats for whitespace projectRoot, got %+v", report)
	}
}
