package diskmaint

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestOpenSet_HoldsMatchesRootAndDescendantsOnly(t *testing.T) {
	set := NewOpenSet([]string{"/tmp/go-build1/b001/exe", "/tmp/go-build2", "/tmp/go-build10-x/file"})
	cases := map[string]bool{
		"/tmp/go-build1":  true,
		"/tmp/go-build2":  true,
		"/tmp/go-build10": false,
		"/tmp/go-build3":  false,
		"/tmp":            true,
	}
	for root, want := range cases {
		if got := set.Holds(root); got != want {
			t.Errorf("Holds(%q) = %v, want %v", root, got, want)
		}
	}
}

func TestParseLsofOutput_RequiresSelfPID(t *testing.T) {
	out := "p100\nfcwd\nn/tmp/a\np4242\nftxt\nn/usr/bin/zqk\nf3\nn/tmp/go-build9/x (deleted)\n"
	set, err := parseLsofOutput([]byte(out), 4242)
	if err != nil {
		t.Fatalf("parseLsofOutput: %v", err)
	}
	if !set.Holds("/tmp/go-build9") || !set.Holds("/tmp/a") {
		t.Fatalf("expected both paths to be held: %+v", set)
	}
	if _, err := parseLsofOutput([]byte("p100\nn/tmp/a\n"), 4242); err == nil {
		t.Fatal("a listing without our own pid must be treated as incomplete")
	}
}

func TestLsofProbe_FailsClosedOnCommandError(t *testing.T) {
	probe := &lsofProbe{
		selfPID: 7,
		run: func(context.Context) ([]byte, error) {
			return []byte("p7\nn/tmp/x\n"), errors.New("exit status 1")
		},
	}
	if _, err := probe.OpenPaths(t.Context()); err == nil {
		t.Fatal("lsof failure must surface as an error so callers keep the files")
	}
}

func TestOpenSet_NilSetHoldsEverything(t *testing.T) {
	var set *OpenSet
	if !set.Holds("/any/path") {
		t.Fatal("a missing open-file listing must keep every path")
	}
}

func TestDefaultOpenFileProbe_MatchesPlatform(t *testing.T) {
	switch probe := DefaultOpenFileProbe().(type) {
	case *procfsProbe:
		if runtime.GOOS != "linux" || probe.procRoot != "/proc" || probe.selfUID != currentUID() {
			t.Fatalf("unexpected procfs probe on %s: %+v", runtime.GOOS, probe)
		}
	case *lsofProbe:
		if runtime.GOOS == "linux" || probe.selfPID != os.Getpid() || probe.run == nil {
			t.Fatalf("unexpected lsof probe on %s: %+v", runtime.GOOS, probe)
		}
	default:
		t.Fatalf("unexpected probe %T", probe)
	}
}

func TestProcessIdentity_MatchesThisProcessAndDirOwner(t *testing.T) {
	if got := currentPID(); got != os.Getpid() {
		t.Fatalf("currentPID() = %d, want %d", got, os.Getpid())
	}
	dir := t.TempDir()
	uid, ok := ownerUID(dir)
	if runtime.GOOS == "windows" {
		if ok {
			t.Fatalf("ownerUID must be unknown on windows, got %d", uid)
		}
		return
	}
	if !ok || uid != os.Getuid() || uid != currentUID() {
		t.Fatalf("ownerUID(%s) = (%d, %v), want this process's uid %d", dir, uid, ok, os.Getuid())
	}
	if _, ok := ownerUID(filepath.Join(dir, "absent")); ok {
		t.Fatal("a missing path must not report an owner")
	}
}

// installFakeLsof puts an lsof shell script first on PATH.
func installFakeLsof(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script stand-in for lsof")
	}
	dir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(dir, "lsof"), []byte("#!/bin/sh\n"+script), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestRunLsof_ParsesListingThatIncludesThisProcess(t *testing.T) {
	installFakeLsof(t, `[ "$*" = "-n -P -w -F pn" ] || exit 9
printf 'p1\nn/held/by/init\np%s\nn/held/by/me/file\n' "$FAKE_SELF_PID"
`)
	t.Setenv("FAKE_SELF_PID", strconv.Itoa(os.Getpid()))
	set, err := (&lsofProbe{selfPID: os.Getpid(), run: runLsof}).OpenPaths(t.Context())
	if err != nil {
		t.Fatalf("OpenPaths: %v", err)
	}
	if !set.Holds("/held/by/me") || !set.Holds("/held/by/init") || set.Holds("/free") {
		t.Fatalf("unexpected open set: %+v", set)
	}
}

