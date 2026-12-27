package testrunner

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	streamScannerInitBuf = 64 * 1024
	streamScannerMaxBuf  = 4 * 1024 * 1024
	streamWaitDelay      = 5 * time.Second
	defaultStreamPkg     = "./..."
)

// StreamOptions controls execution parameters for test progress streaming.
type StreamOptions struct {
	ProjectRoot string
	Pkg         string
	Parallel    int
	Timeout     time.Duration
}

// StreamSummary captures aggregated test execution outcomes.
type StreamSummary struct {
	Passed   int           `json:"passed" yaml:"passed"`
	Failed   int           `json:"failed" yaml:"failed"`
	Skipped  int           `json:"skipped" yaml:"skipped"`
	Duration time.Duration `json:"duration" yaml:"duration"`
	ExitCode int           `json:"exit_code" yaml:"exit_code"`
}

var (
	reSkip = regexp.MustCompile(`^\?\s+github\.com/zqk-os/zqk/(.+)$`)
	rePass = regexp.MustCompile(`^ok\s+github\.com/zqk-os/zqk/(\S+)\s+([0-9.]+)s`)
	reFail = regexp.MustCompile(`^FAIL\s+github\.com/zqk-os/zqk/(\S+)`)
)

func normalizeStreamOptions(opts StreamOptions) (StreamOptions, error) {
	if err := strutil.ErrorOnBlank(opts.ProjectRoot, "project root"); err != nil {
		return StreamOptions{}, err
	}
	opts.ProjectRoot = strings.TrimSpace(opts.ProjectRoot)
	if opts.Parallel <= 0 {
		opts.Parallel = runtime.NumCPU() * 2
	}
	if opts.Timeout <= 0 {
		opts.Timeout = time.Hour
	}
	if strings.TrimSpace(opts.Pkg) == "" {
		opts.Pkg = defaultStreamPkg
	}
	if err := validateGoTestPackagePath(opts.Pkg); err != nil {
		return StreamOptions{}, err
	}
	return opts, nil
}

func writeStreamHeader(out io.Writer, opts StreamOptions, logFile string) {
	fmt.Fprintf(out, "=========================================\n")
	fmt.Fprintf(out, "ZQK Test Runner (Progress Streaming)\n")
	fmt.Fprintf(out, "=========================================\n")
	fmt.Fprintf(out, "Package: %s\n", opts.Pkg)
	fmt.Fprintf(out, "Parallelism: %d\n", opts.Parallel)
	fmt.Fprintf(out, "Log file: %s\n", logFile)
	fmt.Fprintf(out, "=========================================\n\n")
}

func writeStreamSummary(out io.Writer, summary StreamSummary, logFile string) {
	fmt.Fprintf(out, "\n=========================================\n")
	fmt.Fprintf(out, "Test Execution Summary (%v)\n", summary.Duration.Round(time.Millisecond))
	fmt.Fprintf(out, "=========================================\n")
	fmt.Fprintf(out, "Passed:  %d\n", summary.Passed)
	fmt.Fprintf(out, "Failed:  %d\n", summary.Failed)
	fmt.Fprintf(out, "Skipped: %d\n", summary.Skipped)
	fmt.Fprintf(out, "Log:     %s\n", logFile)
}

func buildStreamCommand(ctx context.Context, opts StreamOptions) *exec.Cmd {
	args := []string{
		"test",
		opts.Pkg,
		fmt.Sprintf("-timeout=%s", opts.Timeout),
		fmt.Sprintf("-p=%d", opts.Parallel),
		"-v",
		"-count=1",
	}
	cmd := execwrap.CommandContext(ctx, "go", args...)
	cmd.Dir = opts.ProjectRoot
	cmd.WaitDelay = streamWaitDelay
	cmd.Env = append(os.Environ(),
		"CGO_ENABLED=0",
		"DEVELOPER_DIR=/Library/Developer/CommandLineTools",
	)
	return cmd
}

