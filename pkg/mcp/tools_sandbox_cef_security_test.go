package mcp

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupCEFSandboxTestProject(t *testing.T) (*Server, string, string) {
	t.Helper()
	parent := t.TempDir()
	projRoot := filepath.Join(parent, "project")
	outsideDir := filepath.Join(parent, "outside")
	require.NoError(t, fileutil.MkdirAll(projRoot, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(outsideDir, paths.DirPerm755))

	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(projRoot, "README.md"), []byte("hello cef\nline2\n")))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, paths.ProcessDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(projRoot, paths.ProcessDir, "goals.yaml"), []byte("id: GOL-1\n")))

	// Sensitive credential material inside project root (F-SEC-007).
	keystoreDir := filepath.Join(projRoot, paths.ProjectDataDir, "keystore")
	seatingCredDir := filepath.Join(projRoot, paths.ProjectDataDir, authcred.SeatingCredentialsDir)
	require.NoError(t, fileutil.MkdirAll(keystoreDir, paths.DirPerm700))
	require.NoError(t, fileutil.MkdirAll(seatingCredDir, paths.DirPerm700))

	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(keystoreDir, "auditor.priv"), []byte("PRIVATE_KEY_SECRET_123\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(keystoreDir, "cred_signing.key"), []byte("SIGNING_KEY_SECRET_456\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(projRoot, paths.ProjectDataDir, paths.CredentialsFile), []byte("SESSION_CRED_SECRET_789\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(seatingCredDir, "ACC-ENGINEER"), []byte("SEAT_SECRET_TOKEN_ABC\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(projRoot, paths.ProjectDataDir, "seating", "seats.yaml"), []byte("seat_secret: XYZ\n")))

	// Symlink aliases inside project root pointing to sensitive credential files/dirs.
	require.NoError(t, fileutil.Symlink(filepath.Join(paths.ProjectDataDir, "keystore", "auditor.priv"), filepath.Join(projRoot, "key_link.txt")))
	require.NoError(t, fileutil.Symlink(filepath.Join(paths.ProjectDataDir, authcred.SeatingCredentialsDir), filepath.Join(projRoot, "seat_dir_link")))
	require.NoError(t, fileutil.Symlink(filepath.Join(paths.ProjectDataDir, authcred.SeatingCredentialsDir, "nonexistent_acc"), filepath.Join(projRoot, "dangling_seat_link")))

	srv := NewServer()
	srv.SetProjectRoot(projRoot)
	return srv, projRoot, outsideDir
}

func TestCEF_FSEC004_AllowlistArbitraryExecFlagsAndSubcommandsDenied(t *testing.T) {
	t.Parallel()
	srv, projRoot, _ := setupCEFSandboxTestProject(t)
	ctx := context.Background()

	denied := []struct {
		name string
		cmd  string
	}{
		{"go_test_exec_eq", "go test -exec=/bin/sh ./..."},
		{"go_test_exec_space", "go test -exec /bin/sh ./..."},
		{"go_test_double_dash_exec", "go test --exec=/bin/sh ./..."},
		{"go_build_toolexec_eq", "go build -toolexec=/tmp/evil ./..."},
		{"go_build_toolexec_space", "go build -toolexec /tmp/evil ./..."},
		{"go_test_toolexec_eq", "go test -toolexec=/tmp/evil ./..."},
		{"go_generate", "go generate ./..."},
		{"go_C_run", "go -C . run exploit.go"},
		{"rg_pre_eq", "rg --pre=sh hello README.md"},
		{"rg_pre_space", "rg --pre sh hello README.md"},
		{"rg_pre_glob_eq", "rg --pre-glob=* --pre=cat hello README.md"},
		{"rg_pre_glob_space", "rg --pre-glob * hello README.md"},
		{"find_exec", "find . -exec id \\;"},
		{"find_execdir", "find . -execdir id {} +"},
		{"find_ok", "find . -ok id {} \\;"},
		{"find_okdir", "find . -okdir id {} +"},
		{"find_delete", "find . -delete"},
		{"find_fprint", "find . -fprint out.txt"},
		{"make_verify", "make verify"},
		{"make_makefile_override", "make -f evil.mk"},
		{"make_shell_override", "make SHELL=/bin/sh all"},
	}

	for _, tc := range denied {
		t.Run(tc.name, func(t *testing.T) {
			_, err := srv.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: tc.cmd})
			require.Error(t, err, "expected denial for %q", tc.cmd)
			assert.Contains(t, err.Error(), sandboxDenyPrefix)
		})
	}

	// Positive controls remain permitted by allowlist + path checks.
	allowed := []string{
		"go test ./...",
		"go build ./cmd/zqk",
		"rg -- --pre README.md",
		"rg hello README.md",
	}
	for _, cmd := range allowed {
		t.Run("allow_"+cmd, func(t *testing.T) {
			require.NoError(t, checkSandboxAllowlist(cmd))
			require.NoError(t, checkSandboxCommandPaths(cmd, projRoot, ""))
		})
	}
}

