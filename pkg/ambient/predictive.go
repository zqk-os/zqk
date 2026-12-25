package ambient

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// PredictiveTaskSpawner observes the ambient event hub and preemptively spawns tasks.
type PredictiveTaskSpawner struct {
	hub EventHub
}

// NewPredictiveTaskSpawner initializes a new PredictiveTaskSpawner and subscribes it to the hub.
func NewPredictiveTaskSpawner(hub EventHub) *PredictiveTaskSpawner {
	s := &PredictiveTaskSpawner{hub: hub}
	hub.Subscribe(EventTypeFilesystem, s.handleFilesystem)
	return s
}

func (s *PredictiveTaskSpawner) handleFilesystem(ctx context.Context, event Event) error {
	target, op, source, ok := ExtractFilesystemEventPayload(event)
	if !ok {
		return nil
	}

	if source == "fswatcher" && strings.Contains(op, "CREATE") && strings.HasSuffix(target, ".go") && !strings.HasSuffix(target, "_test.go") {
		testFile := strings.TrimSuffix(target, ".go") + "_test.go"

		// Generate test file stub if it doesn't exist
		if _, err := fileutil.Stat(testFile); fileutil.IsNotExist(err) {
			pkgName := filepath.Base(filepath.Dir(target))
			if pkgName == "." || pkgName == "" {
				pkgName = "main" // fallback
			}
			stub := "package " + pkgName + "\n\nimport \"testing\"\n"
			if writeErr := fileutil.WriteFile(testFile, []byte(stub), paths.FilePerm644); writeErr != nil {
				logging.LogSwallowedError(writeErr)
			}
		}

		// Schedule a background code-quality vet
		s.publishPredictiveSessionEvent(ctx, "schedule_vet", target, "Scheduled background code-quality vet for "+target)
	}

	if source == "fswatcher" && strings.Contains(op, "WRITE") && (strings.Contains(target, "priority_plans/") || strings.Contains(target, "backlog_items/") || strings.Contains(target, "backlog/")) {
		s.publishPredictiveSessionEvent(ctx, "stage_convergence_session", target, "Autonomously staged preemptive convergence session for "+target)
	}
	return nil
}

func (s *PredictiveTaskSpawner) publishPredictiveSessionEvent(ctx context.Context, heuristicType, target, description string) {
	if err := s.hub.Publish(ctx, Event{
		Type: EventTypeSession,
		Payload: map[string]any{
			objects.FieldKeySource:      "predictive_spawner",
			"heuristic_type":            heuristicType,
			objects.FieldKeyTargetID:    target,
			objects.FieldKeyDescription: description,
		},
		Timestamp: time.Now(),
	}); err != nil {
		logging.LogSwallowedError(err)
	}
}
