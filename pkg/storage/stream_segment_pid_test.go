package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func TestStreamSegmentWriterPID(t *testing.T) {
	pid, ok := streamSegmentWriterPID("2026-08-20_pid12345_stream.json")
	if !ok || pid != 12345 {
		t.Fatalf("legacy pid shard: pid=%d ok=%v", pid, ok)
	}
	pid, ok = streamSegmentWriterPID("2026-08-20_pid12345_a1b2c3d4e5f6_stream.json")
	if !ok || pid != 12345 {
		t.Fatalf("nonce pid shard: pid=%d ok=%v", pid, ok)
	}
	if _, ok := streamSegmentWriterPID("2026-08-20_stream.json"); ok {
		t.Fatal("unified today file is not a PID writer")
	}
	if streamSegmentWriterStillLive(fmt.Sprintf("2026-08-20_pid%d_stream.json", os.Getpid())) != true {
		t.Fatal("current PID (legacy format) should be live")
	}
	if streamSegmentWriterStillLive(fmt.Sprintf("2026-08-20_pid%d_deadbeefcafe_stream.json", os.Getpid())) != true {
		t.Fatal("current PID (nonce format) should be live")
	}
	if streamSegmentWriterStillLive("2026-08-20_pid999999999_stream.json") {
		t.Fatal("unused PID (legacy format) should be dead")
	}
	if streamSegmentWriterStillLive("2026-08-20_pid999999999_deadbeefcafe_stream.json") {
		t.Fatal("unused PID (nonce format) should be dead")
	}
}

func TestStreamMergeFilesForDate_TodaySkipsLivePID(t *testing.T) {
	today := zqktime.NowLayoutUTC(zqktime.LayoutDate)
	liveLegacy := fmt.Sprintf("/seg/%s_pid%d_stream.json", today, os.Getpid())
	liveNonce := fmt.Sprintf("/seg/%s_pid%d_abc123def456_stream.json", today, os.Getpid())
	dead := fmt.Sprintf("/seg/%s_pid999999999_abc123def456_stream.json", today)
	unified := fmt.Sprintf("/seg/%s_stream.json", today)
	past := "/seg/2020-01-01_pid1_abc123def456_stream.json"

	merge, skip := streamMergeFilesForDate(today, today, []string{liveLegacy, liveNonce, dead, unified})
	if skip {
		t.Fatal("today with dead shards should merge")
	}
	got := map[string]bool{}
	for _, f := range merge {
		got[f] = true
	}
	if got[liveLegacy] || got[liveNonce] {
		t.Fatalf("live PID shards must stay out of today's merge, got %v", merge)
	}
	if !got[dead] || !got[unified] {
		t.Fatalf("dead PID and unified should merge, got %v", merge)
	}

	pastMerge, pastSkip := streamMergeFilesForDate("2020-01-01", today, []string{past})
	if pastSkip || len(pastMerge) != 1 || pastMerge[0] != past {
		t.Fatalf("past dates still merge all files: skip=%v merge=%v", pastSkip, pastMerge)
	}
}

