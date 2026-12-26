package system

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemBatchE_HydrateGraphAndSnapshotScenario(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	if got := kindToGraphLabel("backlog_item"); got != "BacklogItem" {
		t.Fatalf("kindToGraphLabel: %q", got)
	}
	mg := provider.NewMockGraphProvider()
	pool, err := mg.CreatePool(context.Background(), provider.ConnectionConfig{Host: "mock", Port: 7687, MaxConns: 2})
	if err != nil {
		t.Fatalf("CreatePool: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := pool.Close(); closeErr != nil {
			t.Errorf("pool close: %v", closeErr)
		}
	})
	hgCmd := NewHydrateGraphCmd()
	bindWave2SystemCmd(hgCmd, root, "table")
	props := map[string]any{"id": "GOAL-HYD-1", "title": "Hydrate Test"}
	if err := hydrateGraphNode(context.Background(), hgCmd, pool, objects.KindGoal, "GOAL-HYD-1", props); err != nil {
		t.Fatalf("hydrateGraphNode create: %v", err)
	}
	if err := hydrateGraphNode(context.Background(), hgCmd, pool, objects.KindGoal, "GOAL-HYD-1", props); err != nil {
		t.Fatalf("hydrateGraphNode update: %v", err)
	}
	if err := hgCmd.Flags().Set("input", filepath.Join(root, "missing.csnap")); err != nil {
		t.Fatalf("set input: %v", err)
	}
	if err := runHydrateGraph(hgCmd, nil); err == nil {
		t.Fatal("expected missing snapshot error")
	}

	ssCmd := NewSnapshotScenarioCmd()
	ssOut := bindWave2SystemCmd(ssCmd, root, "table")
	if err := ssCmd.Flags().Set("object-ids", "GOAL-1"); err != nil {
		t.Fatalf("set object-ids: %v", err)
	}
	if err := ssCmd.Flags().Set("verbose", "true"); err != nil {
		t.Fatalf("set verbose: %v", err)
	}
	if err := ssCmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set dry-run: %v", err)
	}
	if err := runSnapshotScenario(ssCmd, nil); err != nil || ssOut.Len() == 0 {
		t.Fatalf("runSnapshotScenario dry-run: err=%v out=%q", err, ssOut.String())
	}

	stub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == "GOAL-1" {
				return map[string]any{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyUpdatedAt: "2026-12-26T12:00:00Z"}, nil
			}
			return nil, storage.ErrObjectNotFound
		},
		createFn: func(_ context.Context, _ *storage.SecurityContext, _ map[string]any) error { return nil },
	}
	meta := &storage.SnapshotMetadata{
		Timestamp:         time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC),
		ObjectIDs:         []string{"GOAL-1", "GOAL-MISS"},
		ModificationTimes: map[string]time.Time{"GOAL-1": time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)},
		Hashes:            map[string]string{"GOAL-1": "h1"},
	}
	logger := logging.GetLoggerFromProfile("system")
	if ext, err := extractObjectsWithHandlers(context.Background(), stub, meta, "reject", logger); err != nil || len(ext) != 0 {
		t.Fatalf("extract reject: len=%d err=%v", len(ext), err)
	}
	if ext, err := extractObjectsWithHandlers(context.Background(), stub, meta, "include", logger); err != nil || len(ext) != 1 {
		t.Fatalf("extract include: len=%d err=%v", len(ext), err)
	}
	if _, err := createScenarioObject(context.Background(), stub, root, meta, []map[string]any{{objects.FieldKeyID: "GOAL-1"}}, "include", []string{"id-remap"}, &storage.AdaptorConfig{IDPrefix: "T-", Namespace: "test:ns", FieldOverrides: map[string]any{"a": "b"}, IDMapping: map[string]string{"G": "T"}}, logger); err != nil {
		t.Fatalf("createScenarioObject: %v", err)
	}
}

