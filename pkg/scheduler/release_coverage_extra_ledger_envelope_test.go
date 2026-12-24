package scheduler

import (
	"context"
	"fmt"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestReleaseCoverageExtraCVSPerTestFailureLedger(t *testing.T) {
	root := t.TempDir()
	store, err := storagepkg.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	sessionID := "CVS-1797744040793659000-5bca5217"
	if err := store.Create(ctx, secCtx, map[string]any{
		"id": sessionID, "kind": objects.KindConvergenceSession, "title": "Coverage convergence session", "status": "active",
		"outcome_character": "pending", "current_phase": "c1_scope",
	}); err != nil {
		t.Fatalf("create convergence session: %v", err)
	}
	if err := store.Create(ctx, secCtx, map[string]any{
		"id": "BLI-not-session", "kind": "backlog_item", "title": "Not a session", "status": "originated",
	}); err != nil {
		t.Fatalf("create backlog item: %v", err)
	}

	handler := NewRunWrapperHandler(store, nil, nil, nil).(*RunWrapperHandler)
	job := &ScheduledJob{ID: "SCH-ledger", EnvironmentVariables: map[string]string{EnvKeyConvergenceSessionID: sessionID}}

	handler.maybePersistCVSPerTestFailureLedger(ctx, nil, "fp", []string{"TestA"}, false)
	handler.maybePersistCVSPerTestFailureLedger(ctx, &ScheduledJob{ID: "SCH-no-session"}, "fp", []string{"TestA"}, false)
	handler.maybePersistCVSPerTestFailureLedger(ctx, job, "", []string{"TestA"}, false)
	handler.maybePersistCVSPerTestFailureLedger(ctx, &ScheduledJob{ID: "SCH-bad-session", EnvironmentVariables: map[string]string{EnvKeyConvergenceSessionID: "invalid"}}, "fp", []string{"TestA"}, false)
	handler.maybePersistCVSPerTestFailureLedger(ctx, job, "fp", nil, false)
	handler.maybePersistCVSPerTestFailureLedger(ctx, &ScheduledJob{ID: "SCH-missing", EnvironmentVariables: map[string]string{EnvKeyConvergenceSessionID: "CVS-1797744040793659001-abcdef12"}}, "fp", []string{"TestA"}, false)
	handler.maybePersistCVSPerTestFailureLedger(ctx, &ScheduledJob{ID: "SCH-wrong-kind", EnvironmentVariables: map[string]string{EnvKeyConvergenceSessionID: "BLI-not-session"}}, "fp", []string{"TestA"}, false)

	handler.maybePersistCVSPerTestFailureLedger(ctx, job, "fingerprint-a", []string{"TestA", " TestB ", ""}, false)
	session, err := store.Read(ctx, secCtx, sessionID)
	if err != nil {
		t.Fatalf("read session: %v", err)
	}
	ledger := ledgerFromSession(t, session)
	entries := stringKeyedAnyMap(ledger["fingerprint-a"])
	if _, ok := entries["TestA"]; !ok {
		t.Fatalf("ledger missing TestA: %v", ledger)
	}
	if _, ok := entries["TestB"]; !ok {
		t.Fatalf("ledger missing trimmed TestB: %v", ledger)
	}
	entry := stringKeyedAnyMap(entries["TestA"])
	if entry[cvsLedgerEntryLastJobID] != "SCH-ledger" {
		t.Fatalf("ledger entry = %v", entry)
	}

	handler.maybePersistCVSPerTestFailureLedger(ctx, job, "fingerprint-a", nil, true)
	session, err = store.Read(ctx, secCtx, sessionID)
	if err != nil {
		t.Fatalf("read session after green: %v", err)
	}
	entries = stringKeyedAnyMap(ledgerFromSession(t, session)["fingerprint-a"])
	if _, ok := entries[cvsLedgerMetaLastGreenAt]; !ok {
		t.Fatalf("green ledger entry = %v", entries)
	}
	if _, ok := entries["TestA"]; ok {
		t.Fatalf("green ledger retained failed test: %v", entries)
	}

	limit := zqkenv.CVSPerTestLedgerMaxFailures()
	previous := limit.Get()
	t.Cleanup(func() {
		if previous == "" {
			_ = limit.Unset()
			return
		}
		_ = limit.Set(previous)
	})
	if err := limit.Set("2"); err != nil {
		t.Fatal(err)
	}
	if got := cvsPerTestLedgerMaxFailuresFromEnv(); got != 2 {
		t.Fatalf("ledger max failures = %d", got)
	}
	handler.maybePersistCVSPerTestFailureLedger(ctx, job, "fingerprint-many", []string{"T1", "T2", "T3"}, false)
	session, _ = store.Read(ctx, secCtx, sessionID)
	if _, ok := ledgerFromSession(t, session)["fingerprint-many"]; ok {
		t.Fatal("ledger recorded a failure set above the configured limit")
	}
	for value, want := range map[string]int{"invalid": defaultCVSPerTestLedgerMaxFailures, "0": 0, "-3": defaultCVSPerTestLedgerMaxFailures, "": defaultCVSPerTestLedgerMaxFailures} {
		if value == "" {
			_ = limit.Unset()
		} else if err := limit.Set(value); err != nil {
			t.Fatal(err)
		}
		if got := cvsPerTestLedgerMaxFailuresFromEnv(); got != want {
			t.Errorf("max failures for %q = %d, want %d", value, got, want)
		}
	}

	if stringKeyedAnyMap(nil) != nil || stringKeyedAnyMap("text") != nil {
		t.Fatal("non-map values produced a map")
	}
	if stringKeyedAnyMap(map[any]any{1: "x"}) != nil {
		t.Fatal("map with non-string key was converted")
	}
	if got := stringKeyedAnyMap(map[any]any{"k": "v"}); got["k"] != "v" {
		t.Fatalf("converted map = %v", got)
	}
	if len(cloneStringAnyMap(nil)) != 0 {
		t.Fatal("clone of empty map is not empty")
	}
}

func ledgerFromSession(t *testing.T, session map[string]any) map[string]any {
	t.Helper()
	snapshot := stringKeyedAnyMap(session[objects.FieldKeyAfterStateSnapshot])
	if snapshot == nil {
		t.Fatalf("session has no after_state_snapshot: %v", session)
	}
	ledger := stringKeyedAnyMap(snapshot[convSugKeyPerTestFailureLedger])
	if ledger == nil {
		t.Fatalf("snapshot has no failure ledger: %v", snapshot)
	}
	return ledger
}

func TestReleaseCoverageExtraEnvelopeTickDispatch(t *testing.T) {
	root := t.TempDir()
	store, err := storagepkg.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	for i, jobType := range []string{"lifecycle_check", "integrity_check", "object_validation"} {
		obj := map[string]any{
			"id":       fmt.Sprintf("SCH-envelope-target-%d", i),
			"kind":     "scheduler_job",
			"title":    "Envelope target " + jobType,
			"job_type": jobType,
			"enabled":  true,
			"status":   "active",
			"trigger":  map[string]any{"type": "manual"},
		}
		if err := store.Create(ctx, secCtx, obj); err != nil {
			t.Logf("create scheduler job %s: %v", jobType, err)
		}
	}
	defer WithGlobalSchedulerRollback()()
	sched := NewScheduler(store, nil, nil).(*Scheduler)
	defer sched.Stop()

	if out := sched.DispatchEnvelopeTickResolvedJobs(ctx, nil, []string{"lifecycle_check"}); out.Evaluated {
		t.Fatal("dispatch without envelope job was evaluated")
	}
	off := sched.DispatchEnvelopeTickResolvedJobs(ctx, &ScheduledJob{ID: "SCH-envelope-off"}, []string{"lifecycle_check"})
	if !off.Evaluated || off.Mode != envelopeTickDispatchModeOff {
		t.Fatalf("off dispatch = %+v", off)
	}
	bad := sched.DispatchEnvelopeTickResolvedJobs(ctx, &ScheduledJob{
		ID: "SCH-envelope-bad", EnvironmentVariables: map[string]string{EnvKeyEnvelopeTickDispatchMode: "bogus"},
	}, []string{"lifecycle_check"})
	if bad.Mode != envelopeTickDispatchModeOff {
		t.Fatalf("invalid mode dispatch = %+v", bad)
	}

	shadow := sched.DispatchEnvelopeTickResolvedJobs(ctx, &ScheduledJob{
		ID: "SCH-envelope-shadow",
		EnvironmentVariables: map[string]string{
			EnvKeyEnvelopeTickDispatchMode:           envelopeTickDispatchModeShadow,
			EnvKeyEnvelopeTickDispatchExpand:         "true",
			EnvKeyEnvelopeTickDispatchAllowlistExtra: "custom_check, ",
			EnvKeyEnvelopeTickDispatchDenyExtra:      "integrity_check",
			EnvKeyEnvelopeTickDispatchMaxTriggers:    "1",
		},
	}, []string{"lifecycle_check", "lifecycle_check", "integrity_check", "object_validation", "custom_check", "retention_tolerance", "unknown_type", ""})
	if shadow.Mode != envelopeTickDispatchModeShadow || !shadow.Expand {
		t.Fatalf("shadow dispatch = %+v", shadow)
	}
	if shadow.DuplicateResolvedJobTypesDropped == 0 || shadow.DenyExtraN != 1 || shadow.AllowlistExtraN != 1 {
		t.Fatalf("shadow dispatch counters = %+v", shadow)
	}

	invalidMax := sched.DispatchEnvelopeTickResolvedJobs(ctx, &ScheduledJob{
		ID: "SCH-envelope-invalid-max",
		EnvironmentVariables: map[string]string{
			EnvKeyEnvelopeTickDispatchMode:        envelopeTickDispatchModeShadow,
			EnvKeyEnvelopeTickDispatchMaxTriggers: "many",
		},
	}, []string{"cache_prewarm", "context_refresh"})
	if invalidMax.Mode != envelopeTickDispatchModeShadow {
		t.Fatalf("dispatch with invalid max triggers = %+v", invalidMax)
	}

	on := sched.DispatchEnvelopeTickResolvedJobs(ctx, &ScheduledJob{
		ID: "SCH-envelope-on",
		EnvironmentVariables: map[string]string{
			EnvKeyEnvelopeTickDispatchMode:              envelopeTickDispatchModeOn,
			EnvKeyEnvelopeTickDispatchSkipIfTargetBusy:  "false",
			EnvKeyEnvelopeTickDispatchCheckTriggerQueue: "true",
			EnvKeyEnvelopeTickDispatchMaxTriggers:       "-1",
		},
	}, []string{"lifecycle_check", "cap_heartbeat"})
	if on.Mode != envelopeTickDispatchModeOn {
		t.Fatalf("on dispatch = %+v", on)
	}

	if envelopeTickDispatchJobTypeAllowed("", false, nil) || !envelopeTickDispatchJobTypeAllowed("lifecycle_check", false, nil) {
		t.Fatal("core allowlist decision is wrong")
	}
	if envelopeTickDispatchJobTypeAllowed("object_validation", false, nil) || !envelopeTickDispatchJobTypeAllowed("object_validation", true, nil) {
		t.Fatal("expanded allowlist decision is wrong")
	}
	if !envelopeTickDispatchJobTypeAllowed("custom", false, map[string]struct{}{"custom": {}}) {
		t.Fatal("extra allowlist entry was ignored")
	}
	if envelopeTickDispatchCommaSeparatedSet(" , ") != nil || envelopeTickDispatchAllowlistExtraFromEnv(nil) != nil || envelopeTickDispatchDenyExtraFromEnv(nil) != nil {
		t.Fatal("empty comma-separated sets were not nil")
	}
}
