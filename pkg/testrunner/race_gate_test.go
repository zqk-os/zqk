package testrunner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunRaceGate_MissingPackage(t *testing.T) {
	t.Parallel()
	_, err := RunRaceGate(context.Background(), RaceGateConfig{})
	if err == nil {
		t.Fatal("expected error for empty package path")
	}
}

func TestRunRaceGate_CleanPackage(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow race gate execution in short mode")
	}
	t.Parallel()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	res, err := RunRaceGate(ctx, RaceGateConfig{
		PackagePath: "./pkg/gotestparse",
		ExtraArgs:   []string{"-run", "TestParseGoTestOutput_FailWithoutPackagePrefix"},
		ProjectRoot: filepathDirN(wd, 2),
		Timeout:     20 * time.Second,
	})
	if err != nil {
		t.Fatalf("RunRaceGate failed: %v", err)
	}
	if !res.Passed {
		t.Fatalf("expected res.Passed=true, got false. Output:\n%s", res.Output)
	}
	if res.HasDataRace {
		t.Errorf("expected no data races, got %d", res.DataRaceCount)
	}
}

func filepathDirN(path string, n int) string {
	res := path
	for i := 0; i < n; i++ {
		res = res + "/.."
	}
	return res
}

func TestRunRaceGate_RejectsDangerousFlagsAndControlChars(t *testing.T) {
	t.Parallel()

	canaryPath := filepath.Join(t.TempDir(), "should-never-exist")
	cases := []struct {
		name      string
		pkgPath   string
		extraArgs []string
		wantSub   string
	}{
		{
			name:      "single dash exec flag",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-exec", "/bin/sh"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "double dash exec flag",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"--exec", "/bin/sh"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "single dash exec equals",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-exec=/bin/sh"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "double dash exec equals",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"--exec=/bin/sh"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "uppercase exec flag",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-EXEC=/bin/sh"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "whitespace padded exec flag",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{" -exec=/bin/sh"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "single dash toolexec",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-toolexec", "touch " + canaryPath},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "double dash toolexec equals",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"--toolexec=/bin/sh"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "overlay flag",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-overlay=/tmp/overlay.json"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "pkgdir flag",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"--pkgdir", "/tmp/pkgdir"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "compile only flag c",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-c"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "output binary flag o",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-o=/tmp/evil.bin"},
			wantSub:   "disallowed go test flag",
		},
		{
			name:      "nul byte in extra args",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-run", "TestFoo\x00Bar"},
			wantSub:   "control characters or NUL bytes",
		},
		{
			name:      "newline in extra args",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-run=TestFoo\n-exec=/bin/sh"},
			wantSub:   "control characters or NUL bytes",
		},
		{
			name:      "del char in extra args",
			pkgPath:   "./pkg/gotestparse",
			extraArgs: []string{"-run=TestFoo\x7f"},
			wantSub:   "control characters or NUL bytes",
		},
		{
			name:    "flag injection via package path",
			pkgPath: "-exec=/bin/sh",
			wantSub: "must not start with flag prefix",
		},
		{
			name:    "nul byte in package path",
			pkgPath: "./pkg/gotestparse\x00",
			wantSub: "control characters or NUL bytes",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := RunRaceGate(context.Background(), RaceGateConfig{
				PackagePath: tc.pkgPath,
				ExtraArgs:   tc.extraArgs,
				ProjectRoot: "/nonexistent/must-not-exec",
			})
			if err == nil {
				t.Fatalf("expected fail-closed error for %s, got nil (res=%+v)", tc.name, res)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("expected error containing %q, got: %v", tc.wantSub, err)
			}
		})
	}

	if fileutil.Exists(canaryPath) {
		t.Fatalf("canary file %s was created; execwrap.CommandContext was unexpectedly invoked", canaryPath)
	}
}

func TestValidateExtraGoTestArgs_AllowsBenignFlags(t *testing.T) {
	t.Parallel()
	if err := validateExtraGoTestArgs([]string{"-run", "TestFoo", "-count=1", "-timeout=15s", "--"}); err != nil {
		t.Fatalf("expected benign flags to pass validation, got: %v", err)
	}
}

func TestScanTestStream_BoundedBufferDrainsPipeWithoutDeadlock(t *testing.T) {
	t.Parallel()

	pr, pw := io.Pipe()
	writerDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("testrunner.test.pipe_writer", "write oversized test stream payload").StartSimple(func() {
		// Emit a line much larger than maxBuf (256), followed by extra trailing data.
		// Without draining the pipe on scanner.Err(), this write would deadlock.
		oversized := strings.Repeat("A", 4096) + "\n" + strings.Repeat("B", 8192) + "\n"
		_, err := io.WriteString(pw, oversized)
		_ = pw.Close()
		writerDone <- err
	})

	var logBuf, outBuf bytes.Buffer
	_, scanErr := scanTestStream(context.Background(), pr, &logBuf, &outBuf, time.Now(), 256)
	if !errors.Is(scanErr, bufio.ErrTooLong) {
		t.Fatalf("expected bufio.ErrTooLong, got: %v", scanErr)
	}

	select {
	case err := <-writerDone:
		if err != nil {
			t.Fatalf("pipe writer returned unexpected error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pipe writer deadlocked after scanner.Err(); stream pipe was not drained")
	}
}

func TestScanTestStream_ParsesOutcomesAndRespectsCancel(t *testing.T) {
	t.Parallel()

	input := strings.Join([]string{
		"?   github.com/zqk-os/zqk/pkg/empty\t[no test files]",
		"ok  github.com/zqk-os/zqk/pkg/alpha\t0.123s",
		"--- FAIL: TestBroken (0.01s)",
		"FAIL\tgithub.com/zqk-os/zqk/pkg/beta\t0.050s",
	}, "\n") + "\n"

	var logBuf, outBuf bytes.Buffer
	summary, err := scanTestStream(context.Background(), strings.NewReader(input), &logBuf, &outBuf, time.Now(), streamScannerMaxBuf)
	if err != nil {
		t.Fatalf("unexpected scan error: %v", err)
	}
	if summary.Skipped != 1 || summary.Passed != 1 || summary.Failed != 1 {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
	if !strings.Contains(outBuf.String(), "--- FAIL: TestBroken") {
		t.Errorf("expected failure detail line in output, got:\n%s", outBuf.String())
	}

	// Context already cancelled breaks out of scanning cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var cancelOut bytes.Buffer
	summaryCancelled, err := scanTestStream(ctx, strings.NewReader(input), io.Discard, &cancelOut, time.Now(), streamScannerMaxBuf)
	if err != nil {
		t.Fatalf("unexpected error on cancelled scan: %v", err)
	}
	if summaryCancelled.Passed != 0 || summaryCancelled.Failed != 0 {
		t.Errorf("expected zero processed outcomes after cancel, got: %+v", summaryCancelled)
	}
}
