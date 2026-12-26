package datacell

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAgentChatChannel_ErrorAndOverrideBoundaries(t *testing.T) {
	t.Parallel()

	// 1. Invalid JSON causes ReadAgentChatChannelConfig to fail.
	badRoot := t.TempDir()
	cfgPath := AgentChatChannelConfigPath(badRoot)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte("{bad-json"), paths.FilePerm644); err != nil {
		t.Fatalf("write invalid json: %v", err)
	}
	if _, err := ReadAgentChatChannelConfig(badRoot); err == nil {
		t.Fatal("expected error reading invalid agent_chat_channel.json")
	}

	// 2. Directory occupying config file path triggers non-IsNotExist ReadFile error and WriteFile error.
	dirRoot := t.TempDir()
	dirCfgPath := AgentChatChannelConfigPath(dirRoot)
	if err := fileutil.MkdirAll(dirCfgPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config path: %v", err)
	}
	if _, err := ReadAgentChatChannelConfig(dirRoot); err == nil {
		t.Fatal("expected ReadAgentChatChannelConfig error when config path is a directory")
	}
	if err := WriteAgentChatChannelConfig(dirRoot, DefaultAgentChatChannelConfig()); err == nil {
		t.Fatal("expected WriteAgentChatChannelConfig error when config path is a directory")
	}

	// 3. Valid JSON without schema_version fills default AgentChatChannelSchemaVersion.
	noVerRoot := t.TempDir()
	noVerPath := AgentChatChannelConfigPath(noVerRoot)
	if err := fileutil.MkdirAll(filepath.Dir(noVerPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir noVer dir: %v", err)
	}
	if err := fileutil.WriteFile(noVerPath, []byte(`{"enabled":true}`), paths.FilePerm644); err != nil {
		t.Fatalf("write noVer json: %v", err)
	}
	cfg, err := ReadAgentChatChannelConfig(noVerRoot)
	if err != nil {
		t.Fatalf("ReadAgentChatChannelConfig noVer: %v", err)
	}
	if !cfg.Enabled || cfg.SchemaVersion != AgentChatChannelSchemaVersion {
		t.Fatalf("got %+v, want Enabled=true SchemaVersion=%q", cfg, AgentChatChannelSchemaVersion)
	}

	// 4. Relative and absolute EventsJSONLPathOverride resolution.
	relOverride := EffectiveAgentChatChannelEventsJSONLPath(noVerRoot, AgentChatChannelConfig{
		EventsJSONLPathOverride: "custom/events.jsonl",
	})
	wantRel := filepath.Join(noVerRoot, "custom", "events.jsonl")
	if relOverride != wantRel {
		t.Fatalf("relative override: got %q, want %q", relOverride, wantRel)
	}
	absTarget := filepath.Join(noVerRoot, "abs", "events.jsonl")
	absOverride := EffectiveAgentChatChannelEventsJSONLPath(noVerRoot, AgentChatChannelConfig{
		EventsJSONLPathOverride: absTarget,
	})
	if absOverride != absTarget {
		t.Fatalf("absolute override: got %q, want %q", absOverride, absTarget)
	}

	// 5. EnsureAgentChatChannelEventsDir error when .zqk is blocked by a regular file.
	blockedRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("block"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := EnsureAgentChatChannelEventsDir(blockedRoot); err == nil {
		t.Fatal("expected EnsureAgentChatChannelEventsDir error when .zqk is a file")
	}
}

func TestCellHandleAndMembrane_NilAndUnknownBoundaries(t *testing.T) {
	t.Parallel()

	if _, err := NewCellHandle("", ProfileStream, nil); err == nil {
		t.Fatal("expected NewCellHandle error for empty project root")
	}

	var nilHandle *CellHandle
	if got := nilHandle.MembraneReadPaths(); got.Membrane != nil || got.ProjectRoot != "" {
		t.Fatalf("nil handle MembraneReadPaths: got %+v, want zero", got)
	}
	if err := nilHandle.EnqueueMaintenance(context.Background(), MaintenanceOp{Name: MaintenanceOpRefreshSummary}); err != nil {
		t.Fatalf("nil handle EnqueueMaintenance: got %v, want nil", err)
	}

	if got := MembraneReadPathsForProfile(t.TempDir(), StorageProfile("unknown-profile"), nil); got.Membrane != nil {
		t.Fatalf("unknown profile MembraneReadPathsForProfile: got %+v, want zero", got)
	}

	var nilMembrane *MinimalMembrane
	if got := nilMembrane.StorageProfile(); got != "" {
		t.Fatalf("nil MinimalMembrane StorageProfile: got %q, want empty", got)
	}

	if got := (MembraneReadPaths{}).touchProfile(); got != "" {
		t.Fatalf("empty MembraneReadPaths touchProfile: got %q, want empty", got)
	}
}

func TestCellKindAndDescriptorReadModel_EmptyAndInvalidBoundaries(t *testing.T) {
	t.Parallel()

	if got := FilterDescriptorsByStorageProfile(nil, ProfileStream, false); got != nil {
		t.Fatalf("FilterDescriptorsByStorageProfile(nil): got %v, want nil", got)
	}

	emptyModel, err := NewDescriptorReadModel(nil, 42)
	if err != nil {
		t.Fatalf("NewDescriptorReadModel(nil): %v", err)
	}
	if emptyModel.BuiltAtSpecCacheRevision() != 42 || emptyModel.Descriptors() != nil {
		t.Fatalf("empty model mismatch: rev=%d desc=%v", emptyModel.BuiltAtSpecCacheRevision(), emptyModel.Descriptors())
	}

	if _, err := NewDescriptorReadModel([]CellKindDescriptor{{Kind: "goal", CellID: "mismatch"}}, 1); err == nil {
		t.Fatal("expected NewDescriptorReadModel error for mismatched cell_id")
	}
}

func TestRuntimeManifest_ReadErrorBoundary(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	manifestPath := RuntimeManifestPath(root)
	if err := fileutil.MkdirAll(manifestPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir manifest path: %v", err)
	}
	if _, err := ReadRuntimeManifest(root); err == nil {
		t.Fatal("expected ReadRuntimeManifest error when manifest path is a directory")
	}
}

func TestOperationalEnvelope_UnknownAndEmptyStringBoundaries(t *testing.T) {
	t.Parallel()

	if _, ok := OperationalEnvelopeForProfile(StorageProfile("unknown-profile")); ok {
		t.Fatal("expected OperationalEnvelopeForProfile false for unknown profile")
	}
	if _, ok := OperationalEnvelopeForKind("goal", StorageProfile("unknown-profile")); ok {
		t.Fatal("expected OperationalEnvelopeForKind false for unknown profile")
	}
	got := appendUniqueStrings([]string{"a"}, "", "a", "b")
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("appendUniqueStrings: got %v, want [a b]", got)
	}
}

