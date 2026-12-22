package callback

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReleaseCoverageExtraMemoryMappedRingBuffer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "ring.shm")

	if _, err := OpenMemoryMappedRingBuffer(path, 3, 128); !errors.Is(err, ErrInvalidCapacity) {
		t.Fatalf("non power-of-two capacity error = %v", err)
	}

	ring, err := OpenMemoryMappedRingBuffer(path, 4, 256)
	if err != nil {
		t.Fatalf("create mapped ring: %v", err)
	}
	if ring.FilePath() != path || ring.Capacity() != 4 || ring.SlotPayloadSize() != 256 || !ring.IsEmpty() {
		t.Fatalf("new ring path=%q capacity=%d payload=%d empty=%v", ring.FilePath(), ring.Capacity(), ring.SlotPayloadSize(), ring.IsEmpty())
	}
	header := ring.Header()
	if string(header.Magic[:]) != SHMMagic {
		t.Fatalf("header magic = %q", header.Magic[:])
	}
	if !ring.WriteEntry(&CallbackEntry{JobID: "SCH-1", Seq: 7, Payload: map[string]any{"event": "done"}}) {
		t.Fatal("write entry failed")
	}
	if ring.WriteEntry(nil) {
		t.Fatal("nil entry was written")
	}
	written, err := ring.WriteBatch([]CallbackEntry{{JobID: "SCH-2", Seq: 8}, {JobID: "SCH-3", Seq: 9}})
	if err != nil || written != 2 {
		t.Fatalf("write batch = %d, err %v", written, err)
	}
	if ring.Size() != 3 || ring.IsEmpty() {
		t.Fatalf("ring size = %d", ring.Size())
	}
	if err := ring.Close(); err != nil {
		t.Fatalf("close mapped ring: %v", err)
	}
	if err := ring.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if ring.WriteEntry(&CallbackEntry{JobID: "SCH-closed"}) {
		t.Fatal("closed ring accepted an entry")
	}
	if _, err := ring.WriteBatch([]CallbackEntry{{JobID: "SCH-closed"}}); !errors.Is(err, ErrRingBufferClosed) {
		t.Fatalf("closed batch write error = %v", err)
	}
	if _, err := ring.ReadBatch(1); !errors.Is(err, ErrRingBufferClosed) {
		t.Fatalf("closed batch read error = %v", err)
	}
	if got := ring.DrainBatch(1); len(got) != 0 {
		t.Fatalf("closed drain = %v", got)
	}

	reopened, err := OpenExistingMemoryMappedRingBuffer(path)
	if err != nil {
		t.Fatalf("reopen mapped ring: %v", err)
	}
	defer reopened.Close()
	if reopened.Size() != 3 {
		t.Fatalf("reopened ring size = %d", reopened.Size())
	}
	batch, err := reopened.ReadBatch(0)
	if err != nil || len(batch) != 3 || batch[0].JobID != "SCH-1" || batch[2].JobID != "SCH-3" {
		t.Fatalf("read batch = %+v, err %v", batch, err)
	}

	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := OpenMemoryMappedRingBuffer(path, 4, 256)
	if err != nil {
		t.Fatalf("open existing mapped ring: %v", err)
	}
	again.WriteEntry(&CallbackEntry{JobID: "SCH-4", Seq: 12})
	drained := again.DrainBatch(5)
	if len(drained) != 1 || drained[0].JobID != "SCH-4" || again.Watermark() != 12 {
		t.Fatalf("drained = %+v, watermark %d", drained, again.Watermark())
	}
	if got := again.DrainBatch(0); len(got) != 0 {
		t.Fatalf("zero drain = %v", got)
	}
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}

	short := filepath.Join(dir, "short.shm")
	if err := fileutil.WriteFile(short, []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenExistingMemoryMappedRingBuffer(short); !errors.Is(err, ErrTruncatedFile) {
		t.Fatalf("short existing file error = %v", err)
	}
	if _, err := OpenMemoryMappedRingBuffer(short, 4, 256); !errors.Is(err, ErrTruncatedFile) {
		t.Fatalf("short mapped file error = %v", err)
	}
	if _, err := OpenExistingMemoryMappedRingBuffer(filepath.Join(dir, "missing.shm")); err == nil {
		t.Fatal("missing mapped file opened")
	}

	corrupt := filepath.Join(dir, "corrupt.shm")
	if err := fileutil.WriteFile(corrupt, []byte(strings.Repeat("z", int(SHMHeaderSize)+64)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenMemoryMappedRingBuffer(corrupt, 4, 256); !errors.Is(err, ErrInvalidSHMMagic) {
		t.Fatalf("corrupt header error = %v", err)
	}
	if _, err := validateAndParseHeader([]byte("tiny"), 0); !errors.Is(err, ErrTruncatedFile) {
		t.Fatalf("short header error = %v", err)
	}
}

func TestReleaseCoverageExtraInMemoryRingBufferLimits(t *testing.T) {
	segment := NewSharedMemorySegment(1, 0, 0)
	if segment.capacity != DefaultSlotCapacity || segment.slotSize != DefaultSlotPayloadSize {
		t.Fatalf("default segment capacity=%d slot=%d", segment.capacity, segment.slotSize)
	}
	segment.MarkCorrupted()
	if !segment.IsCorrupted() {
		t.Fatal("segment was not marked corrupted")
	}
	if err := segment.Recover(); err != nil || segment.IsCorrupted() {
		t.Fatalf("segment recovery error = %v, corrupted %v", err, segment.IsCorrupted())
	}

	ring, err := NewSharedMemoryRingBuffer(2, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer ring.Close()
	if ring.WriteEntry(&CallbackEntry{JobID: strings.Repeat("J", 800)}) {
		t.Fatal("oversized entry was written")
	}
	if _, err := ring.WriteBatch([]CallbackEntry{{JobID: strings.Repeat("J", 800)}}); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized batch error = %v", err)
	}
	if _, err := ring.WriteBatch([]CallbackEntry{{Payload: map[string]any{"bad": make(chan int)}}}); err == nil {
		t.Fatal("unmarshalable batch entry succeeded")
	}
	if ring.WriteEntry(&CallbackEntry{Payload: map[string]any{"bad": make(chan int)}}) {
		t.Fatal("unmarshalable entry succeeded")
	}

	for i := 0; i < 2; i++ {
		if !ring.WriteEntry(&CallbackEntry{JobID: "SCH-fill", Seq: int64(i + 1)}) {
			t.Fatalf("fill entry %d failed", i)
		}
	}
	if !ring.IsFull() {
		t.Fatalf("ring with %d entries is not full", ring.Size())
	}
	if ring.WriteEntry(&CallbackEntry{JobID: "SCH-overflow"}) {
		t.Fatal("full ring accepted another entry")
	}
	if ring.DroppedCount() == 0 {
		t.Fatal("dropped entry was not counted")
	}
	if _, err := ring.WriteBatch([]CallbackEntry{{JobID: "SCH-overflow"}}); !errors.Is(err, ErrRingBufferFull) {
		t.Fatalf("full batch error = %v", err)
	}
	if ring.RecoverCorruptedSegments() != 0 {
		t.Fatal("unexpected recovered segment count")
	}
	if ring.Head() != 0 || ring.Tail() != 2 || ring.SlotSize() < ring.SlotPayloadSize() || ring.RolloverCount() < 0 {
		t.Fatalf("ring counters head=%d tail=%d slot=%d", ring.Head(), ring.Tail(), ring.SlotSize())
	}
}
