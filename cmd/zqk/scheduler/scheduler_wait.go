package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	flagTimeout              = "timeout"
	flagPollInterval         = "poll-interval"
	defaultWaitTimeout       = 5 * time.Minute
	defaultWaitPollInterval  = 50 * time.Millisecond
	defaultJobStatusComplete = "completed"
)

var (
	waitFileObjectStorageProvider = storagepkg.NewFileObjectStorage
	// ErrWaitTimeout is returned when waiting for job completion exceeds the configured timeout.
	ErrWaitTimeout = errfmt.Errorf("scheduler wait: timed out waiting for job completion")
	// ErrJobNotFound is returned when an invalid or empty job ID is provided.
	ErrJobNotFound = errfmt.Errorf("scheduler wait: job ID is required")
)

// WaitResult encapsulates the completion information for an awaited scheduler job.
type WaitResult struct {
	JobID       string            `json:"job_id"`
	Status      string            `json:"status"`
	Duration    string            `json:"duration"`
	DurationMs  int64             `json:"duration_ms"`
	Scope       map[string]string `json:"scope,omitempty"`
	CompletedAt time.Time         `json:"completed_at"`
}

// NewWaitCmd creates the scheduler wait command.
func NewWaitCmd() *cobra.Command {
	waitCmd := bldr_cli_cmd_v1.NewSchedulerWaitCommandBuilder()
	waitCmd.Args = cobra.ExactArgs(1)
	cli.BindAsyncProgress(waitCmd, runWait)
	cli.AddCommonFlags(waitCmd)

	return waitCmd
}

func runWait(cmd *cobra.Command, args []string) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == emptyValue {
		return ErrJobNotFound
	}
	jobID := strings.TrimSpace(args[0])

	timeout, err := cmd.Flags().GetDuration(flagTimeout)
	if err != nil || timeout <= 0 {
		timeout = defaultWaitTimeout
	}

	pollInterval, err := cmd.Flags().GetDuration(flagPollInterval)
	if err != nil || pollInterval <= 0 {
		pollInterval = defaultWaitPollInterval
	}

	projectRoot, err := resolveSchedulerProjectRoot(cmd)
	if err != nil {
		return err
	}

	parentCtx := cmd.Context()
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if parentCtx.Err() == context.Canceled {
		return errfmt.Errorf("scheduler wait canceled for job %s: %w", jobID, parentCtx.Err())
	}

	if err := verifySchedulerJobExists(parentCtx, cmd, projectRoot, jobID); err != nil {
		return err
	}

	waitCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	start := time.Now()
	history := newWaitHistoryProbe(projectRoot, jobID, start)
	ev, err := lifecycle.AwaitJobWithWALOrProbe(waitCtx, projectRoot, jobID, pollInterval, waitHistoryProbeInterval(pollInterval), history.probe)
	if err != nil {
		if waitCtx.Err() == context.DeadlineExceeded {
			return errfmt.Errorf("%w: %s (after %s)", ErrWaitTimeout, jobID, timeout)
		}
		if waitCtx.Err() == context.Canceled {
			return errfmt.Errorf("scheduler wait canceled for job %s: %w", jobID, waitCtx.Err())
		}
		return errfmt.Errorf("failed awaiting scheduler job %s: %w", jobID, err)
	}

	elapsed := time.Since(start)
	status := ev.ToStatus
	if status == emptyValue {
		status = defaultJobStatusComplete
	}

	res := &WaitResult{
		JobID:       jobID,
		Status:      status,
		Duration:    elapsed.Round(time.Millisecond).String(),
		DurationMs:  elapsed.Milliseconds(),
		Scope:       ev.Scope,
		CompletedAt: ev.Timestamp(),
	}

	return outputWaitResult(cmd, res)
}

// verifySchedulerJobExists fails fast with ErrObjectNotFound when waiting on a
// nonexistent scheduler job ID in an initialized ZQK project.
func verifySchedulerJobExists(ctx context.Context, cmd *cobra.Command, projectRoot, jobID string) error {
	if !fileutil.Exists(filepath.Join(projectRoot, paths.ProcessDir)) {
		return nil
	}

	var sp storagepkg.ObjectStorageProvider
	var secCtx *pkgctx.SecurityContext
	if proc, err := cli.NewProcessor(cmd); err == nil && proc != nil && proc.Storage() != nil {
		sp = proc.Storage()
		secCtx = proc.SecurityContext()
	} else {
		store, err := waitFileObjectStorageProvider(projectRoot, &storagepkg.FileObjectStorageOptions{
			SkipGlobalWiring: true,
		})
		if err != nil {
			logging.LogSwallowedError(err)
			return nil
		}
		sp = store
		secCtx = pkgctx.NewSystemSecurityContext()
	}

	exists, err := sp.Exists(ctx, secCtx, jobID)
	if err != nil {
		if errors.Is(err, storagepkg.ErrObjectNotFound) {
			return errfmt.Errorf("scheduler job %s: %w", jobID, storagepkg.ErrObjectNotFound)
		}
		return errfmt.Errorf("failed checking scheduler job %s: %w", jobID, err)
	}
	if !exists {
		return errfmt.Errorf("scheduler job %s: %w", jobID, storagepkg.ErrObjectNotFound)
	}
	return nil
}

func outputWaitResult(cmd *cobra.Command, res *WaitResult) error {
	format := cli.GetFormat(cmd)
	switch format {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, res)
	default:
		return outputWaitResultTable(cmd, res)
	}
}

func outputWaitResultTable(cmd *cobra.Command, res *WaitResult) error {
	var buf strings.Builder
	fmt.Fprintf(&buf, "Job ID:       %s\n", res.JobID)
	fmt.Fprintf(&buf, "Status:       %s\n", res.Status)
	fmt.Fprintf(&buf, "Duration:     %s\n", res.Duration)
	if !res.CompletedAt.IsZero() {
		fmt.Fprintf(&buf, "Completed At: %s\n", res.CompletedAt.Format(time.RFC3339))
	}
	if len(res.Scope) > 0 {
		buf.WriteString("Scope:\n")
		keys := make([]string, 0, len(res.Scope))
		for k := range res.Scope {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&buf, "  %s: %s\n", k, res.Scope[k])
		}
	}
	return cli.WriteOutput(cmd, []byte(buf.String()))
}
