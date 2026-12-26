package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	"github.com/zqk-os/zqk/pkg/packrecord"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestBootstrapProcessEnv_DotenvAndEmptyGoDebug(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, ".env")
	if err := fileutil.WriteFile(envFile, []byte("ZQK_BOOTSTRAP_ENV_PROBE=loaded\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write .env fixture: %v", err)
	}

	t.Setenv("GODEBUG", "")
	t.Setenv("ZQK_BOOTSTRAP_ENV_PROBE", "")

	exited := false
	bootstrapProcessEnv(dir, setProcessGoDebug, func(int) { exited = true })

	if exited {
		t.Fatal("unexpected process exit on valid bootstrap")
	}
	if got := zqkenv.GoDebug().Get(); got != "netdns=go" {
		t.Fatalf("GODEBUG = %q, want %q", got, "netdns=go")
	}
}

func TestBootstrapProcessEnv_InvalidDotenvAppendsGoDebugAndExitOnError(t *testing.T) {
	dir := t.TempDir()
	// Creating a directory at .env makes Stat succeed and godotenv.Load return an error.
	if err := fileutil.MkdirAll(filepath.Join(dir, ".env"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .env fixture: %v", err)
	}

	t.Setenv("GODEBUG", "gctrace=1")
	exited := false
	bootstrapProcessEnv(dir, setProcessGoDebug, func(int) { exited = true })
	if exited {
		t.Fatal("unexpected exit when .env load fails")
	}
	if got := zqkenv.GoDebug().Get(); got != "gctrace=1,netdns=go" {
		t.Fatalf("GODEBUG = %q, want %q", got, "gctrace=1,netdns=go")
	}

	// Already pinned GODEBUG must not call setGoDebug again.
	setCalled := false
	bootstrapProcessEnv(dir, func(string) error {
		setCalled = true
		return nil
	}, func(int) { exited = true })
	if setCalled || exited {
		t.Fatalf("expected no-op when netdns already set (setCalled=%v exited=%v)", setCalled, exited)
	}

	// Failing setGoDebug must invoke exitFn(1).
	t.Setenv("GODEBUG", "")
	exitCode := 0
	bootstrapProcessEnv(dir, func(string) error {
		return errors.New("set godebug failed")
	}, func(code int) {
		exitCode = code
	})
	if exitCode != 1 {
		t.Fatalf("exitCode = %d, want 1", exitCode)
	}
}

func TestRunMain_PackRecordSuccessAndError(t *testing.T) {
	dir := t.TempDir()

	execCount := 0
	runMain(dir, packrecord.Load, func() { execCount++ })
	if execCount != 1 {
		t.Fatalf("execCount = %d, want 1", execCount)
	}

	execCount = 0
	runMain(dir, func(string) error {
		return errors.New("simulated packrecord failure")
	}, func() { execCount++ })
	if execCount != 1 {
		t.Fatalf("execCount after load error = %d, want 1", execCount)
	}
}

func TestIncludedPacks_RegisterDynamicKindCommands(t *testing.T) {
	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = []string{"zqk", "object"}

	objCmd := &cobra.Command{Use: "object"}
	object.RegisterDynamicKindCommands(objCmd)

	if len(objCmd.Commands()) == 0 {
		t.Fatal("expected included packs to register dynamic kind subcommands on object command")
	}
}