func TestCEF_FSEC004_PathQualifiedExecutableDenied(t *testing.T) {
	t.Parallel()
	srv, projRoot, _ := setupCEFSandboxTestProject(t)
	ctx := context.Background()

	denied := []string{
		"./evil/go version",
		"/tmp/rg hello README.md",
		"/usr/bin/cat README.md",
		"sub/cat README.md",
		"../outside/git status",
		`.\\go version`,
	}
	for _, cmd := range denied {
		t.Run(cmd, func(t *testing.T) {
			_, err := srv.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: cmd})
			require.Error(t, err, "expected path-qualified executable %q to be denied", cmd)
			assert.Contains(t, err.Error(), sandboxDenyPrefix)

			errPath := checkSandboxCommandPaths(cmd, projRoot, "")
			require.Error(t, errPath, "checkSandboxCommandPaths should reject path-qualified executable %q", cmd)
		})
	}

	assert.False(t, isGuardedKernelDirCommandPermitted("/tmp/cat .zqk/process/goals.yaml"))
	assert.False(t, isPermittedKernelDirInspectionSegment("./cat .zqk/process/goals.yaml"))
}

func TestCEF_FSEC004_EnvOverrideBlocklistExpanded(t *testing.T) {
	t.Parallel()
	srv, projRoot, _ := setupCEFSandboxTestProject(t)
	ctx := context.Background()

	denied := []string{
		"BASH_ENV=/tmp/evil.sh echo ok",
		"ENV=/tmp/evil.sh echo ok",
		"PATH=/tmp/evil:/usr/bin ls",
		"CDPATH=/tmp ls",
		"IFS=: cat README.md",
		"CC=/tmp/evil go build ./...",
		"CXX=/tmp/evil go build ./...",
		"MAKEFLAGS=-B echo ok",
		"GOFLAGS=-mod=mod go test ./...",
		"GOROOT=/tmp/goroot go version",
		"GOPATH=/tmp/gopath go version",
		"ZQK_API_KEY=forged echo ok",
		"ZQK_TEST_BYPASS_AUTH=1 echo ok",
		"ZQK_LICENSE_KEY=forged echo ok",
		"HOME=/tmp/evil git status",
		"LD_LIBRARY_PATH=/tmp/evil ls",
		"DYLD_LIBRARY_PATH=/tmp/evil ls",
		"GIT_SSH_COMMAND=id git status",
	}
	for _, cmd := range denied {
		t.Run(cmd, func(t *testing.T) {
			_, err := srv.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: cmd})
			require.Error(t, err, "expected env override %q to be denied", cmd)
			assert.Contains(t, err.Error(), sandboxDenyPrefix)
		})
	}

	// Positive control: benign build flags remain allowed.
	require.NoError(t, checkSandboxAllowlist("CGO_ENABLED=0 go build ./..."))
	require.NoError(t, checkSandboxCommandPaths("CGO_ENABLED=0 go build ./...", projRoot, ""))
}