// StreamTests runs tests with real-time progress streaming and output formatting.
func StreamTests(ctx context.Context, opts StreamOptions, out io.Writer) (StreamSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return StreamSummary{}, err
	}
	if out == nil {
		out = io.Discard
	}
	var err error
	opts, err = normalizeStreamOptions(opts)
	if err != nil {
		return StreamSummary{}, err
	}

	startTime := time.Now().UTC()
	logDir := filepath.Join(opts.ProjectRoot, paths.ProjectDataDir, paths.LogsDir)
	if err := fileutil.MkdirAll(logDir, paths.DirPerm755); err != nil {
		return StreamSummary{}, errfmt.Newf("create test log directory %q", logDir).Wrap(err)
	}
	logFile := filepath.Join(logDir, fmt.Sprintf("test-output-%s.txt", startTime.Format("20060102_150405")))

	logWriter, err := fileutil.OpenFile(logFile, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_TRUNC, paths.FilePerm600)
	if err != nil {
		return StreamSummary{}, errfmt.Newf("create test log file %q", logFile).Wrap(err)
	}
	defer logWriter.Close()

	writeStreamHeader(out, opts, logFile)
	cmd := buildStreamCommand(ctx, opts)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return StreamSummary{}, errfmt.Newf("open test stdout pipe").Wrap(err)
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return StreamSummary{}, errfmt.Newf("start go test process").Wrap(err)
	}

	summary, scanErr := scanTestStream(ctx, stdoutPipe, logWriter, out, startTime, streamScannerMaxBuf)

	runErr := cmd.Wait()
	summary.Duration = time.Since(startTime)
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			summary.ExitCode = exitErr.ExitCode()
		} else {
			summary.ExitCode = 1
		}
	} else if scanErr != nil {
		runErr = errfmt.Newf("scan test stream output").Wrap(scanErr)
		summary.ExitCode = 1
	}

	writeStreamSummary(out, summary, logFile)
	return summary, runErr
}

func processStreamLine(out io.Writer, line string, elapsedSec int, summary *StreamSummary) {
	if m := reSkip.FindStringSubmatch(line); len(m) > 1 {
		fmt.Fprintf(out, "[%03ds] ⏭  SKIP: %s (no test files)\n", elapsedSec, m[1])
		summary.Skipped++
		return
	}
	if m := rePass.FindStringSubmatch(line); len(m) > 2 {
		fmt.Fprintf(out, "[%03ds] "+strutil.GlyphSuccessEmoji+" PASS: %s (%ss)\n", elapsedSec, m[1], m[2])
		summary.Passed++
		return
	}
	if m := reFail.FindStringSubmatch(line); len(m) > 1 {
		fmt.Fprintf(out, "[%03ds] "+strutil.GlyphFailureEmoji+" FAIL: %s\n", elapsedSec, m[1])
		summary.Failed++
		return
	}
	if strings.HasPrefix(line, "--- FAIL:") {
		fmt.Fprintf(out, "  %s\n", line)
	}
}

// scanTestStream scans test output lines with a bounded buffer and drains remaining pipe bytes
// on scanner error so the subprocess never deadlocks on a full pipe before cmd.Wait().
func scanTestStream(ctx context.Context, r io.Reader, logWriter, out io.Writer, startTime time.Time, maxBuf int) (StreamSummary, error) {
	var summary StreamSummary
	initBuf := streamScannerInitBuf
	if maxBuf > 0 && maxBuf < initBuf {
		initBuf = maxBuf
	}
	scanner := bufio.NewScanner(io.TeeReader(r, logWriter))
	scanner.Buffer(make([]byte, 0, initBuf), maxBuf)

	for scanner.Scan() {
		if ctx.Err() != nil {
			break
		}
		processStreamLine(out, scanner.Text(), int(time.Since(startTime).Seconds()), &summary)
	}
	scanErr := scanner.Err()
	if scanErr != nil && ctx.Err() == nil {
		// Drain remaining pipe output so the subprocess cannot deadlock on a full pipe before cmd.Wait().
		if _, drainErr := io.Copy(io.Discard, r); drainErr != nil {
			logging.LogSwallowedError(drainErr)
		}
	}
	return summary, scanErr
}
