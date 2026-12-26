package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

type releaseRoutingStorage struct {
	storagepkg.NoopObjectStorage
	objects map[string]map[string]any
	updates map[string]map[string]any
	readErr error
}

func (s *releaseRoutingStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	obj, ok := s.objects[id]
	if !ok {
		return nil, errors.New("object not found: " + id)
	}
	return obj, nil
}

func (s *releaseRoutingStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if _, ok := s.objects[id]; !ok {
		return errors.New("object not found: " + id)
	}
	if s.updates == nil {
		s.updates = make(map[string]map[string]any)
	}
	s.updates[id] = updates
	return nil
}

func TestReleaseCoverageResolveConvergenceRoutingSession(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	phase, flow, meta, before, predictions, thresholds, err := ResolveConvergenceRoutingSession(ctx, nil, secCtx, "  ", " phase ", " flow ", false)
	if err != nil {
		t.Fatalf("empty session id: %v", err)
	}
	if phase != " phase " || flow != " flow " {
		t.Fatalf("empty session id returned phase=%q flow=%q", phase, flow)
	}
	if meta != nil || before != nil || predictions != nil || thresholds != nil {
		t.Fatalf("empty session id returned metadata: %v %v %v %v", meta, before, predictions, thresholds)
	}

	phase, flow, meta, _, _, _, err = ResolveConvergenceRoutingSession(ctx, nil, secCtx, "CVS-1", " flag-phase ", "", true)
	if err != nil {
		t.Fatalf("skip session context: %v", err)
	}
	if phase != "flag-phase" || flow != "" {
		t.Fatalf("skip session context phase=%q flow=%q", phase, flow)
	}
	if meta[convRouteMetaKeySkipSessionContext] != true || meta[convRouteMetaKeyCurrentPhaseSource] != "flag" {
		t.Fatalf("skip metadata = %#v", meta)
	}
	if meta[convRouteMetaKeyFlowVariantSource] != "empty" {
		t.Fatalf("flow source = %v, want empty", meta[convRouteMetaKeyFlowVariantSource])
	}

	failing := &releaseRoutingStorage{readErr: errors.New("storage unavailable")}
	phase, flow, meta, _, _, _, err = ResolveConvergenceRoutingSession(ctx, failing, secCtx, "CVS-1", " fallback-phase ", " fallback-flow ", false)
	if err != nil {
		t.Fatalf("read failure should be recorded in metadata: %v", err)
	}
	if phase != "fallback-phase" || flow != "fallback-flow" {
		t.Fatalf("read failure phase=%q flow=%q", phase, flow)
	}
	if meta[convRouteMetaKeyReadOK] != false || meta[convRouteMetaKeyReadError] != "storage unavailable" {
		t.Fatalf("read failure metadata = %#v", meta)
	}
	if meta[convRouteMetaKeyReadAttempted] != true {
		t.Fatal("read failure did not record attempted read")
	}

	store := &releaseRoutingStorage{objects: map[string]map[string]any{
		"CVS-1": {
			objects.FieldKeyKind:                objects.KindConvergenceSession,
			objects.FieldKeyCurrentPhase:        "execution",
			objects.FieldKeyFlowVariant:         "standard",
			objects.FieldKeyBeforeStateSnapshot: map[string]any{"covered": float64(10)},
			objects.FieldKeyPredictions:         map[string]any{"covered": float64(20)},
			objects.FieldKeyThresholds:          map[string]any{"max_ticks_per_hour": float64(4)},
		},
		"GOAL-1": {
			objects.FieldKeyKind: objects.KindGoal,
		},
	}}
	phase, flow, meta, before, predictions, thresholds, err = ResolveConvergenceRoutingSession(ctx, store, secCtx, "CVS-1", "", "", false)
	if err != nil {
		t.Fatalf("session read: %v", err)
	}
	if phase != "execution" || flow != "standard" {
		t.Fatalf("object fields phase=%q flow=%q", phase, flow)
	}
	if meta[convRouteMetaKeyCurrentPhaseSource] != "object" || meta[convRouteMetaKeyFlowVariantSource] != "object" {
		t.Fatalf("object source metadata = %#v", meta)
	}
	if meta[convRouteMetaKeyObjectKind] != objects.KindConvergenceSession {
		t.Fatalf("object kind metadata = %v", meta[convRouteMetaKeyObjectKind])
	}
	if before["covered"] != float64(10) || predictions["covered"] != float64(20) || thresholds["max_ticks_per_hour"] != float64(4) {
		t.Fatalf("snapshot=%v predictions=%v thresholds=%v", before, predictions, thresholds)
	}
	if _, ok := meta[convRouteMetaKeyEvaluationSurfaceID]; !ok {
		t.Fatalf("evaluation surface missing from metadata: %#v", meta)
	}

	phase, _, meta, _, _, _, err = ResolveConvergenceRoutingSession(ctx, store, secCtx, "CVS-1", "override", "override-flow", false)
	if err != nil {
		t.Fatalf("flag override: %v", err)
	}
	if phase != "override" || meta[convRouteMetaKeyCurrentPhaseSource] != "flag" || meta[convRouteMetaKeyFlowVariantSource] != "flag" {
		t.Fatalf("flag override phase=%q metadata=%#v", phase, meta)
	}

	_, _, meta, _, _, _, err = ResolveConvergenceRoutingSession(ctx, store, secCtx, "GOAL-1", "", "", false)
	if err != nil {
		t.Fatalf("non-session object: %v", err)
	}
	warning, _ := meta[convRouteMetaKeyKindWarning].(string)
	if !strings.Contains(warning, "not convergence_session") {
		t.Fatalf("kind warning = %q", warning)
	}
	if meta[convRouteMetaKeyCurrentPhaseSource] != "empty" {
		t.Fatalf("missing phase source = %v", meta[convRouteMetaKeyCurrentPhaseSource])
	}

	if got := FieldAsString(nil); got != "" {
		t.Fatalf("FieldAsString(nil) = %q", got)
	}
	if got := FieldAsString(" value "); got != " value " && got != "value" {
		t.Fatalf("FieldAsString(string) = %q", got)
	}
}

