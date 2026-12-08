package newcmd

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestWriteDraft_file(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), dir)
	p := filepath.Join(dir, "out.yaml")
	cmd := &cobra.Command{}
	if err := writeDraft(cmd, p, "test", []byte("x"), cli.LastDraftScopeObject, "backlog_item"); err != nil {
		t.Fatal(err)
	}
	b, err := fileutil.ReadFile(p)
	if err != nil || string(b) != "x" {
		t.Fatalf("read: %v %q", err, b)
	}
}

func TestWriteDraft_DefaultPathStdoutAndWriteError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), dir)

	// 1. Default path under .zqk/drafts/ with path-separator sanitization
	cmd := &cobra.Command{}
	if err := writeDraft(cmd, "", "kind/with:bad\\chars", []byte("draft: true\n"), cli.LastDraftScopeObject, "goal"); err != nil {
		t.Fatalf("writeDraft default path failed: %v", err)
	}
	entries, err := fileutil.ReadDir(filepath.Join(dir, paths.ProjectDataDir, paths.DraftsSubdir))
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected draft file in .zqk/drafts/, err=%v count=%d", err, len(entries))
	}

	// 2. Explicit "-" writes to command stdout
	var out bytes.Buffer
	stdoutCmd := &cobra.Command{}
	stdoutCmd.SetOut(&out)
	stdoutCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	if err := writeDraft(stdoutCmd, "-", "ignored", []byte("stdout-draft"), "", ""); err != nil {
		t.Fatalf("writeDraft stdout failed: %v", err)
	}
	if !strings.Contains(out.String(), "stdout-draft") {
		t.Fatalf("expected stdout-draft in output, got %q", out.String())
	}

	// 3. Writing to a directory target returns error
	if err := writeDraft(cmd, dir, "ignored", []byte("fail"), "", ""); err == nil {
		t.Fatal("expected write error when output path is an existing directory")
	}
}
