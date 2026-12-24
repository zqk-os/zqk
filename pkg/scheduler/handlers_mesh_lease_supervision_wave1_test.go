package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave1StorageCtx = *pkgctx.StorageContext

type wave1LeaseStorageStub struct {
	storagepkg.NoopObjectStorage
	mu        sync.Mutex
	listObjs  []map[string]any
	listErr   error
	readMap   map[string]map[string]any
	readErrs  map[string]error
	updateErr map[string]error
	updated   map[string]map[string]any
}

func newWave1LeaseStub() *wave1LeaseStorageStub {
	return &wave1LeaseStorageStub{
		readMap:   make(map[string]map[string]any),
		readErrs:  make(map[string]error),
		updateErr: make(map[string]error),
		updated:   make(map[string]map[string]any),
	}
}

//nolint:gocritic // Interface requires value semantics for ListFilter.
func (s *wave1LeaseStorageStub) List(_ context.Context, _ *pkgctx.SecurityContext, _ wave1StorageCtx, _ storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listErr != nil {
		return nil, s.listErr
	}
	return &storagepkg.QueryResult{Objects: s.listObjs}, nil
}

func (s *wave1LeaseStorageStub) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err, ok := s.readErrs[id]; ok {
		return nil, err
	}
	if obj, ok := s.readMap[id]; ok {
		return obj, nil
	}
	return nil, storagepkg.ErrObjectNotFound
}

func (s *wave1LeaseStorageStub) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, obj map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err, ok := s.updateErr[id]; ok {
		return err
	}
	copied := make(map[string]any, len(obj))
	for k, v := range obj {
		copied[k] = v
	}
	s.updated[id] = copied
	return nil
}

type wave1LeaseTestEnv struct {
	root        string
	consumerDir string
	logger      logging.Logger
	stub        *wave1LeaseStorageStub
	handler     *MeshLeaseSupervisionHandler
	job         *ScheduledJob
}

func newWave1LeaseEnv(t *testing.T, jobID string) *wave1LeaseTestEnv {
	t.Helper()
	t.Cleanup(func() {
		leaseSupervisionMutex.Lock()
		cmds := make([]*exec.Cmd, 0, len(activeLeaseSubprocesses))
		for id, cmd := range activeLeaseSubprocesses {
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
			delete(activeLeaseSubprocesses, id)
		}
		leaseSupervisionMutex.Unlock()

		for _, cmd := range cmds {
			if cmd.Process != nil {
				if err := cmd.Process.Kill(); err != nil {
					t.Logf("cleanup kill process: %v", err)
				}
			}
		}
	})
	root := t.TempDir()
	consumerDir := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	stub := newWave1LeaseStub()
	return &wave1LeaseTestEnv{
		root:        root,
		consumerDir: consumerDir,
		logger:      logger,
		stub:        stub,
		handler:     NewMeshLeaseSupervisionHandler(stub, root, logger).(*MeshLeaseSupervisionHandler),
		job:         &ScheduledJob{ID: jobID},
	}
}

func wave1WriteLeaseScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := fileutil.WriteFile(p, []byte(body), paths.DirPerm755); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
	return p
}

