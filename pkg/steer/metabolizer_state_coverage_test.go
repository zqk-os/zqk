package steer

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/events"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newTestMetabolizer(t *testing.T) (*Metabolizer, string) {
	t.Helper()
	tmpDir := t.TempDir()
	return NewMetabolizer(tmpDir, nil, nil), tmpDir
}

func TestMetabolizer_DefaultDependenciesAndStatePathFallback(t *testing.T) {
	t.Parallel()

	m, tmpDir := newTestMetabolizer(t)
	if m.registry == nil {
		t.Fatal("expected NewMetabolizer to initialize default registry when nil")
	}
	if m.bus == nil {
		t.Fatal("expected NewMetabolizer to initialize default event bus when nil")
	}

	wantPath := filepath.Join(tmpDir, paths.ProjectDataDir, "steer", "state.json")
	if got := m.StatePath(); got != wantPath {
		t.Fatalf("StatePath() = %q, want %q", got, wantPath)
	}

	emptyRoot := &Metabolizer{}
	if got := emptyRoot.StatePath(); !strings.HasSuffix(got, filepath.Join(paths.ProjectDataDir, "steer", "state.json")) {
		t.Fatalf("StatePath() with empty projectRoot = %q, expected steer/state.json suffix", got)
	}
}

func TestMetabolizer_LoadStateRoundTripAndErrors(t *testing.T) {
	t.Parallel()

	m, _ := newTestMetabolizer(t)

	// 1. Missing state file returns error
	if _, err := m.LoadState(); err == nil {
		t.Fatal("expected LoadState to fail when state file does not exist")
	}

	// 2. Round-trip after Metabolize persists and loads cleanly
	ctx := context.Background()
	outcome, err := m.Metabolize(ctx, "increase security and stability")
	if err != nil {
		t.Fatalf("Metabolize failed: %v", err)
	}
	st, err := m.LoadState()
	if err != nil {
		t.Fatalf("LoadState after Metabolize failed: %v", err)
	}
	if st.LastIntent != "increase security and stability" {
		t.Fatalf("LastIntent = %q, want %q", st.LastIntent, "increase security and stability")
	}
	if len(st.Adjustments) != len(outcome.Adjustments) {
		t.Fatalf("Adjustments len = %d, want %d", len(st.Adjustments), len(outcome.Adjustments))
	}

	// 3. Round-trip after Reset persists clean reset state
	if _, err := m.Reset(ctx); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	resetState, err := m.LoadState()
	if err != nil {
		t.Fatalf("LoadState after Reset failed: %v", err)
	}
	if resetState.LastIntent != "reset" {
		t.Fatalf("LastIntent after Reset = %q, want %q", resetState.LastIntent, "reset")
	}

	// 4. Corrupt JSON returns unmarshal error
	if err := fileutil.WriteFile(m.StatePath(), []byte("{corrupt json"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile corrupt state failed: %v", err)
	}
	if _, err := m.LoadState(); err == nil {
		t.Fatal("expected LoadState to fail on corrupt JSON")
	}
}

func TestMetabolizer_SaveStateUnwritableDirectoryError(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	// Place a regular file where .zqk directory should be so MkdirAll fails deterministically.
	blocker := filepath.Join(tmpDir, paths.ProjectDataDir)
	if err := fileutil.WriteFile(blocker, []byte("not-a-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile blocker failed: %v", err)
	}

	m := NewMetabolizer(tmpDir, nil, nil)
	if _, err := m.Metabolize(context.Background(), "boost velocity"); err == nil {
		t.Fatal("expected Metabolize to fail when state directory cannot be created")
	}
	if _, err := m.Reset(context.Background()); err == nil {
		t.Fatal("expected Reset to fail when state directory cannot be created")
	}
}

func TestMetabolizer_PublishErrorPropagates(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	bus := events.NewTopicBus(4)
	pubErr := errors.New("subscriber rejected steering event")
	bus.Subscribe(EventSteeringApplied, func(context.Context, string, any) error {
		return pubErr
	})

	m := NewMetabolizer(tmpDir, nil, bus)
	if _, err := m.Metabolize(context.Background(), "boost security"); !errors.Is(err, pubErr) {
		t.Fatalf("expected Metabolize to propagate publish error %v, got %v", pubErr, err)
	}
	if _, err := m.Reset(context.Background()); !errors.Is(err, pubErr) {
		t.Fatalf("expected Reset to propagate publish error %v, got %v", pubErr, err)
	}
}
