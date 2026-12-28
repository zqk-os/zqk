package system

import (
	"testing"

	"path/filepath"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func plan361G02Logger() logging.Logger {
	return logging.GetLoggerFromProfile("test")
}

func plan361G02Cmd() *cobra.Command {
	cmd := &cobra.Command{Use: "check"}
	cmd.SetContext(pkgctx.NewSystemContext())
	return cmd
}

func plan361G02Obj(id, kind string) *parser.ParsedObject {
	return &parser.ParsedObject{
		ID:   id,
		Kind: kind,
		Properties: map[string]any{
			"id":   id,
			"kind": kind,
		},
	}
}

func plan361G02Ctx(root string) *cli.Context {
	return cli.ContextForProjectAndProfile(root, "test")
}

func plan361G02FixCtx(root, filePath, id, kind string) *AutoFixContext {
	return &AutoFixContext{
		Ctx:      plan361G02Ctx(root),
		Cmd:      plan361G02Cmd(),
		Obj:      plan361G02Obj(id, kind),
		FilePath: filePath,
		Kind:     kind,
		AutoFix:  true,
		Force:    true,
		Logger:   plan361G02Logger(),
	}
}

func plan361G02IsolateUnresolvedRoot(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv("ZQK_TEST_ROOT", "")
	t.Setenv("ZQK_PROJECT_ROOT", "")
	if got := ProjectRootOrResolve(""); got != "" {
		t.Fatalf("isolated cwd must not resolve a project root, got %q", got)
	}
}

func plan361G02Project(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if _, err := setupSystemTestEnvironmentRoot(t, root); err != nil {
		t.Fatalf("setup isolated project: %v", err)
	}
	return root
}

func plan361G02Write(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := fileutil.WriteFile(path, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