func TestRunLsof_NonZeroExitIsAnErrorWithStderr(t *testing.T) {
	installFakeLsof(t, "echo 'lsof: WARNING: kernel busy' >&2\nexit 3\n")
	_, err := runLsof(t.Context())
	if err == nil || !strings.Contains(err.Error(), "kernel busy") {
		t.Fatalf("want lsof failure carrying stderr, got %v", err)
	}
}

func TestProcfsProbe_FailsClosedOnMissingRootOrCancel(t *testing.T) {
	if _, err := (&procfsProbe{procRoot: filepath.Join(t.TempDir(), "absent")}).OpenPaths(t.Context()); err == nil {
		t.Fatal("unreadable proc root must fail the probe")
	}
	procRoot := t.TempDir()
	makeFakeProc(t, procRoot, 31, map[string]string{"cwd": "/scratch/a"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (&procfsProbe{procRoot: procRoot, selfUID: currentUID()}).OpenPaths(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled listing must fail, got %v", err)
	}
}

func TestProcfsProbe_SkipsNonProcessEntriesAndCountsOtherUsers(t *testing.T) {
	procRoot := t.TempDir()
	makeFakeProc(t, procRoot, 41, map[string]string{"3": "/scratch/held"})
	for _, dir := range []string{"self-info", "42"} {
		if err := fileutil.MkdirAll(filepath.Join(procRoot, dir), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
	}
	if err := fileutil.Symlink(filepath.Join(procRoot, "gone"), filepath.Join(procRoot, "43")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(procRoot, "44"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(procRoot, "44", "fd"), []byte("not a dir"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	// Pretend this process runs as another user, so pid 44's unreadable fd table is someone else's.
	set, err := (&procfsProbe{procRoot: procRoot, selfUID: currentUID() + 1}).OpenPaths(t.Context())
	if err != nil {
		t.Fatalf("OpenPaths: %v", err)
	}
	// 42 exited mid-scan (no fd dir) and 43 vanished (dangling entry): neither is an error.
	if !set.Holds("/scratch/held") || set.UninspectedOtherUsers != 1 {
		t.Fatalf("set=%+v", set)
	}
}

func makeFakeProc(t *testing.T, root string, pid int, links map[string]string) {
	t.Helper()
	fdDir := filepath.Join(root, fmt.Sprint(pid), "fd")
	if err := fileutil.MkdirAll(fdDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for name, target := range links {
		dir := fdDir
		if name == "cwd" || name == "exe" {
			dir = filepath.Join(root, fmt.Sprint(pid))
		}
		if err := fileutil.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatalf("symlink: %v", err)
		}
	}
}

func TestProcfsProbe_CollectsFDsCwdAndExe(t *testing.T) {
	procRoot := t.TempDir()
	makeFakeProc(t, procRoot, 11, map[string]string{"0": "/dev/null", "3": "/scratch/go-build1/a (deleted)", "cwd": "/scratch/Test99"})
	makeFakeProc(t, procRoot, 12, map[string]string{"exe": "/scratch/go-build2/exe/x.test", "4": "socket:[123]"})
	probe := &procfsProbe{procRoot: procRoot, selfUID: currentUID()}
	set, err := probe.OpenPaths(t.Context())
	if err != nil {
		t.Fatalf("OpenPaths: %v", err)
	}
	for _, held := range []string{"/scratch/go-build1", "/scratch/Test99", "/scratch/go-build2"} {
		if !set.Holds(held) {
			t.Errorf("expected %s to be held", held)
		}
	}
	if set.Holds("/scratch/go-build3") {
		t.Error("unrelated path reported as held")
	}
}

func TestProcfsProbe_FailsClosedWhenOwnProcessUnreadable(t *testing.T) {
	procRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(procRoot, "21"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(procRoot, "21", "fd"), []byte("not a dir"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	probe := &procfsProbe{procRoot: procRoot, selfUID: currentUID()}
	if _, err := probe.OpenPaths(t.Context()); err == nil {
		t.Fatal("an unreadable fd table for our own process must fail the probe")
	}
}
