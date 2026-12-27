package system

import (
	"bytes"
	stdcontext "context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
)

// cov85VPC builds a progress context around a real, never-started AsyncValidator for a temp project.
// enqueued objects are named G-COV85-<n>; the first `completed` of them have progress recorded.
func cov85VPC(t *testing.T, enqueued, completed int) (*ValidationProgressContext, *bytes.Buffer) {
	t.Helper()
	root := newSystemWave2TempRoot(t)
	t.Cleanup(func() { validation.StopSharedValidationCacheForTest(root) })
	cmd, out := newSystemWave2CmdOut(t, root, "json", nil)
	drain := make(chan struct{})
	close(drain)

	vpc := &ValidationProgressContext{
		Cmd:                cmd,
		Ctx:                cli.ContextForProjectAndProfile(root, "test"),
		ProjectRoot:        root,
		Validator:          validation.NewAsyncValidator(stdcontext.Background(), root, 1, time.Minute),
		Metrics:            validation.NewValidationMetrics(),
		Logger:             logging.GetLoggerFromProfile(systemProfileSystem),
		TotalTasks:         enqueued,
		Completed:          completed,
		Timeout:            time.Second,
		ValidationStart:    time.Now(),
		LastProgressTime:   time.Now(),
		OperationID:        "op-cov85",
		CompletedObjectIDs: map[string]bool{},
		FailedObjectIDs:    map[string]string{},
		EnqueuedObjectIDs:  map[string]bool{},
		CachedCheckResults: map[string]CheckResult{},
		DrainDone:          drain,
		StorageProvider:    &systemWave2FuncStorage{},
	}
	for i := range enqueued {
		id := fmt.Sprintf("G-COV85-%d", i)
		vpc.EnqueuedObjectIDs[id] = true
		if i < completed {
			vpc.CompletedObjectIDs[id] = true
		}
	}
	return vpc, out
}

// cov85RequireCheckExit asserts err is the completed-check outcome with the given exit code.
func cov85RequireCheckExit(t *testing.T, step string, err error, exitCode int) {
	t.Helper()
	var sc *SystemCheckError
	if !errors.As(err, &sc) || sc.ExitCodeVal != exitCode {
		t.Fatalf("%s: want SystemCheckError with exit code %d, got %v", step, exitCode, err)
	}
}

func TestCov85CheckValidationTimeout_FallbackFinalizesWithAllOrMissingObjects(t *testing.T) {
	vpc, out := cov85VPC(t, 2, 2)

	big := &ValidationProgressContext{EnqueuedObjectIDs: make(map[string]bool, 10001)}
	for i := range 10001 {
		big.EnqueuedObjectIDs[fmt.Sprint(i)] = true
	}
	if got := calculateFallbackTimeout(big, 0); got != 15*time.Second {
		t.Fatalf("fallback timeout for >10000 objects = %v", got)
	}

	justEmptied := time.Now()
	vpc.QueueEmptySince = &justEmptied
	if done, err := handleFallbackTimeout(vpc); done || err != nil {
		t.Fatalf("queue empty for less than the fallback timeout = (%v, %v)", done, err)
	}

	longAgo := time.Now().Add(-time.Minute)
	vpc.QueueEmptySince = &longAgo
	done, err := handleFallbackTimeout(vpc)
	if !done {
		t.Fatal("fully accounted fallback must finish the run")
	}
	if err != nil {
		t.Fatalf("fallback with stateless objects reports only Tier 3 informational findings and must exit 0, got %v", err)
	}
	if s := out.String(); !strings.Contains(s, "G-COV85-0") || !strings.Contains(s, "G-COV85-1") {
		t.Fatalf("fallback completion must output every enqueued object, got %q", s)
	}

	missing, missingOut := cov85VPC(t, 3, 1)
	if err := finalizeFallbackTimeoutCompletion(missing, false, time.Minute, 1, 0, 1, 0); err != nil {
		t.Fatalf("fallback with unaccounted objects reports only Tier 3 informational misses and must exit 0, got %v", err)
	}
	if s := missingOut.String(); !strings.Contains(s, "G-COV85-2") {
		t.Fatalf("unaccounted objects must still be reported, got %q", s)
	}

	if err := handleValidationTimeout(missing, stdcontext.Background()); err == nil || !strings.Contains(err.Error(), "validation timeout: 1/3 completed") {
		t.Fatalf("timeout with profiled context and storage = %v", err)
	}
}

