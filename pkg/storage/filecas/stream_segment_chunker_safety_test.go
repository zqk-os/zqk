package filecas

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStreamSegmentMembrane_RejectsTraversalHashes(t *testing.T) {
	t.Parallel()
	outerDir := t.TempDir()
	kindDir := filepath.Join(outerDir, "kind")
	membrane := NewStreamSegmentCASMembrane(kindDir)

	// Plant a decoy blob outside chunksDir.
	decoyPayload := []byte("decoy outside chunksDir")
	compressed, err := compressPayload(decoyPayload)
	if err != nil {
		t.Fatalf("compressPayload failed: %v", err)
	}
	decoyPath := filepath.Join(kindDir, "escape"+StreamSegmentChunkExtension)
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := fileutil.WriteFile(decoyPath, compressed, paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile decoy failed: %v", err)
	}

	traversalInputs := []string{"../escape", "..", ".", "sub/hash", `sub\hash`, "a..b"}
	for _, bad := range traversalInputs {
		if membrane.HasChunk(bad) {
			t.Errorf("HasChunk(%q) returned true; expected false for traversal input", bad)
		}
		if _, err := membrane.RehydrateChunk(bad); err == nil {
			t.Errorf("RehydrateChunk(%q) succeeded; expected error for traversal input", bad)
		}
	}
}

func TestDecompressPayloadWithLimit_RejectsOversizedStream(t *testing.T) {
	t.Parallel()
	payload := bytes.Repeat([]byte("A"), 4096)
	compressed, err := compressPayload(payload)
	if err != nil {
		t.Fatalf("compressPayload failed: %v", err)
	}

	if _, err := decompressPayloadWithLimit(compressed, 1024); err == nil {
		t.Fatalf("expected error when decompressed payload exceeds limit")
	}
	got, err := decompressPayloadWithLimit(compressed, 4096)
	if err != nil {
		t.Fatalf("expected success at exact limit, got: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("decompressed payload mismatch")
	}
}

func TestStreamSegmentChunker_ZeroChunkSizeFallbackAndAppleDoubleIgnored(t *testing.T) {
	t.Parallel()

	// Zero-value chunker must not infinite-loop.
	zeroChunker := &StreamSegmentChunker{}
	chunks, err := zeroChunker.Chunk([]byte("hello world"))
	if err != nil {
		t.Fatalf("zero-value Chunk failed: %v", err)
	}
	if len(chunks) != 1 {
		t.Fatalf("expected 1 chunk, got %d", len(chunks))
	}

	// CountLiveChunkBlobs must ignore AppleDouble sidecar files.
	kindDir := t.TempDir()
	membrane := NewStreamSegmentCASMembrane(kindDir)
	if _, err := membrane.PutStreamSegmentChunk("SEG-AD-1", []byte(strings.Repeat("data", 20))); err != nil {
		t.Fatalf("PutStreamSegmentChunk failed: %v", err)
	}
	sidecarPath := filepath.Join(membrane.ChunksDir(), "._deadbeef"+StreamSegmentChunkExtension)
	if err := fileutil.WriteFile(sidecarPath, []byte("macOS resource fork"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile sidecar failed: %v", err)
	}
	count, err := membrane.CountLiveChunkBlobs()
	if err != nil {
		t.Fatalf("CountLiveChunkBlobs failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 live chunk blob (ignoring AppleDouble sidecar), got %d", count)
	}
}

func TestWriteFileWithSync_ConstantTimeHashMismatch(t *testing.T) {
	t.Parallel()
	kindDir := t.TempDir()
	cas := NewContentAddressableStorage(kindDir, "test_kind")
	target := filepath.Join(kindDir, "existing.yaml")
	if err := cas.WriteFileWithSync(target, []byte("original content")); err != nil {
		t.Fatalf("initial WriteFileWithSync failed: %v", err)
	}
	if err := cas.WriteFileWithSync(target, []byte("original content")); err != nil {
		t.Fatalf("idempotent WriteFileWithSync failed: %v", err)
	}
	if err := cas.WriteFileWithSync(target, []byte("different content")); err == nil {
		t.Fatalf("expected hash mismatch error on conflicting WriteFileWithSync")
	}
}