func TestWave2SystemBatchE_FederateInitiateFileLockMetricsAndSign(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"accepted":false,"message":"declined"}}`)); err != nil {
			t.Errorf("write mock federation resp: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	fedCmd := NewInitiateCmd()
	bindWave2SystemCmd(fedCmd, root, "table")
	if err := runInitiate(fedCmd, []string{srv.URL}); err == nil {
		t.Fatal("expected federation handshake declined or error")
	}

	flCmd := NewFileLockMetricsCmd()
	flCmd.Flags().String("window", "bad-dur", "")
	bindWave2SystemCmd(flCmd, root, "table")
	if err := runFileLockMetricsFlush(flCmd, nil); err == nil {
		t.Fatal("expected invalid duration error")
	}
	if err := flCmd.Flags().Set("window", "1h"); err != nil {
		t.Fatalf("set window: %v", err)
	}
	flOut := bindWave2SystemCmd(flCmd, root, "table")
	if err := runFileLockMetricsFlush(flCmd, nil); err != nil || !strings.Contains(flOut.String(), "Flushed file lock metrics") {
		t.Fatalf("runFileLockMetricsFlush table: err=%v out=%q", err, flOut.String())
	}
	flJSON := NewFileLockMetricsCmd()
	flJSON.Flags().String("window", "30m", "")
	flJSONOut := bindWave2SystemCmd(flJSON, root, "json")
	if err := runFileLockMetricsFlush(flJSON, nil); err != nil || !strings.Contains(flJSONOut.String(), "metric_id") {
		t.Fatalf("runFileLockMetricsFlush json: err=%v out=%q", err, flJSONOut.String())
	}

	signCmd := NewSignCmd()
	bindWave2SystemCmd(signCmd, root, "table")
	if err := runSign(signCmd, "AUD-MISSING", "sig123"); err == nil {
		t.Fatal("expected not found error from runSign")
	}
}

func TestWave2SystemBatchE_PolicyInterruptsEmitOutcomeKeysAndDiscoverGoals(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	emitCmd := NewPolicyInterruptsEmitCmd()
	emitOut := bindWave2SystemCmd(emitCmd, root, "table")
	if err := emitCmd.RunE(emitCmd, nil); err == nil {
		t.Fatal("expected --dedupe-key required error")
	}
	if err := emitCmd.Flags().Set("dedupe-key", "DK-WAVE2-1"); err != nil {
		t.Fatalf("set dedupe-key: %v", err)
	}
	if err := emitCmd.Flags().Set("message", "wave2 alert"); err != nil {
		t.Fatalf("set message: %v", err)
	}
	if err := emitCmd.Flags().Set("policy-id", "POL-1"); err != nil {
		t.Fatalf("set policy-id: %v", err)
	}
	if err := emitCmd.Flags().Set("ttl", "5m"); err != nil {
		t.Fatalf("set ttl: %v", err)
	}
	if err := emitCmd.RunE(emitCmd, nil); err != nil || !strings.Contains(emitOut.String(), "Emitted") {
		t.Fatalf("policy-interrupts emit: err=%v out=%q", err, emitOut.String())
	}
	if err := appendPolicyAck(root, "DK-WAVE2-1", "ACC-1", "acked", "continue"); err != nil {
		t.Fatalf("appendPolicyAck: %v", err)
	}

	regPath := filepath.Join(root, paths.ProcessInternalPipelineOutcomeKeysFile)
	if err := fileutil.MkdirAll(filepath.Dir(regPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir registry: %v", err)
	}
	if err := fileutil.WriteFile(regPath, []byte("schema_version: 1\nkeys:\n  - ingest_done\n  - commit_done\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write outcome_keys.yaml: %v", err)
	}
	outGo := filepath.Join(root, "pkg", "pipeline", "outcome_keys.go")
	if err := fileutil.MkdirAll(filepath.Dir(outGo), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir pkg/pipeline: %v", err)
	}
	gCmd := NewGeneratePipelineOutcomeKeysCmd()
	gCmd.Flags().String("registry", "", "")
	gCmd.Flags().String("output", "", "")
	bindWave2SystemCmd(gCmd, root, "table")
	if err := runGeneratePipelineOutcomeKeys(gCmd, nil); err != nil || !fileutil.Exists(outGo) {
		t.Fatalf("runGeneratePipelineOutcomeKeys default: err=%v", err)
	}
	if err := gCmd.Flags().Set("registry", paths.ProcessInternalPipelineOutcomeKeysFile); err != nil {
		t.Fatalf("set rel registry: %v", err)
	}
	if err := gCmd.Flags().Set("output", filepath.Join("pkg", "pipeline", "outcome_keys.go")); err != nil {
		t.Fatalf("set rel output: %v", err)
	}
	if err := runGeneratePipelineOutcomeKeys(gCmd, nil); err != nil {
		t.Fatalf("runGeneratePipelineOutcomeKeys relative: %v", err)
	}

	dgCmd := NewDiscoverGoalsCmd()
	dgOut := bindWave2SystemCmd(dgCmd, root, "table")
	if err := runDiscoverGoals(dgCmd); err != nil || !strings.Contains(dgOut.String(), "Goal discovery") {
		t.Fatalf("runDiscoverGoals table: err=%v out=%q", err, dgOut.String())
	}
	dgJSON := NewDiscoverGoalsCmd()
	dgJSONOut := bindWave2SystemCmd(dgJSON, root, "json")
	if err := runDiscoverGoals(dgJSON); err != nil || !strings.Contains(dgJSONOut.String(), "goals_count") {
		t.Fatalf("runDiscoverGoals json: err=%v out=%q", err, dgJSONOut.String())
	}
	if err := outputDiscoverGoalsTable(dgCmd, map[string]any{
		"goals":           []map[string]any{{objects.FieldKeyID: "G-1", objects.FieldKeyTitle: ""}},
		"goals_count":     1,
		"context_summary": map[string]int{"vision": 1},
	}); err != nil {
		t.Fatalf("outputDiscoverGoalsTable populated: %v", err)
	}
}