func TestAppendToStream_SamePIDIndependentWritersDistinctSegments_GH3849(t *testing.T) {
	dir := t.TempDir()
	BuildPathAliasCacheForProject(dir)
	createdAt, _ := time.Parse(time.RFC3339, "2030-02-27T12:00:00Z")

	w1 := newStreamWriterIdentity()
	w2 := newStreamWriterIdentity()

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		seg1Set = make(map[string]bool)
		seg2Set = make(map[string]bool)
	)

	writeWorker := func(w *streamWriterIdentity, prefix string, segSet map[string]bool) {
		defer wg.Done()
		for i := 0; i < 5; i++ {
			id := fmt.Sprintf("%s-%d", prefix, i)
			segPath, _, err := appendToStreamWithWriter(w, dir, "audit_event", id, map[string]any{
				objects.FieldKeyID:        id,
				objects.FieldKeyKind:      "audit_event",
				objects.FieldKeyCreatedAt: createdAt.Format(time.RFC3339),
			}, createdAt)
			if err != nil {
				t.Errorf("appendToStreamWithWriter(%s): %v", id, err)
				return
			}
			mu.Lock()
			segSet[segPath] = true
			mu.Unlock()
		}
		batch := []StreamBatchRecord{
			{
				ID: prefix + "-B1",
				Obj: map[string]any{
					objects.FieldKeyID:        prefix + "-B1",
					objects.FieldKeyKind:      "audit_event",
					objects.FieldKeyCreatedAt: createdAt.Format(time.RFC3339),
				},
				CreatedAt: createdAt,
			},
			{
				ID: prefix + "-B2",
				Obj: map[string]any{
					objects.FieldKeyID:        prefix + "-B2",
					objects.FieldKeyKind:      "audit_event",
					objects.FieldKeyCreatedAt: createdAt.Format(time.RFC3339),
				},
				CreatedAt: createdAt,
			},
		}
		batchRes, err := appendBatchToStreamWithWriter(w, dir, "audit_event", batch)
		if err != nil {
			t.Errorf("appendBatchToStreamWithWriter(%s): %v", prefix, err)
			return
		}
		mu.Lock()
		for _, r := range batchRes {
			segSet[r.SegmentPath] = true
		}
		mu.Unlock()
	}

	wg.Add(2)
	go writeWorker(w1, "AUD-W1", seg1Set)
	go writeWorker(w2, "AUD-W2", seg2Set)
	wg.Wait()

	if len(seg1Set) != 1 || len(seg2Set) != 1 {
		t.Fatalf("expected each writer to stay on 1 segment file, got w1=%v w2=%v", seg1Set, seg2Set)
	}
	var seg1, seg2 string
	for k := range seg1Set {
		seg1 = k
	}
	for k := range seg2Set {
		seg2 = k
	}
	if seg1 == seg2 {
		t.Fatalf("two independent writers with same PID %d collided on segment %s", os.Getpid(), seg1)
	}
	pidTag := fmt.Sprintf("_pid%d_", os.Getpid())
	if !strings.Contains(filepath.Base(seg1), pidTag) || !strings.Contains(filepath.Base(seg2), pidTag) {
		t.Fatalf("expected both segments to include %s: seg1=%s seg2=%s", pidTag, seg1, seg2)
	}

	res, err := VerifyStreamChains(dir, "audit_event")
	if err != nil {
		t.Fatalf("VerifyStreamChains: %v", err)
	}
	if !res.Valid || len(res.Violations) > 0 {
		t.Fatalf("expected clean chain verification, got valid=%v violations=%+v", res.Valid, res.Violations)
	}
	if res.FilesChecked != 2 || res.EntriesVerified != 14 {
		t.Fatalf("unexpected verification counts: files=%d entries=%d", res.FilesChecked, res.EntriesVerified)
	}
}

func TestResolveSegmentPath_CollisionGuardRotatesNonce_GH3849(t *testing.T) {
	dir := t.TempDir()
	BuildPathAliasCacheForProject(dir)
	segDir, err := GetStreamSegmentDir(dir, "audit_event")
	if err != nil {
		t.Fatalf("GetStreamSegmentDir: %v", err)
	}
	if err := fileutil.EnsureDir(segDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}

	const fixedNonce = "deadbeefcafe"
	existing := filepath.Join(segDir, fmt.Sprintf("2030-02-27_pid%d_%s%s", os.Getpid(), fixedNonce, streamFileSuffix))
	if err := fileutil.WriteSecureFile(existing, []byte("{}\n")); err != nil {
		t.Fatalf("WriteSecureFile: %v", err)
	}

	w := &streamWriterIdentity{
		nonce: fixedNonce,
		owned: make(map[string]bool),
	}
	got, err := w.resolveSegmentPath(segDir, "2030-02-27", os.Getpid())
	if err != nil {
		t.Fatalf("resolveSegmentPath: %v", err)
	}
	if got == existing {
		t.Fatalf("collision guard failed: returned pre-existing unowned segment %s", got)
	}
	if w.currentNonce() == fixedNonce {
		t.Fatalf("expected nonce to rotate after collision, still %s", fixedNonce)
	}
	// Subsequent call for same writer reuses the newly claimed segment.
	got2, err := w.resolveSegmentPath(segDir, "2030-02-27", os.Getpid())
	if err != nil {
		t.Fatalf("second resolveSegmentPath: %v", err)
	}
	if got2 != got {
		t.Fatalf("expected owned segment reuse %s, got %s", got, got2)
	}
}

