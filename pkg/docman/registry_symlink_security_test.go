package docman

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRegistry_RegisterPaths_RejectsSymlinkEscapeAndNonRegularFiles_Issue1966(t *testing.T) {
	projectRoot := t.TempDir()
	outsideDir := t.TempDir()

	// Create an outside secret file and an outside .md file
	outsideSecret := filepath.Join(outsideDir, "hosts")
	if err := fileutil.WriteSecureFile(outsideSecret, []byte("127.0.0.1 secret-host\n")); err != nil {
		t.Fatal(err)
	}
	outsideMD := filepath.Join(outsideDir, "o.md")
	if err := fileutil.WriteSecureFile(outsideMD, []byte("# Outside Doc\nSecret body.\n")); err != nil {
		t.Fatal(err)
	}

	// Create docs/ inside projectRoot
	docsDir := filepath.Join(projectRoot, "docs")
	if err := fileutil.EnsureDir(docsDir); err != nil {
		t.Fatal(err)
	}

	// 1. Direct symlink to an outside non-.md file (named .md)
	symlinkHosts := filepath.Join(docsDir, "h.md")
	if err := os.Symlink(outsideSecret, symlinkHosts); err != nil {
		t.Fatal(err)
	}

	// 2. Symlinked parent directory pointing outside project root
	symlinkDir := filepath.Join(docsDir, "dirlink")
	if err := os.Symlink(outsideDir, symlinkDir); err != nil {
		t.Fatal(err)
	}

	// 3. In-project symlink named .md pointing to an in-project non-.md file
	inProjectEnv := filepath.Join(projectRoot, "secret.txt")
	if err := fileutil.WriteSecureFile(inProjectEnv, []byte("TOP_SECRET=1\n")); err != nil {
		t.Fatal(err)
	}
	symlinkNonMD := filepath.Join(docsDir, "leak.md")
	if err := os.Symlink(inProjectEnv, symlinkNonMD); err != nil {
		t.Fatal(err)
	}

	// 4. Non-regular file (FIFO) named .md inside docs/
	fifoPath := filepath.Join(docsDir, "pipe.md")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo failed: %v", err)
	}

	// 5. Legitimate regular markdown file inside docs/
	legitPath := filepath.Join(docsDir, "legit.md")
	if err := fileutil.WriteSecureFile(legitPath, []byte("# Legit Doc\nSafe content.\n")); err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry(nil, projectRoot)

	rejectCases := []struct {
		name    string
		rawPath string
		wantSub string
	}{
		{
			name:    "symlink_to_outside_file",
			rawPath: "docs/h.md",
			wantSub: "escapes project root",
		},
		{
			name:    "symlinked_parent_directory_escape",
			rawPath: "docs/dirlink/o.md",
			wantSub: "escapes project root",
		},
		{
			name:    "in_project_symlink_to_non_md",
			rawPath: "docs/leak.md",
			wantSub: "not a markdown",
		},
		{
			name:    "non_regular_fifo_file",
			rawPath: "docs/pipe.md",
			wantSub: "not a regular file",
		},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			created, skipped, err := reg.RegisterPaths(context.Background(), "test", []string{tc.rawPath}, true)
			if err == nil {
				t.Fatalf("expected error for %s (%s), got created=%d skipped=%d", tc.name, tc.rawPath, created, skipped)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("expected error containing %q for %s, got: %v", tc.wantSub, tc.name, err)
			}
		})
	}

	// Discoverer must also skip all symlink escapes, non-.md targets, and non-regular files,
	// returning ONLY docs/legit.md.
	disc := NewDiscoverer(projectRoot)
	files, err := disc.Discover()
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if len(files) != 1 || files[0].RelPath != "docs/legit.md" {
		t.Fatalf("expected Discover to return only [docs/legit.md], got %+v", files)
	}
}
