package breeding

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/events"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type breedListCtx = storage.StorageContext

type boundaryBreedStore struct {
	storage.NoopObjectStorage
	mu        sync.Mutex
	onList    func(callIdx int, filter storage.ListFilter) (*storage.QueryResult, error)
	listCalls int
	created   []map[string]any
	createErr error
}

func (s *boundaryBreedStore) List(_ context.Context, _ *storage.SecurityContext, _ *breedListCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	s.mu.Lock()
	idx := s.listCalls
	s.listCalls++
	fn := s.onList
	s.mu.Unlock()
	if fn != nil {
		return fn(idx, filter)
	}
	return nil, nil
}

func (s *boundaryBreedStore) Create(_ context.Context, _ *storage.SecurityContext, obj map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.createErr != nil {
		return s.createErr
	}
	s.created = append(s.created, obj)
	return nil
}

func (s *boundaryBreedStore) listCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listCalls
}

func TestEngineBreed_ValidationAndContextBoundaries(t *testing.T) {
	t.Parallel()

	store := &boundaryBreedStore{}

	for _, threshold := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		eng := NewEngine(store, stubMutator{}, threshold)
		err := eng.Breed(context.Background())
		if err == nil || !strings.Contains(err.Error(), "invalid fitness threshold") {
			t.Fatalf("threshold %v: got err=%v, want invalid fitness threshold", threshold, err)
		}
	}

	// Nil context defaults to background and tolerates a nil QueryResult from store.List.
	nilResultStore := &boundaryBreedStore{
		onList: func(_ int, _ storage.ListFilter) (*storage.QueryResult, error) {
			return nil, nil
		},
	}
	var nilCtx context.Context
	if err := NewEngine(nilResultStore, stubMutator{}, 0.7).Breed(nilCtx); err != nil {
		t.Fatalf("Breed with nil context and nil query result: %v", err)
	}
	if nilResultStore.listCount() != 1 {
		t.Fatalf("expected 1 list call, got %d", nilResultStore.listCount())
	}

	// Pre-cancelled context fails immediately before hitting store.List.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	unusedStore := &boundaryBreedStore{}
	if err := NewEngine(unusedStore, stubMutator{}, 0.7).Breed(cancelledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if unusedStore.listCount() != 0 {
		t.Fatalf("expected 0 list calls on pre-cancelled context, got %d", unusedStore.listCount())
	}

	// Context cancelled mid-iteration terminates the loop and returns context.Canceled.
	loopCtx, loopCancel := context.WithCancel(context.Background())
	defer loopCancel()
	midCancelStore := &boundaryBreedStore{
		onList: func(callIdx int, _ storage.ListFilter) (*storage.QueryResult, error) {
			if callIdx == 0 {
				return &storage.QueryResult{
					Objects: []map[string]any{
						{objects.FieldKeyID: "SKL-FIRST"},
						{objects.FieldKeyID: "SKL-SECOND"},
					},
				}, nil
			}
			loopCancel()
			return &storage.QueryResult{}, nil
		},
	}
	if err := NewEngine(midCancelStore, stubMutator{}, 0.7).Breed(loopCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected mid-loop context.Canceled, got %v", err)
	}
	if midCancelStore.listCount() != 2 {
		t.Fatalf("expected loop to stop after second list call, got %d", midCancelStore.listCount())
	}
}

func TestEngineBreed_NilEntriesFitnessSelectionAndNilMutator(t *testing.T) {
	t.Parallel()

	var capturedFeedback []string
	mutator := &recordingMutator{
		outPath: "skills/mutated.md",
		onMutate: func(_ string, feedback []string) {
			capturedFeedback = append([]string(nil), feedback...)
		},
	}

	store := &boundaryBreedStore{
		onList: func(_ int, filter storage.ListFilter) (*storage.QueryResult, error) {
			switch filter.Kind {
			case objects.KindAgentSkill:
				return &storage.QueryResult{
					Objects: []map[string]any{
						nil,
						{objects.FieldKeyID: "   "},
						{
							objects.FieldKeyID:       "SKL-TARGET",
							objects.FieldKeyFilePath: "skills/orig.md",
							objects.FieldKeyProvider: "community",
						},
					},
				}, nil
			case objects.MaturationReport:
				return &storage.QueryResult{
					Objects: []map[string]any{
						nil,
						{objects.FieldKeyFitnessScore: math.NaN()},
						{objects.FieldKeyFitnessScore: math.Inf(1)},
						{objects.FieldKeyFitnessScore: 0.65},
						{objects.FieldKeyFitnessScore: 0.25},
					},
				}, nil
			case objects.KindMetricsFeedback:
				return &storage.QueryResult{
					Objects: []map[string]any{
						nil,
						{objects.FieldKeyAnalysis: "reduce redundant tool calls"},
					},
				}, nil
			default:
				return &storage.QueryResult{}, nil
			}
		},
	}

	eng := NewEngine(store, mutator, 0.5)
	if err := eng.Breed(context.Background()); err != nil {
		t.Fatalf("Breed failed: %v", err)
	}
	if len(store.created) != 1 {
		t.Fatalf("expected 1 created mutated skill, got %d", len(store.created))
	}
	if len(capturedFeedback) != 2 || !strings.Contains(capturedFeedback[0], "0.250000") || capturedFeedback[1] != "reduce redundant tool calls" {
		t.Fatalf("unexpected feedback passed to mutator: %#v", capturedFeedback)
	}

	// Nil mutator triggers forkAndMutate guard without failing the overall Breed sweep.
	nilMutatorStore := &boundaryBreedStore{
		onList: store.onList,
	}
	engNoMutator := NewEngine(nilMutatorStore, nil, 0.5)
	if err := engNoMutator.Breed(context.Background()); err != nil {
		t.Fatalf("Breed with nil mutator should log and continue, got %v", err)
	}
	if len(nilMutatorStore.created) != 0 {
		t.Fatalf("expected 0 created skills when mutator is nil, got %d", len(nilMutatorStore.created))
	}

	// Direct forkAndMutate error check confirms explicit guard message.
	err := engNoMutator.forkAndMutate(context.Background(), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:       "SKL-TARGET",
		objects.FieldKeyFilePath: "skills/orig.md",
	}, []string{"low score"})
	if err == nil || !strings.Contains(err.Error(), "mutation provider is nil") {
		t.Fatalf("expected nil mutator error, got %v", err)
	}
}

