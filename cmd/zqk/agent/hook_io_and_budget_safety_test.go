package agent

import (
	"bytes"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSafeDrainInput_BoundedReadAndNilGuard(t *testing.T) {
	t.Parallel()

	got, err := safeDrainInput(nil)
	if err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for nil reader, got (%v, %v)", got, err)
	}

	oversized := bytes.Repeat([]byte("a"), maxHookInputBytes+4096)
	got, err = safeDrainInput(bytes.NewReader(oversized))
	if err != nil {
		t.Fatalf("safeDrainInput failed: %v", err)
	}
	if len(got) != maxHookInputBytes {
		t.Fatalf("expected read capped at %d bytes, got %d", maxHookInputBytes, len(got))
	}
}

func TestSaveContinuationBudget_Atomic0600(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	saveContinuationBudget(root, continuationBudgetState{
		ConsecutiveContinuations: 2,
		LastDecision:             "block",
		LastReason:               "cap_active",
		MaxContinuations:         10,
	})
	p := continuationBudgetPath(root)
	info, err := fileutil.Stat(p)
	if err != nil {
		t.Fatalf("stat continuation budget: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", perm)
	}
	loaded := loadContinuationBudget(root)
	if loaded.ConsecutiveContinuations != 2 || loaded.LastDecision != "block" || loaded.MaxContinuations != 10 {
		t.Fatalf("unexpected loaded state: %+v", loaded)
	}
}
