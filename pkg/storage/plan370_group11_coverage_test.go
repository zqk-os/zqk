package storage

import (
	"bufio"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPlan370Group11_StreamSegmentWait(t *testing.T) {
	cases := []struct {
		name      string
		closeDone bool
		cancelCtx bool
		want      streamSegmentWaitOutcome
	}{
		{name: "completed", closeDone: true, want: streamSegmentWaitCompleted},
		{name: "canceled", cancelCtx: true, want: streamSegmentWaitCanceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			if tc.closeDone {
				close(done)
			}
			if tc.cancelCtx {
				cancel()
			}
			got, dur := awaitStreamSegmentWorkers(ctx, done)
			if got != tc.want || dur != streamSegmentWaitTimeout {
				t.Fatalf("got (%v, %v), want (%v, %v)", got, dur, tc.want, streamSegmentWaitTimeout)
			}
		})
	}
}

func TestPlan370Group11_TestHelpersCASInternal(t *testing.T) {
	root, fs := newGroup11TestStorage(t)

	if !fs.UsesContentAddressableStorageForTest(objects.KindGoal) {
		t.Fatalf("expected KindGoal to use CAS")
	}
	ctx := pkgctx.NewSystemContext()
	validObj := map[string]any{
		objects.FieldKeyID:    "GOAL-1",
		objects.FieldKeyKind:  objects.KindGoal,
		objects.FieldKeyTitle: "Test Goal",
	}
	if err := fs.ValidateObjectForTest(ctx, validObj, objects.KindGoal, ""); err != nil {
		t.Fatalf("ValidateObjectForTest valid: %v", err)
	}
	if _, err := fs.GetObjectFilePathForTest("GOAL-1", objects.KindGoal); err == nil {
		t.Fatalf("expected error for missing GOAL-1")
	}
	DisableStreamStorageForTest(t)

	kindDir := filepath.Join(root, "cas_orphans")
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	orphan := filepath.Join(kindDir, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.yaml")
	if err := fileutil.WriteFile(orphan, []byte("id: GOAL-1\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	RemoveOrphanCASFilesForObjectIDsForTest(map[string]struct{}{"GOAL-1": {}}, kindDir)
	if _, statErr := fileutil.Stat(orphan); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected orphan file removed, stat err=%v", statErr)
	}
}

func TestPlan370Group11_TestHelpersExportInternal(t *testing.T) {
	cw := NewCallbackWaiterForTest()
	if cw == nil {
		t.Fatalf("NewCallbackWaiterForTest returned nil")
	}
	cw.Invoke()
	if !cw.WaitForInvocation(context.Background(), 100*time.Millisecond) {
		t.Fatalf("expected CallbackWaiter.WaitForInvocation to succeed")
	}

	ec := NewEventCollectorForTest()
	if ec == nil {
		t.Fatalf("NewEventCollectorForTest returned nil")
	}
	ec.Add("evt-1")
	if len(ec.GetEvents()) != 1 {
		t.Fatalf("expected 1 event, got %d", len(ec.GetEvents()))
	}

	if !WaitForConditionForTest(context.Background(), func() bool { return true }, time.Millisecond) {
		t.Fatalf("expected WaitForConditionForTest true")
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if WaitForConditionForTest(canceledCtx, func() bool { return false }, time.Millisecond) {
		t.Fatalf("expected WaitForConditionForTest false on canceled ctx")
	}
	if !WaitForConditionWithTimeoutForTest(context.Background(), func() bool { return true }, 50*time.Millisecond, time.Millisecond) {
		t.Fatalf("expected WaitForConditionWithTimeoutForTest true")
	}
}

func newGroup11TestStorage(t *testing.T) (string, *FileObjectStorage) {
	t.Helper()
	root := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, root)
	fs, err := NewFileObjectStorage(root, nil)
	if err != nil {
		t.Fatalf("NewFileObjectStorage: %v", err)
	}
	RegisterStorageCleanup(t, fs)
	return root, fs
}

func TestPlan370Group11_TestHelpersHashRegistry(t *testing.T) {
	drainHashRegistryForTest(nil)
	RegisterStorageCleanup(t, "not-a-storage")

	t.Run("cleanup_and_drain", func(t *testing.T) {
		root, fs := newGroup11TestStorage(t)
		_, _ = root, fs
		hr := NewHashRegistry(pkgctx.NewSystemContext(), objects.KindGoal, t.TempDir())
		drainHashRegistryForTest(hr)
	})
}

func TestPlan370Group11_TestHelpersCASStatuses(t *testing.T) {
	cases := []struct {
		kind     string
		intended string
		wantDef  string
		wantDist string
	}{
		{kind: objects.KindCriteria, intended: "", wantDef: objects.ObjectStatusInProgress, wantDist: objects.ObjectStatusInProgress},
		{kind: objects.KindMilestone, intended: "", wantDef: objects.ObjectStatusInProgress, wantDist: objects.ObjectStatusInProgress},
		{kind: objects.KindDocEntry, intended: "", wantDef: "review", wantDist: "review"},
		{kind: objects.KindBacklogItem, intended: "roadmap", wantDef: "roadmap", wantDist: objects.ObjectStatusInProgress},
		{kind: objects.KindBacklogItem, intended: "completed", wantDef: "roadmap", wantDist: "completed"},
		{kind: objects.KindAuditEvent, intended: "", wantDef: defaultLeavePreliminaryStatus(objects.KindAuditEvent), wantDist: defaultLeavePreliminaryStatus(objects.KindAuditEvent)},
	}
	for _, tc := range cases {
		if got := defaultLeavePreliminaryStatus(tc.kind); got != tc.wantDef {
			t.Fatalf("defaultLeavePreliminaryStatus(%q) = %q, want %q", tc.kind, got, tc.wantDef)
		}
		if got := DistinctLeaveStatusForTest(tc.kind, tc.intended); got != tc.wantDist {
			t.Fatalf("DistinctLeaveStatusForTest(%q, %q) = %q, want %q", tc.kind, tc.intended, got, tc.wantDist)
		}
	}
}

func TestPlan370Group11_TestHelpersCASFlushesAndVisible(t *testing.T) {
	root, fs := newGroup11TestStorage(t)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSecurityContext("tester", []string{"admin"}, nil)
	obj := map[string]any{
		objects.FieldKeyID:     "BLI-1798472636052124000-00000001",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyTitle:  "Test BLI",
		objects.FieldKeyStatus: objects.ObjectStatusConceptual,
	}
	CreateCASVisible(t, fs, ctx, secCtx, obj, "")
	EnsureCASVisibleRef(t, fs, ctx, secCtx, obj, "")

	obj2 := map[string]any{
		objects.FieldKeyID:     "PRI-1798472636052124000-00000002",
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyTitle:  "Test Plan",
		objects.FieldKeyStatus: "grooming",
	}
	EnsureCASVisibleRef(t, fs, ctx, secCtx, obj2, "")

	FlushOrFail(t, root, objects.KindBacklogItem)
	FlushAllOrFail(t, root)
	if err := FlushListingIndexForKind(objects.KindBacklogItem); err != nil {
		t.Fatalf("FlushListingIndexForKind: %v", err)
	}
	if err := FlushAllListingIndexes(); err != nil {
		t.Fatalf("FlushAllListingIndexes: %v", err)
	}
	if walErr := WaitForWALProcessing(root, 10*time.Millisecond); walErr != nil {
		t.Log(walErr)
	}
}

func TestPlan370Group11_StreamSegmentMigrate_ErrorsAndSkips(t *testing.T) {
	moved, kinds, err := MigrateStreamSegmentFilenamesToCanonical("")
	if err != nil || moved != 0 || len(kinds) != 0 {
		t.Fatalf("empty root: got (%d, %v, %v)", moved, kinds, err)
	}

	missingRoot := t.TempDir()
	moved, kinds, err = MigrateStreamSegmentFilenamesToCanonical(missingRoot)
	if err != nil || moved != 0 || len(kinds) != 0 {
		t.Fatalf("missing streams dir: got (%d, %v, %v)", moved, kinds, err)
	}

	fileRoot := t.TempDir()
	zqkDir := filepath.Join(fileRoot, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDir, paths.StreamsDir), []byte("not-a-dir"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, _, err := MigrateStreamSegmentFilenamesToCanonical(fileRoot); err == nil {
		t.Fatalf("expected error when streams path is a file")
	}
}

func TestPlan370Group11_StreamSegmentMigrate_CanonicalAndRegistry(t *testing.T) {
	root := t.TempDir()
	streamsDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir)
	kindDir := filepath.Join(streamsDir, "audit_event")
	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	for _, d := range []string{kindDir, stateDir, filepath.Join(kindDir, "nested_dir")} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}
	if err := fileutil.WriteFile(filepath.Join(streamsDir, "stray.txt"), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile stray: %v", err)
	}
	legacy1 := filepath.Join(kindDir, "audit_event_2026-01-01.jsonl")
	legacy2 := filepath.Join(kindDir, "audit_event_2026-01-02.jsonl")
	canon2 := filepath.Join(kindDir, "2026-01-02"+streamFileSuffix)
	badDate := filepath.Join(kindDir, "audit_event_2026-01.jsonl")
	for _, f := range []string{legacy1, legacy2, canon2, badDate} {
		if err := fileutil.WriteFile(f, []byte("{}\n"), paths.FilePerm600); err != nil {
			t.Fatalf("WriteFile %s: %v", f, err)
		}
	}
	regLine, regErr := json.Marshal(map[string]string{objects.FieldKeyID: "AUD-1", "loc": FormatStreamLocation(legacy1, 0)})
	if regErr != nil {
		t.Fatalf("Marshal: %v", regErr)
	}
	if err := fileutil.WriteFile(streamRegistryPath(root, "audit_event"), append(regLine, '\n'), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile registry: %v", err)
	}

	moved, kinds, err := MigrateStreamSegmentFilenamesToCanonical(root)
	if err != nil || moved != 1 || len(kinds) != 1 || kinds[0] != "audit_event" {
		t.Fatalf("got (%d, %v, %v), want (1, [audit_event], nil)", moved, kinds, err)
	}
	if _, statErr := fileutil.Stat(filepath.Join(kindDir, "2026-01-01"+streamFileSuffix)); statErr != nil {
		t.Fatalf("expected canonical file created: %v", statErr)
	}
	if got := buildLegacyToCanonicalPathMap(filepath.Join(root, "nonexistent"), "x"); len(got) != 0 {
		t.Fatalf("expected empty pathMap for nonexistent dir")
	}
}

func TestPlan370Group11_StreamRegistryRefresh(t *testing.T) {
	locs, dels := readStreamRegistryJSONLIntoMaps("", "")
	if len(locs) != 0 || len(dels) != 0 {
		t.Fatalf("expected empty maps for empty root/kind")
	}
	if err := scanStreamRegistryDelta(filepath.Join(t.TempDir(), "missing"), 0, func(*bufio.Scanner) {}); err == nil {
		t.Fatalf("expected error scanning missing file")
	}

	root := t.TempDir()
	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	kind := "audit_event"
	shard0 := filepath.Join(stateDir, streamRegistryPrefix+kind+"_00"+streamRegistrySuffix)
	delPath := streamDeletedPath(root, kind)

	line1 := `{"id":"ID-1","loc":"/tmp/seg::0"}` + "\n"
	line2 := `{"id":"ID-2","loc":"/tmp/seg::10"}` + "\n"
	if err := fileutil.WriteFile(shard0, []byte(line1+line2), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile shard0: %v", err)
	}
	if err := fileutil.WriteFile(delPath, []byte("ID-2\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile delPath: %v", err)
	}

	snap := &streamRegistrySnapshot{locations: make(map[string]string), deleted: make(map[string]bool)}
	snap.refresh(root, kind)
	// Immediate second refresh should hit rate-limit early return
	snap.refresh(root, kind)

	if loc, ok := snap.getLoc("ID-1"); !ok || loc != "/tmp/seg::0" {
		t.Fatalf("getLoc(ID-1) = (%q, %v)", loc, ok)
	}
	if loc, ok := snap.getLoc("ID-2"); !ok || loc != "" || !snap.isDeleted("ID-2") {
		t.Fatalf("expected ID-2 deleted, got (%q, %v)", loc, ok)
	}
	liveCount := 0
	snap.iterateLiveLocs(func(string, string) { liveCount++ })
	if liveCount != 1 {
		t.Fatalf("expected 1 live loc, got %d", liveCount)
	}

	// Shrink both files to trigger truncation reset branches
	if err := fileutil.WriteFile(shard0, []byte(line1), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile shrink shard0: %v", err)
	}
	if err := fileutil.WriteFile(delPath, []byte(""), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile shrink delPath: %v", err)
	}
	snap.refreshFromDisk(root, kind)
	if snap.isDeleted("ID-2") {
		t.Fatalf("expected deleted map cleared after truncation")
	}
}

func TestPlan370Group11_StreamRegistryCompact_Helpers(t *testing.T) {
	if err := CompactStreamRegistryForKind("", ""); err != nil {
		t.Fatalf("expected nil for empty root/kind: %v", err)
	}

	dir := t.TempDir()
	for _, name := range []string{"short.json", "bad_date_xx_stream.json", "2026-01-01_pid123_stream.json", "2026-01-01_stream.json", "ignore.txt"} {
		if err := fileutil.WriteFile(filepath.Join(dir, name), []byte("{}\n"), paths.FilePerm600); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}
	if err := fileutil.MkdirAll(filepath.Join(dir, "subdir"), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	byDate, err := collectStreamFilesByDate(dir)
	if err != nil || len(byDate["2026-01-01"]) != 2 {
		t.Fatalf("collectStreamFilesByDate: got (%v, %v)", byDate, err)
	}
	files := byDate["2026-01-01"]
	sortStreamMergeFiles(files)
	if filepath.Base(files[0]) != "2026-01-01_stream.json" {
		t.Fatalf("expected unified file first, got %v", files)
	}

	if _, _, err := rechainMergedStreamLine([]byte("not-json"), StreamChainGenesisHash); err == nil {
		t.Fatalf("expected error on invalid JSON line")
	}
	rec := `{"id":"AUD-1","kind":"audit_event","prev_hash":"old","entry_hash":"old"}`
	out, nextHash, err := rechainMergedStreamLine([]byte(rec), StreamChainGenesisHash)
	if err != nil || nextHash == "" || !strings.Contains(string(out), StreamChainGenesisHash) {
		t.Fatalf("rechainMergedStreamLine failed: out=%s hash=%s err=%v", out, nextHash, err)
	}
}

func TestPlan370Group11_StreamRegistryCompact_FullFlow(t *testing.T) {
	root := t.TempDir()
	BuildPathAliasCacheForProject(root)
	kind := "audit_event"
	segDir, err := GetStreamSegmentDir(root, kind)
	if err != nil {
		t.Fatalf("GetStreamSegmentDir: %v", err)
	}
	if err := fileutil.MkdirAll(segDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll segDir: %v", err)
	}
	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	segFile := filepath.Join(segDir, "2025-12-01_pid999999_stream.json")
	liveRec := `{"id":"AUD-LIVE","kind":"audit_event","prev_hash":"0","entry_hash":"0"}` + "\n"
	deadRec := `{"id":"AUD-DEAD","kind":"audit_event","prev_hash":"0","entry_hash":"0"}` + "\n"
	if err := fileutil.WriteFile(segFile, []byte(liveRec+deadRec), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile segFile: %v", err)
	}

	shardIdx := streamRegistryShardIndex("AUD-LIVE")
	shardPath := filepath.Join(stateDir, streamRegistryPrefix+kind+"_"+string([]byte{'0' + byte(shardIdx/10), '0' + byte(shardIdx%10)})+streamRegistrySuffix)
	regEntries := `{"id":"AUD-LIVE","loc":"` + segFile + `::0"}` + "\n" + `{"id":"AUD-DEAD","loc":"` + segFile + `::68"}` + "\n"
	if err := fileutil.WriteFile(shardPath, []byte(regEntries), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile shardPath: %v", err)
	}
	if err := fileutil.WriteFile(streamDeletedPath(root, kind), []byte("AUD-DEAD\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile deleted: %v", err)
	}
	legacyPath := filepath.Join(stateDir, streamRegistryPrefix+kind+streamRegistrySuffix)
	if err := fileutil.WriteFile(legacyPath, []byte("legacy\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile legacy: %v", err)
	}

	if err := CompactStreamRegistryForKind(root, kind); err != nil {
		t.Fatalf("CompactStreamRegistryForKind: %v", err)
	}
	unified := filepath.Join(segDir, "2025-12-01"+streamFileSuffix)
	if _, statErr := fileutil.Stat(unified); statErr != nil {
		t.Fatalf("expected unified segment %s: %v", unified, statErr)
	}
	if _, statErr := fileutil.Stat(segFile); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected old pid segment removed, err=%v", statErr)
	}
}
