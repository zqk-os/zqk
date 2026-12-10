package cli

import (
	"math"
	"testing"
	"time"
)

func TestParseSchedulerStopWaitArgs_BoolValuesAndDoubleDash(t *testing.T) {
	t.Parallel()

	t.Run("wait=false does not enable wait", func(t *testing.T) {
		t.Parallel()
		_, wait := parseSchedulerStopWaitArgs([]string{"scheduler", "stop", "--wait=false"})
		if wait {
			t.Fatalf("expected wait=false for --wait=false")
		}
	})

	t.Run("wait=false overrides earlier --wait", func(t *testing.T) {
		t.Parallel()
		_, wait := parseSchedulerStopWaitArgs([]string{"scheduler", "stop", "--wait", "--wait=false"})
		if wait {
			t.Fatalf("expected wait=false when --wait=false overrides --wait")
		}
	})

	t.Run("wait=true enables wait", func(t *testing.T) {
		t.Parallel()
		_, wait := parseSchedulerStopWaitArgs([]string{"scheduler", "stop", "--wait=true"})
		if !wait {
			t.Fatalf("expected wait=true for --wait=true")
		}
	})

	t.Run("invalid wait value does not enable wait", func(t *testing.T) {
		t.Parallel()
		_, wait := parseSchedulerStopWaitArgs([]string{"scheduler", "stop", "--wait=bogus"})
		if wait {
			t.Fatalf("expected wait=false for invalid --wait=bogus")
		}
	})

	t.Run("stops parsing flags at double dash", func(t *testing.T) {
		t.Parallel()
		maxWait, wait := parseSchedulerStopWaitArgs([]string{"scheduler", "stop", "--", "--wait", "--max-wait=10m"})
		if wait {
			t.Fatalf("expected wait=false when --wait appears after --")
		}
		if maxWait != schedulerStopDefaultMaxWait {
			t.Fatalf("expected default maxWait %v, got %v", schedulerStopDefaultMaxWait, maxWait)
		}
	})
}

func TestAdjustOuterTimeoutForSchedulerStopWait_OverflowClamped(t *testing.T) {
	t.Parallel()

	huge := time.Duration(math.MaxInt64 - int64(time.Second))
	got := adjustOuterTimeoutForSchedulerStopWait(
		"scheduler stop",
		[]string{"scheduler", "stop", "--wait", "--max-wait=" + huge.String()},
		30*time.Second,
	)
	if got != time.Duration(math.MaxInt64) {
		t.Fatalf("expected clamped MaxInt64 duration, got %v", got)
	}
}

func TestSchedulerStopWaitExemptFromChildCap_WaitFalseNotExempt(t *testing.T) {
	t.Parallel()

	if schedulerStopWaitExemptFromChildCap("scheduler stop", []string{"scheduler", "stop", "--wait=false"}) {
		t.Fatalf("expected --wait=false not to be exempt from child cap")
	}
	if !schedulerStopWaitExemptFromChildCap("scheduler stop", []string{"scheduler", "stop", "--wait=true"}) {
		t.Fatalf("expected --wait=true to be exempt from child cap")
	}
}
