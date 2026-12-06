package storage_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSemanticSnapshot_AtomicWriteAndConstantTimeChecksum(t *testing.T) {
	tmpDir := t.TempDir()
	snapPath := filepath.Join(tmpDir, "snapshots", "state.ssnap")

	snap := &storage.SemanticSnapshot{
		Header: &storage.SemanticSnapshotHeader{
			FormatVersion:  storage.SemanticSnapshotFormatVersion,
			Timestamp:      time.Unix(1700000000, 0).UTC(),
			FileCount:      1,
			LibraryVersion: "1.0.0",
		},
		Files: []storage.SemanticFile{
			{Path: "docs/a.md", ContentDelta: "initial"},
		},
		Library: &storage.SemanticLibrary{Version: "1.0.0"},
	}

	if err := storage.WriteSemanticSnapshot(snap, snapPath); err != nil {
		t.Fatalf("WriteSemanticSnapshot failed: %v", err)
	}

	got, err := storage.ReadSemanticSnapshot(snapPath)
	if err != nil {
		t.Fatalf("ReadSemanticSnapshot failed: %v", err)
	}
	if len(got.Files) != 1 || got.Files[0].ContentDelta != "initial" {
		t.Fatalf("unexpected semantic snapshot content: %+v", got.Files)
	}

	// Atomic overwrite should succeed cleanly without stray temp files.
	snap.Files[0].ContentDelta = "updated"
	if err := storage.WriteSemanticSnapshot(snap, snapPath); err != nil {
		t.Fatalf("WriteSemanticSnapshot overwrite failed: %v", err)
	}
	got, err = storage.ReadSemanticSnapshot(snapPath)
	if err != nil {
		t.Fatalf("ReadSemanticSnapshot after overwrite failed: %v", err)
	}
	if got.Files[0].ContentDelta != "updated" {
		t.Fatalf("expected updated content, got %q", got.Files[0].ContentDelta)
	}

	// Tampering with serialized file must fail checksum verification.
	raw, err := fileutil.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	tampered := strings.Replace(string(raw), "updated", "tamperd", 1)
	if err := fileutil.WriteFile(snapPath, []byte(tampered), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile tamper failed: %v", err)
	}
	if _, err := storage.ReadSemanticSnapshot(snapPath); err == nil {
		t.Fatalf("expected checksum mismatch error for tampered semantic snapshot")
	}
}

func TestCompressedSnapshot_AtomicWriteAndConstantTimeChecksum(t *testing.T) {
	tmpDir := t.TempDir()
	snapPath := filepath.Join(tmpDir, "snapshots", "state.csnap")

	cs, err := storage.CreateCompressedSnapshot([]map[string]any{
		{
			objects.FieldKeyID:    "BLI-1",
			objects.FieldKeyKind:  objects.KindBacklogItem,
			objects.FieldKeyTitle: "first",
		},
	}, time.Unix(1700000000, 0).UTC(), nil)
	if err != nil {
		t.Fatalf("CreateCompressedSnapshot failed: %v", err)
	}

	if err := storage.WriteCompressedSnapshot(cs, snapPath); err != nil {
		t.Fatalf("WriteCompressedSnapshot failed: %v", err)
	}
	got, err := storage.ReadCompressedSnapshot(snapPath)
	if err != nil {
		t.Fatalf("ReadCompressedSnapshot failed: %v", err)
	}
	if got.Header.Checksum == "" {
		t.Fatalf("expected non-empty checksum")
	}

	// Tampering with checksum must fail verification.
	raw, err := fileutil.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	tampered := strings.Replace(string(raw), got.Header.Checksum, strings.Repeat("0", len(got.Header.Checksum)), 1)
	if err := fileutil.WriteFile(snapPath, []byte(tampered), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile tamper failed: %v", err)
	}
	if _, err := storage.ReadCompressedSnapshot(snapPath); err == nil {
		t.Fatalf("expected checksum mismatch error for tampered compressed snapshot")
	}
}

func TestValidateDocEntryIntegrity_ContainmentAndCaseInsensitiveHash(t *testing.T) {
	outerDir := t.TempDir()
	projectRoot := filepath.Join(outerDir, "repo")
	if err := fileutil.MkdirAll(filepath.Join(projectRoot, "docs"), paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	outsideSecret := filepath.Join(outerDir, "secret.md")
	secretContent := "top secret outside repo"
	if err := fileutil.WriteFile(outsideSecret, []byte(secretContent), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile outsideSecret failed: %v", err)
	}
	secretSum := sha256.Sum256([]byte(secretContent))
	secretHash := hex.EncodeToString(secretSum[:])

	// 1. Lexical traversal (../secret.md) must be rejected with TargetUnreadable.
	traversalViolations := storage.ValidateDocEntryIntegrity(projectRoot, map[string]any{
		objects.FieldKeyID:     "DOC-TRAVERSAL-1",
		objects.FieldKeyStatus: "published",
		objects.FieldKeyPath:   "../secret.md",
		"content_hash":         secretHash,
	})
	if len(traversalViolations) != 1 || traversalViolations[0].Code != storage.DocIntegrityCodeTargetUnreadable {
		t.Fatalf("expected single TargetUnreadable violation for traversal, got %+v", traversalViolations)
	}

	// 2. Symlink inside projectRoot pointing outside must be rejected with TargetUnreadable.
	symlinkPath := filepath.Join(projectRoot, "docs", "escape.md")
	if err := os.Symlink(outsideSecret, symlinkPath); err != nil {
		t.Fatalf("Symlink failed: %v", err)
	}
	symlinkViolations := storage.ValidateDocEntryIntegrity(projectRoot, map[string]any{
		objects.FieldKeyID:     "DOC-SYMLINK-1",
		objects.FieldKeyStatus: "published",
		objects.FieldKeyPath:   "docs/escape.md",
		"content_hash":         secretHash,
	})
	if len(symlinkViolations) != 1 || symlinkViolations[0].Code != storage.DocIntegrityCodeTargetUnreadable {
		t.Fatalf("expected single TargetUnreadable violation for symlink escape, got %+v", symlinkViolations)
	}

	// 3. Valid in-root doc with uppercase hex hash must pass constant-time check.
	validPath := filepath.Join(projectRoot, "docs", "ok.md")
	validContent := "# Valid Doc\n"
	if err := fileutil.WriteFile(validPath, []byte(validContent), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile validPath failed: %v", err)
	}
	validSum := sha256.Sum256([]byte(validContent))
	validUpperHash := strings.ToUpper(hex.EncodeToString(validSum[:]))
	validViolations := storage.ValidateDocEntryIntegrity(projectRoot, map[string]any{
		objects.FieldKeyID:     "DOC-VALID-1",
		objects.FieldKeyStatus: "published",
		objects.FieldKeyPath:   "docs/ok.md",
		"content_hash":         validUpperHash,
		"content_size":         int64(len(validContent)),
	})
	if len(validViolations) != 0 {
		t.Fatalf("expected 0 violations for valid in-root doc with uppercase hash, got %+v", validViolations)
	}
}