func TestReleaseCoverageConvergenceSessionTickValidation(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := &releaseRoutingStorage{objects: map[string]map[string]any{
		"CVS-1-abcdef12": {
			objects.FieldKeyID:     "CVS-1-abcdef12",
			objects.FieldKeyKind:   objects.KindConvergenceSession,
			objects.FieldKeyStatus: "active",
		},
	}}
	handler := NewConvergenceSessionTickHandler(store, root).(*ConvergenceSessionTickHandler)

	if handler.ProjectRoot() != root {
		t.Fatalf("ProjectRoot = %q, want %q", handler.ProjectRoot(), root)
	}
	if handler.Storage() != store {
		t.Fatal("Storage did not return the configured provider")
	}
	if handler.Logger() == nil {
		t.Fatal("Logger returned nil")
	}
	var nilHandler *ConvergenceSessionTickHandler
	if nilHandler.ProjectRoot() != "" || nilHandler.Logger() != nil || nilHandler.Storage() != nil {
		t.Fatal("nil handler accessors should return zero values")
	}

	if err := nilHandler.Execute(ctx, &ScheduledJob{ID: "SCH-nil"}); err == nil || !strings.Contains(err.Error(), "handler and job required") {
		t.Fatalf("nil handler error = %v", err)
	}
	if err := handler.Execute(ctx, nil); err == nil || !strings.Contains(err.Error(), "handler and job required") {
		t.Fatalf("nil job error = %v", err)
	}
	if err := handler.Execute(ctx, &ScheduledJob{ID: "SCH-missing-session"}); err == nil || !strings.Contains(err.Error(), EnvKeyConvergenceSessionID) {
		t.Fatalf("missing session error = %v", err)
	}
	invalid := &ScheduledJob{ID: "SCH-invalid", EnvironmentVariables: map[string]string{EnvKeyConvergenceSessionID: "BLI-1"}}
	if err := handler.Execute(ctx, invalid); err == nil || !strings.Contains(err.Error(), "invalid session id") {
		t.Fatalf("invalid session error = %v", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	valid := &ScheduledJob{ID: "SCH-cancelled", EnvironmentVariables: map[string]string{EnvKeyConvergenceSessionID: "CVS-1-abcdef12"}}
	if err := handler.Execute(cancelled, valid); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context error = %v", err)
	}

	noRoot := NewConvergenceSessionTickHandler(store, "").(*ConvergenceSessionTickHandler)
	noRoot.projectRoot = ""
	if err := noRoot.Execute(ctx, valid); err == nil || !strings.Contains(err.Error(), "project root is required") {
		t.Fatalf("missing project root error = %v", err)
	}

	missing := &ScheduledJob{ID: "SCH-missing-object", EnvironmentVariables: map[string]string{EnvKeyConvergenceSessionID: "CVS-2-abcdef12"}}
	if err := handler.Execute(ctx, missing); err == nil || !strings.Contains(err.Error(), "read session CVS-2-abcdef12") {
		t.Fatalf("missing session object error = %v", err)
	}

	fromStorage := NewConvergenceSessionTickHandler(storagepkg.NewNoopObjectStorage(), "")
	if fromStorage == nil {
		t.Fatal("constructor returned nil handler")
	}
}