func TestVerifyAndMerge_RecognizesLegacyAndUniqueSegments_GH3849(t *testing.T) {
	root := t.TempDir()
	BuildPathAliasCacheForProject(root)
	date := "2020-01-05"
	createdAt, _ := time.Parse(time.RFC3339, date+"T10:00:00Z")
	kind := objects.KindAuditEvent
	streamDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, kind)
	if err := fileutil.EnsureDir(streamDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}

	// Write a legacy <date>_pid<pid>_stream.json segment with valid hash chain.
	legacySeg := filepath.Join(streamDir, date+"_pid42_stream.json")
	rec := map[string]any{
		objects.FieldKeyID:        "AUD-LEG-1",
		objects.FieldKeyKind:      kind,
		objects.FieldKeyCreatedAt: createdAt.Unix(),
		StreamFieldSigner:         "system",
		StreamFieldPrevHash:       StreamChainGenesisHash,
	}
	h, err := ComputeStreamEntryHash(rec)
	if err != nil {
		t.Fatalf("ComputeStreamEntryHash: %v", err)
	}
	rec[StreamFieldEntryHash] = h
	rawLine, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshalJSONLine: %v", err)
	}
	if err := fileutil.WriteSecureFile(legacySeg, append(rawLine, '\n')); err != nil {
		t.Fatalf("WriteSecureFile: %v", err)
	}

	// Write a new unique-nonce segment on the same past date.
	w := newStreamWriterIdentity()
	uniqueSeg, _, err := appendToStreamWithWriter(w, root, kind, "AUD-NEW-1", map[string]any{
		objects.FieldKeyID:        "AUD-NEW-1",
		objects.FieldKeyKind:      kind,
		objects.FieldKeyCreatedAt: createdAt.Format(time.RFC3339),
	}, createdAt)
	if err != nil {
		t.Fatalf("appendToStreamWithWriter: %v", err)
	}

	// Both must verify cleanly.
	res, err := VerifyStreamChains(root, kind)
	if err != nil {
		t.Fatalf("VerifyStreamChains: %v", err)
	}
	if !res.Valid || len(res.Violations) > 0 || res.FilesChecked != 2 || res.EntriesVerified != 2 {
		t.Fatalf("expected 2 valid files / 2 entries, got %+v", res)
	}

	// MergeDailySegmentsForKind must consolidate both legacy and unique segments.
	snap := &streamRegistrySnapshot{
		locations: map[string]string{
			"AUD-LEG-1": FormatStreamLocation(legacySeg, 0),
			"AUD-NEW-1": FormatStreamLocation(uniqueSeg, 0),
		},
		deleted: map[string]bool{},
	}
	reloc, err := MergeDailySegmentsForKind(root, kind, snap)
	if err != nil {
		t.Fatalf("MergeDailySegmentsForKind: %v", err)
	}
	if len(reloc) != 2 {
		t.Fatalf("expected 2 relocations, got %v", reloc)
	}
	resAfter, err := VerifyStreamChains(root, kind)
	if err != nil {
		t.Fatalf("VerifyStreamChains after merge: %v", err)
	}
	if !resAfter.Valid || len(resAfter.Violations) > 0 || resAfter.FilesChecked != 1 || resAfter.EntriesVerified != 2 {
		t.Fatalf("expected 1 merged valid file / 2 entries, got %+v", resAfter)
	}
}
