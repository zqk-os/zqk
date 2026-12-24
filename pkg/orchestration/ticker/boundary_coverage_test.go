package ticker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/orchestration"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type failingNthWriter struct {
	failOnCall int
	calls      int
	buf        bytes.Buffer
}

func (w *failingNthWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == w.failOnCall {
		return 0, errors.New("synthetic write failure")
	}
	return w.buf.Write(p)
}

func newTempTickerRoot(t *testing.T) (string, *ActivityTicker) {
	t.Helper()
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(zqkenv.TestRoot().Name(), root)
	return root, NewActivityTicker()
}

func TestActivityTicker_DisplayFailClosedAndFormatting(t *testing.T) {
	t.Run("mkdir blocked by regular file", func(t *testing.T) {
		root, tk := newTempTickerRoot(t)

		blockingFile := filepath.Join(root, paths.ProjectDataDir)
		if err := fileutil.WriteSecureFile(blockingFile, []byte("not-a-directory")); err != nil {
			t.Fatalf("create blocking file: %v", err)
		}

		tk.Tick("alpha", "ws-1")
		tk.Display(5 * time.Second)

		if got := tk.GetStatus(); len(got) != 1 || got[0].Workstream != "ws-1" {
			t.Fatalf("status mutated after mkdir failure: %+v", got)
		}
	})

	t.Run("open blocked by directory at log path", func(t *testing.T) {
		root, tk := newTempTickerRoot(t)

		logAsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, orchestration.LogKeyHiveActivity)
		if err := fileutil.MkdirAll(logAsDir, paths.DirPerm755); err != nil {
			t.Fatalf("create blocking log dir: %v", err)
		}

		tk.Tick("beta", "ws-2")
		tk.Display(3 * time.Second)

		if got := tk.GetStatus(); len(got) != 1 || got[0].Persona != "beta" {
			t.Fatalf("status mutated after open failure: %+v", got)
		}
	})

	t.Run("valid display writes sorted report", func(t *testing.T) {
		root, tk := newTempTickerRoot(t)

		tk.Tick("zeta", "lane-z")
		tk.Tick("alpha", "lane-a")
		tk.Tick("alpha", "lane-a-updated")
		tk.Display(2 * time.Second)

		logPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, orchestration.LogKeyHiveActivity)
		raw, err := fileutil.ReadFile(logPath)
		if err != nil {
			t.Fatalf("read activity log: %v", err)
		}
		text := string(raw)
		idxAlpha := strings.Index(text, "   - alpha: lane-a-updated\n")
		idxZeta := strings.Index(text, "   - zeta: lane-z\n")
		if idxAlpha < 0 || idxZeta < 0 || idxAlpha >= idxZeta {
			t.Fatalf("expected sorted entries in activity log, got:\n%s", text)
		}
		if !strings.Contains(text, "2s") {
			t.Fatalf("expected next update interval in activity log, got:\n%s", text)
		}
	})
}

func TestWriteStatusReport_WriteErrorBranches(t *testing.T) {
	t.Parallel()

	agents := []ActiveAgent{
		{Persona: "architect", Workstream: "design"},
		{Persona: "craftsman", Workstream: "build"},
	}

	cases := []struct {
		name       string
		failOnCall int
	}{
		{name: "header write error", failOnCall: 1},
		{name: "agent line write error", failOnCall: 2},
		{name: "next update write error", failOnCall: 4},
		{name: "all writes succeed", failOnCall: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := &failingNthWriter{failOnCall: tc.failOnCall}
			writeStatusReport(w, agents, 10*time.Second)
			if w.calls != 4 {
				t.Fatalf("write calls = %d, want 4", w.calls)
			}
			if tc.failOnCall == 0 {
				out := w.buf.String()
				if !strings.Contains(out, "   - architect: design\n") || !strings.Contains(out, "   - craftsman: build\n") {
					t.Fatalf("unexpected report output:\n%s", out)
				}
			}
		})
	}
}

func TestActivityTicker_ConcurrentTicksAndHeartbeat(t *testing.T) {
	_, tk := newTempTickerRoot(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		worker := i
		goroutinelabels.NewGoroutine(
			fmt.Sprintf("ticker_worker_%02d", worker),
			"concurrent ticker boundary test worker",
		).WithWaitGroup(&wg).StartSimple(func() {
			persona := fmt.Sprintf("agent-%02d", worker)
			for step := 0; step < 5; step++ {
				if ctx.Err() != nil {
					return
				}
				tk.Tick(persona, fmt.Sprintf("step-%d", step))
				if len(tk.GetStatus()) == 0 {
					return
				}
			}
		})
	}

	heartbeatDone := make(chan struct{})
	goroutinelabels.NewGoroutine(
		"ticker_heartbeat_test",
		"run heartbeat during concurrent ticker test",
	).StartSimple(func() {
		defer close(heartbeatDone)
		tk.RunHeartbeat(ctx, 10*time.Millisecond)
	})

	wg.Wait()
	cancel()

	select {
	case <-heartbeatDone:
	case <-time.After(2 * time.Second):
		t.Fatal("RunHeartbeat did not exit on context cancellation")
	}

	status := tk.GetStatus()
	if len(status) != 4 {
		t.Fatalf("expected 4 active agents, got %d (%+v)", len(status), status)
	}
	for i := 0; i < 4; i++ {
		wantPersona := fmt.Sprintf("agent-%02d", i)
		if status[i].Persona != wantPersona || status[i].Workstream != "step-4" {
			t.Fatalf("status[%d] = %+v, want persona=%s workstream=step-4", i, status[i], wantPersona)
		}
	}
}