type recordingMutator struct {
	outPath  string
	onMutate func(originalPath string, feedback []string)
}

func (m *recordingMutator) MutateSkill(_ context.Context, originalPath string, feedback []string) (string, error) {
	if m.onMutate != nil {
		m.onMutate(originalPath, feedback)
	}
	return m.outPath, nil
}

func TestListenerStart_NilContextChannelCloseAndBreedError(t *testing.T) {
	t.Parallel()

	// Nil context falls back to background and channel close exits the worker cleanly.
	closedChRouter := events.NewRouter()
	closedChListener := NewListener(closedChRouter, NewEngine(&boundaryBreedStore{}, stubMutator{}, 0.5))
	var nilCtx context.Context
	closedChListener.Start(nilCtx)
	close(closedChListener.ch)

	// Ambient maturation event triggers Engine.Breed and logs errors without crashing.
	breedErrHit := make(chan struct{}, 1)
	failingStore := &boundaryBreedStore{
		onList: func(_ int, _ storage.ListFilter) (*storage.QueryResult, error) {
			select {
			case breedErrHit <- struct{}{}:
			default:
			}
			return nil, errors.New("simulated storage list failure")
		},
	}
	router := events.NewRouter()
	listener := NewListener(router, NewEngine(failingStore, stubMutator{}, 0.5))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	listener.Start(ctx)
	router.Publish(events.Shape{
		Type:     events.EventTypeObjectMutated,
		Kind:     objects.MaturationReport,
		TargetID: "MAT-ERR-PROBE",
	})

	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-breedErrHit:
	case <-timer.C:
		t.Fatal("timed out waiting for listener to invoke Breed on maturation report")
	}
}

func TestLLMSkillMutator_ErrorAndFallbackBoundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	origFile := filepath.Join(tmpDir, "SKILL.md")
	if err := fileutil.WriteFile(origFile, []byte("# Skill\nOriginal instructions.\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write original skill: %v", err)
	}

	// Missing source file returns a wrapped read error.
	mutator := NewLLMSkillMutator(nil)
	missingPath := filepath.Join(tmpDir, "missing-skill.md")
	if _, err := mutator.MutateSkill(context.Background(), missingPath, []string{"missing"}); err == nil || !strings.Contains(err.Error(), "read original skill") {
		t.Fatalf("expected read original skill error, got %v", err)
	}

	// Nil context defaults to background and LLM failure/blank response falls back deterministically.
	for name, client := range map[string]*mockLLMClient{
		"llm-error": {err: errors.New("upstream unavailable")},
		"llm-blank": {response: "   \n\t  "},
	} {
		m := NewLLMSkillMutator(client)
		var nilCtx context.Context
		newPath, err := m.MutateSkill(nilCtx, origFile, []string{"improve determinism"})
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", name, err)
		}
		data, readErr := fileutil.ReadFile(newPath)
		if readErr != nil {
			t.Fatalf("%s: read mutated file: %v", name, readErr)
		}
		if !strings.Contains(string(data), "Feedback applied") || !strings.Contains(string(data), "Original instructions.") {
			t.Fatalf("%s: expected deterministic fallback output, got %q", name, string(data))
		}
	}

	// Read-only parent directory surfaces write failure cleanly (non-root environments).
	if os.Geteuid() != 0 {
		roDir := filepath.Join(tmpDir, "readonly")
		if err := fileutil.MkdirAll(roDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir readonly: %v", err)
		}
		roOrig := filepath.Join(roDir, "locked.md")
		if err := fileutil.WriteFile(roOrig, []byte("# Locked\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write locked skill: %v", err)
		}
		if err := fileutil.Chmod(roDir, 0o555); err != nil {
			t.Fatalf("chmod readonly dir: %v", err)
		}
		t.Cleanup(func() {
			if err := fileutil.Chmod(roDir, paths.DirPerm755); err != nil {
				t.Errorf("restore readonly dir permissions: %v", err)
			}
		})

		if _, err := mutator.MutateSkill(context.Background(), roOrig, []string{"fail write"}); err == nil || !strings.Contains(err.Error(), "write mutated skill") {
			t.Fatalf("expected write mutated skill error, got %v", err)
		}
	}
}