func TestStewardEnqueueAndDrain_BoundaryPaths(t *testing.T) {
	t.Parallel()
	log := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	if got := StewardEnqueueJSONLPath(""); got != "" {
		t.Fatalf("StewardEnqueueJSONLPath empty: got %q", got)
	}

	rec := BuildStewardEnqueueRecord(ProfileStream, MaintenanceOp{Name: MaintenanceOpCompactSegments})
	if err := AppendStewardEnqueueRecord("", rec); err == nil {
		t.Fatal("expected AppendStewardEnqueueRecord error for empty root")
	}
	if err := AppendStewardEnqueueRecord(".", rec); err == nil {
		t.Fatal("expected AppendStewardEnqueueRecord error for dot root")
	}

	// Blocked .zqk directory causes AppendStewardEnqueueRecord, EnqueueStewardMaintenance, and DrainStewardEnqueueLog open error.
	blockedRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("block"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := AppendStewardEnqueueRecord(blockedRoot, rec); err == nil {
		t.Fatal("expected AppendStewardEnqueueRecord error when .zqk is a file")
	}
	if err := EnqueueStewardMaintenance(context.Background(), blockedRoot, ProfileStream, MaintenanceOp{Name: MaintenanceOpRefreshSummary}, log); err == nil {
		t.Fatal("expected EnqueueStewardMaintenance error when .zqk is a file")
	}
	if _, err := DrainStewardEnqueueLog(blockedRoot, log, "SCH-tick"); err == nil {
		t.Fatal("expected DrainStewardEnqueueLog non-IsNotExist open error when .zqk is a file")
	}

	// Empty root and missing file drain return (0, nil).
	if n, err := DrainStewardEnqueueLog("", log, "SCH-tick"); err != nil || n != 0 {
		t.Fatalf("DrainStewardEnqueueLog empty root: n=%d err=%v", n, err)
	}
	if n, err := DrainStewardEnqueueLog(t.TempDir(), log, "SCH-tick"); err != nil || n != 0 {
		t.Fatalf("DrainStewardEnqueueLog missing file: n=%d err=%v", n, err)
	}

	// Mixed JSONL: blank line, invalid JSON line (parse error + warn log), valid JSON line.
	mixedRoot := t.TempDir()
	qPath := StewardEnqueueJSONLPath(mixedRoot)
	if err := fileutil.MkdirAll(filepath.Dir(qPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir queue dir: %v", err)
	}
	mixedBody := "\n   \n{not-json}\n{\"schema_version\":\"steward_enqueue_v1\",\"storage_profile\":\"stream\",\"op\":\"refresh_summary\",\"detail\":\"ok\",\"enqueued_at_rfc3339\":\"2026-12-25T10:00:00Z\"}\n"
	if err := fileutil.WriteFile(qPath, []byte(mixedBody), paths.FilePerm644); err != nil {
		t.Fatalf("write mixed queue: %v", err)
	}
	drained, err := DrainStewardEnqueueLog(mixedRoot, log, "SCH-mixed")
	if err != nil {
		t.Fatalf("DrainStewardEnqueueLog mixed: %v", err)
	}
	if drained != 1 {
		t.Fatalf("expected 1 drained valid record, got %d", drained)
	}

	// Scanner error: line exceeding StewardEnqueueMaxJSONLLineBytes returns error.
	oversizedRoot := t.TempDir()
	overPath := StewardEnqueueJSONLPath(oversizedRoot)
	if err := fileutil.MkdirAll(filepath.Dir(overPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir oversized dir: %v", err)
	}
	overLine := strings.Repeat("x", StewardEnqueueMaxJSONLLineBytes+64) + "\n"
	if err := fileutil.WriteFile(overPath, []byte(overLine), paths.FilePerm644); err != nil {
		t.Fatalf("write oversized queue: %v", err)
	}
	if _, err := DrainStewardEnqueueLog(oversizedRoot, log, "SCH-over"); err == nil {
		t.Fatal("expected DrainStewardEnqueueLog scanner error on oversized line")
	}
}

func TestStewardMetrics_BoundaryPaths(t *testing.T) {
	t.Parallel()
	metricsrecording.EnterAllowRecording()
	t.Cleanup(metricsrecording.LeaveAllowRecording)

	if got := StewardMetricsJSONLPath(""); got != "" {
		t.Fatalf("StewardMetricsJSONLPath empty: got %q", got)
	}

	// truncateStewardMetricDetail boundary (> 256 bytes).
	longDetail := strings.Repeat("a", stewardMetricDetailMax+40)
	if got := truncateStewardMetricDetail(longDetail); len(got) != stewardMetricDetailMax {
		t.Fatalf("truncated detail len=%d, want %d", len(got), stewardMetricDetailMax)
	}

	// recordStewardMetricsDrain early returns (empty root / zero counts) and swallowed write errors.
	recordStewardMetricsDrain("", "SCH-empty", 1, 0)
	recordStewardMetricsDrain(t.TempDir(), "SCH-zero", 0, 0)

	metricsBlockedRoot := t.TempDir()
	metricsDir := filepath.Join(metricsBlockedRoot, paths.ProjectDataDir, paths.MetricsDir)
	if err := fileutil.MkdirAll(filepath.Dir(metricsDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteFile(metricsDir, []byte("block-metrics"), paths.FilePerm644); err != nil {
		t.Fatalf("write metrics blocker: %v", err)
	}
	recordStewardMetricsEnqueue(metricsBlockedRoot, StewardEnqueueRecord{
		SchemaVersion:  StewardEnqueueSchemaVersionV1,
		StorageProfile: string(ProfileStream),
		Op:             MaintenanceOpRefreshSummary,
		Detail:         longDetail,
	})
	recordStewardMetricsDrain(metricsBlockedRoot, "SCH-err", 2, 1)
}
