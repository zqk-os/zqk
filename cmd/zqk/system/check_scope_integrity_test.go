package system

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeStreamRecord(t *testing.T, root string, record map[string]any) string {
	t.Helper()
	hash, err := storage.ComputeStreamEntryHash(record)
	if err != nil {
		t.Fatalf("compute entry hash: %v", err)
	}
	record[storage.StreamFieldEntryHash] = hash
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("marshal stream record: %v", err)
	}
	dir := filepath.Join(root, paths.ProjectDataDir, "streams", objects.KindAgentInstruction)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir stream: %v", err)
	}
	segment := filepath.Join(dir, "2026-12-19_stream.json")
	if err := fileutil.WriteFile(segment, append(data, '\n'), paths.FilePerm644); err != nil {
		t.Fatalf("write stream: %v", err)
	}
	return segment + "::0"
}

func TestStreamRecordIntegrityDetectsTamperedAgentInstruction(t *testing.T) {
	root := t.TempDir()
	id := "AGI-1786000000000000099-scope001"
	location := writeStreamRecord(t, root, map[string]any{
		"id":          id,
		"kind":        objects.KindAgentInstruction,
		"status":      objects.ObjectStatusProposed,
		"instruction": "Drive the queued work.",
		"created_at":  1797654001,
		"updated_at":  1797654001,
	})
	ctx := cli.ContextForProjectRoot(root)
	parsed := &parser.ParsedObject{ID: id, Kind: objects.KindAgentInstruction, Status: objects.ObjectStatusProposed}
	issues, _ := checkIntegrityWithRegistryAndContent(ctx, parsed, location, objects.KindAgentInstruction, nil, nil, nil)
	if len(issues) != 0 {
		t.Fatalf("valid stream record reported issues: %#v", issues)
	}

	segment, _, _ := storage.StreamPathAndOffset(location)
	stored, err := fileutil.ReadFile(segment)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	tampered := strings.Replace(string(stored), "Drive the queued work.", "Changed instruction text.", 1)
	if err := fileutil.WriteFile(segment, []byte(tampered), paths.FilePerm644); err != nil {
		t.Fatalf("write tampered stream: %v", err)
	}
	issues, _ = checkIntegrityWithRegistryAndContent(ctx, parsed, location, objects.KindAgentInstruction, nil, nil, nil)
	found := false
	for _, issue := range issues {
		if issue.Tier == 1 && strings.Contains(issue.Message, "entry_hash mismatch") {
			found = true
		}
	}
	if !found {
		t.Fatalf("tampered agent instruction was not reported: %#v", issues)
	}
}

func TestSchedulerJobRuntimeDeltaStatusIsComparedWithLifecycleWAL(t *testing.T) {
	root := t.TempDir()
	defer lifecycle.InvalidateWALStatusCache(root)

	configDir := filepath.Join(root, paths.ProcessInternalConfigsDir)
	if err := fileutil.MkdirAll(configDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(configDir, "runtime_delta_kinds.yaml"), []byte("kinds:\n  - kind: scheduler_job\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write runtime delta config: %v", err)
	}

	kind := objects.KindSchedulerJob
	jobID := "SCH-scope-wal"
	jobDir := filepath.Join(root, paths.ProjectDataDir, "process", "scheduler_jobs")
	if err := fileutil.MkdirAll(jobDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir scheduler jobs: %v", err)
	}
	content := []byte("id: " + jobID + "\nkind: scheduler_job\ntitle: Scope job\nstatus: pending\n")
	hash := storage.CalculateSHA256Hash(content)
	casPath := filepath.Join(jobDir, hash+".yaml")
	if err := fileutil.WriteFile(casPath, content, paths.FilePerm644); err != nil {
		t.Fatalf("write scheduler job: %v", err)
	}
	cas := storage.NewContentAddressableStorage(jobDir, kind)
	if err := cas.GetIndex().SetMapping(jobID, hash); err != nil {
		t.Fatalf("set mapping: %v", err)
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("save index: %v", err)
	}

	wal, err := lifecycle.NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("open WAL: %v", err)
	}
	defer func() { _ = wal.Close() }()
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       kind,
		ID:         jobID,
		FromStatus: "pending",
		ToStatus:   "archived",
	}); err != nil {
		t.Fatalf("append WAL: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("sync WAL: %v", err)
	}

	ctx := cli.ContextForProjectRoot(root)
	parsed := &parser.ParsedObject{ID: jobID, Kind: kind, Status: "pending"}

	if err := storage.WriteRuntimeDeltaCurrentState(root, kind, jobID, []byte("id: "+jobID+"\nkind: scheduler_job\nstatus: archived\n")); err != nil {
		t.Fatalf("write current state: %v", err)
	}
	issues, _ := checkIntegrityWithRegistryAndContent(ctx, parsed, casPath, kind, content, nil, nil)
	for _, issue := range issues {
		if strings.Contains(issue.Message, "Lifecycle WAL mismatch") {
			t.Fatalf("runtime state matching the journal was reported: %#v", issues)
		}
	}

	if err := storage.WriteRuntimeDeltaCurrentState(root, kind, jobID, []byte("id: "+jobID+"\nkind: scheduler_job\nstatus: active\n")); err != nil {
		t.Fatalf("write changed current state: %v", err)
	}
	issues, _ = checkIntegrityWithRegistryAndContent(ctx, parsed, casPath, kind, content, nil, nil)
	found := false
	for _, issue := range issues {
		if issue.Tier == 1 && strings.Contains(issue.Message, "Lifecycle WAL mismatch") && strings.Contains(issue.Message, strconv.Quote("active")) {
			found = true
		}
	}
	if !found {
		t.Fatalf("runtime state that differs from the journal was not reported: %#v", issues)
	}
}

func TestAgentInstructionProposedIsNotPreliminaryMembraneViolation(t *testing.T) {
	if _, ok := preliminaryCASIssue(CheckResult{
		ObjectKind: objects.KindAgentInstruction,
		Status:     objects.ObjectStatusProposed,
	}); ok {
		t.Fatal("agent instruction proposed is defined as non-preliminary")
	}
	if _, ok := preliminaryCASIssue(CheckResult{
		ObjectKind: objects.KindAgentInstruction,
		Status:     objects.ObjectStatusConceptual,
	}); !ok {
		t.Fatal("agent instruction conceptual remains preliminary")
	}
}