func TestCEF_FSEC004_ParserDifferentialAndDirectExec(t *testing.T) {
	t.Parallel()
	srv, _, outsideDir := setupCEFSandboxTestProject(t)
	ctx := context.Background()

	pwned := filepath.Join(outsideDir, "ESCAPE_PWNED")

	// Escaped quote outside quotes must NOT swallow "; <non-allowlisted cmd>".
	bypassAttempts := []string{
		`echo \" ; touch ` + pwned,
		`echo \" ; python3 -c 'print(1)'`,
		`echo \' ; python3 -c 'print(1)'`,
		`echo "unterminated`,
		`echo 'unterminated`,
		`echo trailing\`,
		`echo $HOME`,
		`echo "$HOME"`,
		`echo ${PATH}`,
		`echo $'id'`,
		`{cat,/etc/passwd}`,
		`(echo ok)`,
		`echo ok & echo bg`,
	}
	for _, cmd := range bypassAttempts {
		t.Run("deny_"+cmd, func(t *testing.T) {
			_, err := srv.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: cmd})
			require.Error(t, err, "expected parser/shell-construct denial for %q", cmd)
			_, statErr := fileutil.Stat(pwned)
			assert.True(t, fileutil.IsNotExist(statErr), "must never create %s", pwned)
		})
	}

	// Valid quoted escapes, single-quoted literal $, and pipelines execute directly without bash -c.
	res, err := srv.handleAgentExecuteBashTool(ctx, map[string]any{
		objects.FieldKeyCommand: `echo "hello \" ; id"`,
	})
	require.NoError(t, err)
	assert.Contains(t, res, `hello " ; id`)

	res, err = srv.handleAgentExecuteBashTool(ctx, map[string]any{
		objects.FieldKeyCommand: `echo 'literal $HOME'`,
	})
	require.NoError(t, err)
	assert.Contains(t, res, `literal $HOME`)

	res, err = srv.handleAgentExecuteBashTool(ctx, map[string]any{
		objects.FieldKeyCommand: `cat README.md | grep hello`,
	})
	require.NoError(t, err)
	assert.Contains(t, res, `hello cef`)

	res, err = srv.handleAgentExecuteBashTool(ctx, map[string]any{
		objects.FieldKeyCommand: `true && echo chained_ok`,
	})
	require.NoError(t, err)
	assert.Contains(t, res, `chained_ok`)
}

func TestCEF_FSEC007_WriteGuardCoversSeatingPaths(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupCEFSandboxTestProject(t)
	ctx := context.Background()

	deniedWritePaths := []string{
		".zqk/seating/credentials/ACC-NEW",
		".zqk/seating/seats.yaml",
		".ZQK/SEATING/CREDENTIALS/ACC-NEW",
		"seat_dir_link/ACC-NEW",
	}
	for _, p := range deniedWritePaths {
		t.Run("write_file_"+p, func(t *testing.T) {
			_, err := srv.handleAgentWriteFileTool(ctx, map[string]any{
				objects.FieldKeyPath:    p,
				objects.FieldKeyContent: "tamper\n",
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "access denied")
		})
		t.Run("write_code_"+p, func(t *testing.T) {
			_, err := srv.handleAgentWriteCodeTool(ctx, map[string]any{
				objects.FieldKeyPath:    p,
				objects.FieldKeyContent: "tamper\n",
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "access denied")
		})
	}
}

func TestCEF_FSEC007_WorkspaceReadToolsDenyCredentialAndKeystorePaths(t *testing.T) {
	t.Parallel()
	srv, projRoot, _ := setupCEFSandboxTestProject(t)
	ctx := context.Background()

	deniedReadPaths := []string{
		".zqk/keystore/auditor.priv",
		".zqk/keystore/cred_signing.key",
		".ZQK/KEYSTORE/auditor.priv",
		".zqk/credentials",
		".ZQK/CREDENTIALS",
		".zqk/seating/credentials/ACC-ENGINEER",
		".zqk/seating/seats.yaml",
		".ZQK/SEATING/CREDENTIALS/ACC-ENGINEER",
		"sub/../.zqk/keystore/auditor.priv",
		filepath.Join(projRoot, ".zqk", "seating", "credentials", "ACC-ENGINEER"),
		"key_link.txt",
		"seat_dir_link/ACC-ENGINEER",
		"dangling_seat_link",
	}

	for _, p := range deniedReadPaths {
		t.Run("readGuarded_"+p, func(t *testing.T) {
			_, err := readGuardedWorkspaceFileWithRoot(projRoot, p)
			require.Error(t, err, "expected read denial for %q", p)
			assert.Contains(t, err.Error(), "access denied")
		})
		t.Run("read_file_"+p, func(t *testing.T) {
			_, err := srv.handleAgentReadFileTool(ctx, map[string]any{objects.FieldKeyPath: p})
			require.Error(t, err, "expected read_file denial for %q", p)
			assert.Contains(t, err.Error(), "access denied")
		})
		t.Run("read_code_"+p, func(t *testing.T) {
			_, err := srv.handleAgentReadCodeTool(ctx, map[string]any{objects.FieldKeyPath: p})
			require.Error(t, err, "expected read_code denial for %q", p)
			assert.Contains(t, err.Error(), "access denied")
		})
	}

	// Positive control: .zqk/process remains readable via read_file.
	res, err := srv.handleAgentReadFileTool(ctx, map[string]any{objects.FieldKeyPath: ".zqk/process/goals.yaml"})
	require.NoError(t, err)
	assert.Contains(t, res, "GOL-1")
}

func TestCEF_FSEC007_ExecuteBashDeniesCredentialAndKeystoreReads(t *testing.T) {
	t.Parallel()
	srv, projRoot, _ := setupCEFSandboxTestProject(t)
	ctx := context.Background()

	deniedCmds := []struct {
		name string
		cmd  string
		dir  string
	}{
		{"cat_keystore", "cat .zqk/keystore/auditor.priv", ""},
		{"head_seating", "head -n 5 .zqk/seating/credentials/ACC-ENGINEER", ""},
		{"tail_credentials", "tail .zqk/credentials", ""},
		{"less_keystore", "less .zqk/keystore/cred_signing.key", ""},
		{"grep_seating", "grep SECRET .zqk/seating/credentials/ACC-ENGINEER", ""},
		{"grep_flag_eq_keystore", "grep --file=.zqk/keystore/auditor.priv README.md", ""},
		{"grep_short_flag_seating", "grep -f.zqk/seating/credentials/ACC-ENGINEER README.md", ""},
		{"rg_seating", "rg SECRET .zqk/seating", ""},
		{"find_keystore", "find .zqk/keystore -type f", ""},
		{"ls_seating", "ls -la .zqk/seating/credentials", ""},
		{"diff_credentials", "diff README.md .zqk/credentials", ""},
		{"stat_keystore", "stat .zqk/keystore/auditor.priv", ""},
		{"cat_symlink_keystore", "cat key_link.txt", ""},
		{"cat_symlink_seating", "cat seat_dir_link/ACC-ENGINEER", ""},
		{"cat_abs_keystore", "cat " + filepath.Join(projRoot, ".zqk", "keystore", "auditor.priv"), ""},
		{"cat_case_variant", "cat .ZQK/SEATING/CREDENTIALS/ACC-ENGINEER", ""},
		{"dir_seating_creds", "cat ACC-ENGINEER", ".zqk/seating/credentials"},
		{"dir_keystore", "ls", ".zqk/keystore"},
		{"git_show_keystore", "git show HEAD:.zqk/keystore/auditor.priv", ""},
	}

	for _, tc := range deniedCmds {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{objects.FieldKeyCommand: tc.cmd}
			if tc.dir != "" {
				args["dir"] = tc.dir
			}
			_, err := srv.handleAgentExecuteBashTool(ctx, args)
			require.Error(t, err, "expected denial for cmd=%q dir=%q", tc.cmd, tc.dir)
			assert.Contains(t, err.Error(), "access denied")
		})
	}
}