func TestCov85CheckValidationCompletion_HandleCompletionReportsFailuresAndSnapshots(t *testing.T) {
	vpc, out := cov85VPC(t, 3, 1)
	vpc.CachedCheckResults["G-COV85-1"] = CheckResult{ObjectID: "G-COV85-1", ObjectKind: objects.KindGoal}
	vpc.Failed = 1
	vpc.FailedObjectIDs["G-COV85-2"] = "Missing CAS file for object"

	cov85RequireCheckExit(t, "completion with a missing CAS file", handleValidationCompletion(vpc), 2)
	s := out.String()
	for _, want := range []string{"Validation completed: 3/3 objects (2 succeeded, 1 failed)", "Aggregating validation layers", "G-COV85-1", "Missing CAS file"} {
		if !strings.Contains(s, want) {
			t.Fatalf("completion output missing %q:\n%s", want, s)
		}
	}
	if !vpc.SuppressProgress {
		t.Fatal("completion trailer must suppress further progress lines")
	}

	cases := []struct{ msg, category string }{
		{"", "validation_error"},
		{"validation timeout after 30s", "validation_timeout"},
		{"open x: no such file or directory", "integrity"},
	}
	for _, tc := range cases {
		if got := wave5BuildValidationFailureIssue(tc.msg); got.Category != tc.category || got.Message == "" {
			t.Fatalf("failure issue for %q = %+v", tc.msg, got)
		}
	}
}

func TestCov85CheckValidationCompletion_CheckCompletionQueueStates(t *testing.T) {
	vpc, vpcOut := cov85VPC(t, 2, 2)
	if done, err := checkCompletion(vpc, 5); done || err != nil {
		t.Fatalf("non-empty queue = (%v, %v)", done, err)
	}
	if vpcOut.Len() != 0 {
		t.Fatalf("non-empty queue must not emit output, got %q", vpcOut.String())
	}
	vpc.ForceComplete = true
	done, err := checkCompletion(vpc, 0)
	if !done {
		t.Fatal("force-complete with empty queue must finish")
	}
	cov85RequireCheckExit(t, "force-complete", err, 4)

	tolerated, toleratedOut := cov85VPC(t, 300, 299)
	done, err = checkCompletion(tolerated, 0)
	if !done {
		t.Fatal("one missing object of 300 is within tolerance and must finish")
	}
	if err != nil {
		t.Fatalf("tolerated completion reports only a Tier 3 informational miss and must exit 0, got %v", err)
	}
	if toleratedOut.Len() == 0 {
		t.Fatal("tolerated completion must emit final results")
	}

	stalled, stalledOut := cov85VPC(t, 10, 5)
	stalled.LastProgressTime = time.Now().Add(-time.Minute)
	done, err = checkCompletion(stalled, 0)
	if !done {
		t.Fatal("stopped validator with stale progress must finish")
	}
	if err != nil {
		t.Fatalf("stalled completion reports only Tier 3 informational misses and must exit 0, got %v", err)
	}
	if s := stalledOut.String(); !strings.Contains(s, "G-COV85-9") {
		t.Fatalf("stalled completion must report objects without state, got %q", s)
	}

	waiting, waitingOut := cov85VPC(t, 10, 1)
	if done, err := checkCompletion(waiting, 0); done || err != nil {
		t.Fatalf("mostly unaccounted objects with fresh progress must keep waiting = (%v, %v)", done, err)
	}
	if waitingOut.Len() != 0 {
		t.Fatalf("waiting completion must not emit output, got %q", waitingOut.String())
	}
	if waiting.QueueEmptySince == nil {
		t.Fatal("empty queue must start fallback tracking")
	}
}
