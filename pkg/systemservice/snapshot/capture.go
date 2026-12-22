package snapshot

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
)

const defaultSnapshotBinary = "bin/zqk"

// CaptureOptions configures telemetry snapshot capture.
type CaptureOptions struct {
	ProjectRoot string
	Reason      string
	BinaryPath  string
	Now         func() time.Time
	ExecRunner  func(dir, bin string, args ...string) error
}

// CaptureResult describes the generated telemetry snapshot file.
type CaptureResult struct {
	Timestamp    int64
	OutputPath   string
	RelativePath string
}

// Capture validates inputs and invokes state-commit to produce a .csnap telemetry snapshot.
func Capture(opts CaptureOptions) (CaptureResult, error) {
	if strings.TrimSpace(opts.Reason) == "" {
		return CaptureResult{}, errfmt.Errorf("--reason is required")
	}
	if strings.TrimSpace(opts.ProjectRoot) == "" {
		return CaptureResult{}, errfmt.Errorf("project root is empty")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	bin := strings.TrimSpace(opts.BinaryPath)
	if bin == "" {
		bin = defaultSnapshotBinary
	}
	runner := opts.ExecRunner
	if runner == nil {
		runner = defaultExecRunner
	}

	timestamp := nowFn().UnixMilli()
	filename := fmt.Sprintf("snap_%d.csnap", timestamp)
	relPath := filepath.Join(paths.ProjectStateDir, "snapshots", filename)
	outputPath := filepath.Join(opts.ProjectRoot, relPath)

	if err := runner(opts.ProjectRoot, bin, "system", "state-commit", "--snapshot-file", outputPath); err != nil {
		return CaptureResult{}, errfmt.Newf("failed to generate snapshot: %v", err).Wrap(err)
	}
	return CaptureResult{
		Timestamp:    timestamp,
		OutputPath:   outputPath,
		RelativePath: relPath,
	}, nil
}

func defaultExecRunner(dir, bin string, args ...string) error {
	cmd := execwrap.Command(bin, args...)
	cmd.Dir = dir
	return cmd.Run()
}