func TestWave1_MeshLease_GetFloatConversions(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want float64
	}{
		{name: "float64", in: float64(42.5), want: 42.5},
		{name: "float32", in: float32(7.5), want: 7.5},
		{name: "int", in: int(13), want: 13},
		{name: "int64", in: int64(99), want: 99},
		{name: "string_zero", in: "123", want: 0},
		{name: "nil_zero", in: nil, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := getFloat(tc.in); got != tc.want {
				t.Fatalf("getFloat(%#v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestWave1_MeshLease_ExecuteListAndStatusFilters(t *testing.T) {
	t.Run("list_error_fails_closed", func(t *testing.T) {
		env := newWave1LeaseEnv(t, "SCH-wave1-lease-list-err")
		env.stub.listErr = errors.New("storage list unavailable")
		if err := env.handler.Execute(context.Background(), env.job); err == nil {
			t.Fatal("expected Execute to fail when storage.List fails")
		}
	})

	t.Run("overlay_non_active_skipped_and_read_error_fallback", func(t *testing.T) {
		env := newWave1LeaseEnv(t, "SCH-wave1-lease-overlay")
		env.stub.listObjs = []map[string]any{
			{
				objects.FieldKeyID:                "LEASE-overlay-inactive",
				objects.FieldKeyStatus:            objects.ObjectStatusActive,
				objects.FieldKeyConsumerKernelRef: "REM-1",
			},
			{
				objects.FieldKeyID:                "LEASE-read-err-active",
				objects.FieldKeyStatus:            objects.ObjectStatusActive,
				objects.FieldKeyConsumerKernelRef: "REM-missing",
			},
		}
		env.stub.readMap["LEASE-overlay-inactive"] = map[string]any{
			objects.FieldKeyID:     "LEASE-overlay-inactive",
			objects.FieldKeyStatus: objects.ObjectStatusCompleted,
		}
		env.stub.readErrs["LEASE-read-err-active"] = errors.New("transient overlay read error")

		ctx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSystemSecurityContext())
		if err := env.handler.Execute(ctx, env.job); err != nil {
			t.Fatalf("unexpected Execute error: %v", err)
		}
		if len(env.stub.updated) != 0 {
			t.Fatalf("expected no updates, got %d", len(env.stub.updated))
		}
	})
}

func TestWave1_MeshLease_ExecuteRevocationPaths(t *testing.T) {
	t.Run("string_and_non_string_revoked_at_archived", func(t *testing.T) {
		env := newWave1LeaseEnv(t, "SCH-wave1-lease-revoke-ok")
		env.stub.listObjs = []map[string]any{
			{
				objects.FieldKeyID:        "LEASE-rev-str",
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyRevokedAt: "2026-12-23T00:00:00Z",
			},
			{
				objects.FieldKeyID:        "LEASE-rev-int",
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyRevokedAt: int64(1700000000),
			},
		}
		env.stub.readMap["LEASE-rev-str"] = env.stub.listObjs[0]
		env.stub.readMap["LEASE-rev-int"] = env.stub.listObjs[1]

		if err := env.handler.Execute(context.Background(), env.job); err != nil {
			t.Fatalf("unexpected Execute error: %v", err)
		}
		for _, id := range []string{"LEASE-rev-str", "LEASE-rev-int"} {
			upd, ok := env.stub.updated[id]
			if !ok || upd[objects.FieldKeyStatus] != objects.ObjectStatusArchived {
				t.Fatalf("expected lease %s archived, got %+v", id, upd)
			}
		}
	})

	t.Run("revocation_update_error_fails_closed", func(t *testing.T) {
		env := newWave1LeaseEnv(t, "SCH-wave1-lease-revoke-err")
		env.stub.listObjs = []map[string]any{
			{
				objects.FieldKeyID:        "LEASE-rev-fail",
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyRevokedAt: "2026-12-23T00:00:00Z",
			},
		}
		env.stub.readMap["LEASE-rev-fail"] = env.stub.listObjs[0]
		env.stub.updateErr["LEASE-rev-fail"] = errors.New("update archived failed")

		err := env.handler.Execute(context.Background(), env.job)
		if err == nil || !strings.Contains(err.Error(), "archived") {
			t.Fatalf("expected archived update error, got %v", err)
		}
	})
}

func TestWave1_MeshLease_ExecuteQuotaPaths(t *testing.T) {
	t.Run("quota_exhausted_completed_and_perpetual_spawns", func(t *testing.T) {
		env := newWave1LeaseEnv(t, "SCH-wave1-lease-quota-ok")
		script := wave1WriteLeaseScript(t, t.TempDir(), "sleep_stub.sh", "#!/bin/sh\nsleep 30\n")
		t.Setenv("ZQK_SCHEDULER_DAEMON_BIN", script)

		env.stub.listObjs = []map[string]any{
			{
				objects.FieldKeyID:            "LEASE-exhausted",
				objects.FieldKeyStatus:        objects.ObjectStatusActive,
				objects.FieldKeyTermType:      "invocations",
				objects.FieldKeyMaxUnits:      int(5),
				objects.FieldKeyConsumedUnits: int(5),
			},
			{
				objects.FieldKeyID:                "LEASE-perpetual",
				objects.FieldKeyStatus:            objects.ObjectStatusActive,
				objects.FieldKeyTermType:          "perpetual",
				objects.FieldKeyMaxUnits:          float64(1),
				objects.FieldKeyConsumedUnits:     float64(999),
				objects.FieldKeyConsumerKernelRef: "REM-perp",
			},
		}
		env.stub.readMap["LEASE-exhausted"] = env.stub.listObjs[0]
		env.stub.readMap["LEASE-perpetual"] = env.stub.listObjs[1]
		env.stub.readMap["REM-perp"] = map[string]any{
			objects.FieldKeyID:       "REM-perp",
			objects.FieldKeyEndpoint: fmt.Sprintf("file://%s", env.consumerDir),
		}

		if err := env.handler.Execute(context.Background(), env.job); err != nil {
			t.Fatalf("unexpected Execute error: %v", err)
		}
		upd, ok := env.stub.updated["LEASE-exhausted"]
		if !ok || upd[objects.FieldKeyStatus] != objects.ObjectStatusCompleted {
			t.Fatalf("expected exhausted lease completed, got %+v", upd)
		}

		leaseSupervisionMutex.Lock()
		_, running := activeLeaseSubprocesses["LEASE-perpetual"]
		leaseSupervisionMutex.Unlock()
		if !running {
			t.Fatal("expected perpetual lease subprocess to be running")
		}
	})

	t.Run("quota_update_error_fails_closed", func(t *testing.T) {
		env := newWave1LeaseEnv(t, "SCH-wave1-lease-quota-err")
		env.stub.listObjs = []map[string]any{
			{
				objects.FieldKeyID:            "LEASE-quota-err",
				objects.FieldKeyStatus:        objects.ObjectStatusActive,
				objects.FieldKeyTermType:      "invocations",
				objects.FieldKeyMaxUnits:      float64(2),
				objects.FieldKeyConsumedUnits: float64(3),
			},
		}
		env.stub.readMap["LEASE-quota-err"] = env.stub.listObjs[0]
		env.stub.updateErr["LEASE-quota-err"] = errors.New("update complete failed")

		err := env.handler.Execute(context.Background(), env.job)
		if err == nil || !strings.Contains(err.Error(), "complete") {
			t.Fatalf("expected complete update error, got %v", err)
		}
	})
}

func TestWave1_MeshLease_EnsureSubprocessLifecycleAndErrors(t *testing.T) {
	env := newWave1LeaseEnv(t, "SCH-wave1-lease-ensure")
	env.stub.readMap["REM-ok"] = map[string]any{
		objects.FieldKeyID:       "REM-ok",
		objects.FieldKeyEndpoint: fmt.Sprintf("file://%s", env.consumerDir),
	}
	env.stub.readMap["REM-http"] = map[string]any{
		objects.FieldKeyID:       "REM-http",
		objects.FieldKeyEndpoint: "https://example.invalid/kernel",
	}
	env.stub.readMap["REM-nodir"] = map[string]any{
		objects.FieldKeyID:       "REM-nodir",
		objects.FieldKeyEndpoint: fmt.Sprintf("file://%s", filepath.Join(t.TempDir(), "does-not-exist")),
	}
	ctx := context.Background()

	if err := env.handler.ensureSubprocess(ctx, "L-err-read", "REM-unknown"); err == nil {
		t.Fatal("expected error reading missing consumer kernel")
	}
	if err := env.handler.ensureSubprocess(ctx, "L-err-http", "REM-http"); err == nil {
		t.Fatal("expected error for non-file endpoint")
	}
	if err := env.handler.ensureSubprocess(ctx, "L-err-nodir", "REM-nodir"); err == nil {
		t.Fatal("expected error for nonexistent consumer directory")
	}

	t.Setenv("ZQK_SCHEDULER_DAEMON_BIN", filepath.Join(t.TempDir(), "missing-bin"))
	if err := env.handler.ensureSubprocess(ctx, "L-err-start", "REM-ok"); err == nil {
		t.Fatal("expected error when daemon binary cannot start")
	}

	sleepScript := wave1WriteLeaseScript(t, t.TempDir(), "sleep_ok.sh", "#!/bin/sh\nsleep 30\n")
	t.Setenv("ZQK_SCHEDULER_DAEMON_BIN", sleepScript)
	t.Setenv("ZQK_PROJECT_ROOT", env.root)
	t.Setenv("ZQK_PROFILE", "dev")

	leaseSupervisionMutex.Lock()
	activeLeaseSubprocesses["L-live"] = &exec.Cmd{}
	leaseSupervisionMutex.Unlock()

	if err := env.handler.ensureSubprocess(ctx, "L-live", "REM-ok"); err != nil {
		t.Fatalf("expected live subprocess spawn to succeed, got %v", err)
	}
	if err := env.handler.ensureSubprocess(ctx, "L-live", "REM-ok"); err != nil {
		t.Fatalf("expected reuse of running subprocess, got %v", err)
	}
}

func TestWave1_MeshLease_SubprocessExitAndReapStale(t *testing.T) {
	env := newWave1LeaseEnv(t, "SCH-wave1-lease-reap")
	env.stub.readMap["REM-exit"] = map[string]any{
		objects.FieldKeyID:       "REM-exit",
		objects.FieldKeyEndpoint: fmt.Sprintf("file://%s", env.consumerDir),
	}

	failScript := wave1WriteLeaseScript(t, t.TempDir(), "exit_fail.sh", "#!/bin/sh\nexit 1\n")
	t.Setenv("ZQK_SCHEDULER_DAEMON_BIN", failScript)
	if err := env.handler.ensureSubprocess(context.Background(), "L-fast-exit", "REM-exit"); err != nil {
		t.Fatalf("expected fast-exit script to start, got %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		leaseSupervisionMutex.Lock()
		_, stillPresent := activeLeaseSubprocesses["L-fast-exit"]
		leaseSupervisionMutex.Unlock()
		if !stillPresent {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	sleepScript := wave1WriteLeaseScript(t, t.TempDir(), "sleep_reap.sh", "#!/bin/sh\nsleep 30\n")
	t.Setenv("ZQK_SCHEDULER_DAEMON_BIN", sleepScript)
	if err := env.handler.ensureSubprocess(context.Background(), "L-keep", "REM-exit"); err != nil {
		t.Fatalf("spawn L-keep: %v", err)
	}
	if err := env.handler.ensureSubprocess(context.Background(), "L-stale-live", "REM-exit"); err != nil {
		t.Fatalf("spawn L-stale-live: %v", err)
	}

	exitedCmd := testkit.ManagedCommand(t, t.Context(), "/bin/sh", "-c", "exit 0")
	if err := exitedCmd.Run(); err != nil {
		t.Fatalf("run exited helper cmd: %v", err)
	}

	leaseSupervisionMutex.Lock()
	activeLeaseSubprocesses["L-stale-dead"] = exitedCmd
	activeLeaseSubprocesses["L-stale-nil"] = &exec.Cmd{}
	leaseSupervisionMutex.Unlock()

	env.handler.reapStaleSubprocesses(map[string]bool{"L-keep": true})

	leaseSupervisionMutex.Lock()
	_, keepExists := activeLeaseSubprocesses["L-keep"]
	_, liveStaleExists := activeLeaseSubprocesses["L-stale-live"]
	_, deadStaleExists := activeLeaseSubprocesses["L-stale-dead"]
	_, nilStaleExists := activeLeaseSubprocesses["L-stale-nil"]
	leaseSupervisionMutex.Unlock()

	if !keepExists || liveStaleExists || deadStaleExists || nilStaleExists {
		t.Fatalf("unexpected post-reap state: keep=%v liveStale=%v deadStale=%v nilStale=%v",
			keepExists, liveStaleExists, deadStaleExists, nilStaleExists)
	}
}
