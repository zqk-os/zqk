package docman

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestResolveContainedDocEntryPath_RejectsTraversalAndEscapingSymlinks(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	projectRoot := filepath.Join(base, "repo")
	outsideDir := filepath.Join(base, "outside")
	if err := fileutil.MkdirAll(filepath.Join(projectRoot, "docs"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(outsideDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(projectRoot, "docs", "guide.md")
	outsideFile := filepath.Join(outsideDir, "secret.md")
	if err := fileutil.WriteFile(insideFile, []byte("# inside\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(outsideFile, []byte("# secret\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(projectRoot, "docs", "escape.md")
	if err := fileutil.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatal(err)
	}

	// Valid in-root doc succeeds
	if resolved, err := storage.ResolveContainedDocEntryPath(projectRoot, "docs/guide.md"); err != nil || resolved == "" {
		t.Fatalf("expected valid in-root doc to resolve, got err=%v path=%q", err, resolved)
	}

	// Relative traversal fails closed
	if resolved, err := storage.ResolveContainedDocEntryPath(projectRoot, "../outside/secret.md"); !errors.Is(err, storage.ErrDocPathOutsideRoot) {
		t.Fatalf("expected ErrDocPathOutsideRoot for traversal, got err=%v path=%q", err, resolved)
	}

	// Absolute outside path fails closed
	if resolved, err := storage.ResolveContainedDocEntryPath(projectRoot, paths.PathSchemeAbs+outsideFile); !errors.Is(err, storage.ErrDocPathOutsideRoot) {
		t.Fatalf("expected ErrDocPathOutsideRoot for abs outside path, got err=%v path=%q", err, resolved)
	}

	// Symlink escaping project root fails closed
	if resolved, err := storage.ResolveContainedDocEntryPath(projectRoot, "docs/escape.md"); !errors.Is(err, storage.ErrDocPathOutsideRoot) {
		t.Fatalf("expected ErrDocPathOutsideRoot for escaping symlink, got err=%v path=%q", err, resolved)
	}

	// ValidateDocEntryIntegrity refuses escaping symlink with DOC_TARGET_UNREADABLE
	viols := storage.ValidateDocEntryIntegrity(projectRoot, map[string]any{
		objects.FieldKeyID:   "DOC-SEC-1",
		objects.FieldKeyPath: "docs/escape.md",
	})
	if len(viols) != 1 || viols[0].Code != storage.DocIntegrityCodeTargetUnreadable {
		t.Fatalf("expected single DOC_TARGET_UNREADABLE violation for escaping symlink, got %+v", viols)
	}

	// Blank inputs fail closed
	if _, err := storage.ResolveContainedDocEntryPath("", "docs/guide.md"); !errors.Is(err, storage.ErrDocPathOutsideRoot) {
		t.Fatalf("expected ErrDocPathOutsideRoot for empty projectRoot, got %v", err)
	}
	if _, err := storage.ResolveContainedDocEntryPath(projectRoot, ""); !errors.Is(err, storage.ErrDocPathOutsideRoot) {
		t.Fatalf("expected ErrDocPathOutsideRoot for empty pathRef, got %v", err)
	}
}
