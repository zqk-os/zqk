package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	submitJobIDPrefix          = "SCH-%d"
	submitExecutionModeOneTime = "one_time"
	submitStatusActive         = "active"
	submitOriginProject        = "zqk"
	submitOriginSystem         = "zqk"
)

const submitSystemAccountID = pkgctx.SystemAccountID

// NewSubmitCmd creates the submit command
func NewSubmitCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Submit a command as a background job to the scheduler",
		"Submit a command to run as a background job in the scheduler.",
		"",
		"This creates a one-time scheduler job that executes immediately. The job runs",
		"in the background and you can check its status using '"+paths.CLICommandName+" scheduler activity'",
		"or '"+paths.CLICommandName+" scheduler history'.",
		"",
		"The command is executed using run_wrapper, which provides:",
		"- Progress tracking (stdout/stderr capture)",
		"- Timeout management",
		"- Retry logic",
		"- Execution metrics",
	).
		AddExample("Submit a simple command", "%s scheduler submit \"echo hello world\"").
		AddExample("Submit a command with arguments", "%s scheduler submit \""+paths.CLIUsage("system", "aggregate-audit")+"\" --window 24h --delete").
		AddExample("Submit with timeout and working directory", "%s scheduler submit \"make build\" --max-runtime 600 --workdir /path/to/project").
		AddExample("Submit with environment variables", "%s scheduler submit \"npm test\" --env \"NODE_ENV=test\" --env \"CI=true\"").
		AddExample("Submit with retry on failure", "%s scheduler submit \"curl https://api.example.com/data\" --retry 3").
		ExcludeCommonFlags()

	submitCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSchedulerSubmitCommandBuilder(), &cobra.Command{
		Use:  "submit <command> [args...]",
		Args: cobra.MinimumNArgs(1),
	})
	cli.BindAsyncProgress(submitCmd, runSubmit)

	// Apply help builder to command
	helpBuilder.ApplyToCommand(submitCmd)

	// Flags may already come from DNA (scheduler/submit_command.yaml). Only add
	// when the builder is still a stub so generate-command-builders does not panic
	// on "flag redefined".
	ensureSubmitFlags(submitCmd)

	cli.AddCommonFlags(submitCmd)
	return submitCmd
}

func ensureSubmitFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	if f.Lookup("max-runtime") == nil {
		f.IntP("max-runtime", "t", 0, "Maximum runtime in seconds (0 = no timeout, default: 3600)")
	}
	if f.Lookup("workdir") == nil {
		f.StringP("workdir", "w", "", "Working directory for command execution")
	}
	if f.Lookup("env") == nil {
		// Must match generated builder (StringArray). GetStringSlice silently
		// returns empty when the flag was registered as StringArray — that
		// dropped every --env on the live CLI path.
		// swarm LLM env inheritance via submit.
		f.StringArrayP("env", "e", []string{}, "Environment variables (format: KEY=VALUE, can be specified multiple times)")
	}
	if f.Lookup("retry") == nil {
		f.IntP("retry", "r", 0, "Number of retry attempts on failure (default: 0)")
	}
	if f.Lookup("retry-delay") == nil {
		f.Int("retry-delay", 5, "Delay between retries in seconds (default: 5)")
	}
	if f.Lookup("title") == nil {
		f.String("title", "", "Job title (default: auto-generated from command)")
	}
	if f.Lookup("description") == nil {
		f.String("description", "", "Job description (default: auto-generated)")
	}
	if f.Lookup("id") == nil {
		f.String("id", "", "Job ID (default: auto-generated)")
	}
	if f.Lookup("execution-mode") == nil {
		f.String("execution-mode", submitExecutionModeOneTime, "Execution mode (one_time, reusable)")
	}
	if f.Lookup("run-now") == nil {
		f.Bool("run-now", false, "Execute the submitted job synchronously on demand without requiring a running daemon")
	}
	if f.Lookup("local") == nil {
		f.Bool("local", false, "Alias for --run-now: execute synchronously in-process without a daemon")
	}
}

func runSubmit(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return errfmt.Errorf("requires at least 1 command argument")
	}
	submitCtx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), 30*time.Second)
	defer cancel()

	cliCtx := cli.GetContext(cmd)
	if cliCtx == nil {
		return errfmt.Errorf("failed to get context")
	}

	done := make(chan error, 1)
	bud := goroutinelabels.DefaultBudget()
	submitBuilder := goroutinelabels.NewGoroutine("scheduler_submit_job", "submitting job to scheduler")
	if bud != nil {
		submitBuilder = submitBuilder.WithBudget(bud)
	}
	submitBuilder.StartSimple(func() {
		done <- submitJob(cliCtx, cmd, args)
	})

	select {
	case err := <-done:
		return err
	case <-submitCtx.Done():
		diagnosticsDir := zqkenv.DiagnosticsDir().Get()
		if diagnosticsDir == emptyValue {
			projectRoot := emptyValue
			if cliCtx != nil && cliCtx.ProjectRoot != emptyValue {
				projectRoot = cliCtx.ProjectRoot
			} else if cmd != nil {
				if r, err := cli.ResolveCommandProjectRoot(cmd); err == nil && r != emptyValue {
					projectRoot = r
				}
			}
			if projectRoot != emptyValue {
				diagnosticsDir = filepath.Join(projectRoot, paths.ProjectDataDir, "diagnostics")
			}
		}
		if diagnosticsDir != emptyValue {
			if err := captureDiagnostics(diagnosticsDir, "scheduler_submit_timeout"); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Warning: Failed to capture diagnostics: %v\n", err)
			}
		}
		return errfmt.Errorf("scheduler submit timed out after 30 seconds - operation may be hanging. Diagnostics captured to %s", diagnosticsDir)
	}
}

type submitJobOptions struct {
	command            string
	commandArgs        []string
	timeout            int
	workdir            string
	envVars            map[string]string
	retryCount         int
	retryDelay         int
	title              string
	description        string
	callbackCompletion string
	callbackFailure    string
	jobID              string
	executionMode      string
	runNow             bool
}

func parseSubmitJobOptions(cmd *cobra.Command, args []string, now time.Time) (*submitJobOptions, error) {
	if len(args) == 0 {
		return nil, errfmt.Errorf("requires at least 1 command argument")
	}
	command := args[0]
	commandArgs := args[1:]

	var f optionalFlagReader
	timeout := f.Int(cmd, "max-runtime")
	workdir := f.String(cmd, "workdir")
	retryCount := f.Int(cmd, "retry")
	retryDelay := f.Int(cmd, "retry-delay")
	title := f.String(cmd, "title")
	description := f.String(cmd, "description")
	callbackCompletion := f.String(cmd, "callback-completion")
	callbackFailure := f.String(cmd, "callback-failure")
	jobID := f.String(cmd, "id")
	executionMode := f.String(cmd, "execution-mode")
	runNow := f.Bool(cmd, "run-now") || f.Bool(cmd, "local")
	if err := f.Err(); err != nil {
		return nil, err
	}

	if timeout == 0 {
		timeout = 3600 // Default 1 hour timeout
	}
	envSlice := submitEnvFlagValues(cmd)
	envVars := make(map[string]string, len(envSlice))
	for _, envStr := range envSlice {
		parts := strings.SplitN(envStr, "=", 2)
		if len(parts) != 2 {
			return nil, errfmt.Errorf("invalid environment variable format: %s (expected KEY=VALUE)", envStr)
		}
		envVars[parts[0]] = parts[1]
	}

	if jobID == emptyValue {
		jobID = newSubmitJobID(now)
	}
	if executionMode == emptyValue {
		executionMode = submitExecutionModeOneTime
	}

	if title == emptyValue {
		title = fmt.Sprintf("Background job: %s", command)
		if len(commandArgs) > 0 {
			argCount := 3
			if len(commandArgs) < 3 {
				argCount = len(commandArgs)
			}
			title += " " + strings.Join(commandArgs[:argCount], " ")
			if len(commandArgs) > 3 {
				title += "..."
			}
		}
	}
	if description == emptyValue {
		cmdLine := command
		if len(commandArgs) > 0 {
			cmdLine += " " + strings.Join(commandArgs, " ")
		}
		description = fmt.Sprintf("Background job submitted via CLI: %s", cmdLine)
	}

	return &submitJobOptions{
		command:            command,
		commandArgs:        commandArgs,
		timeout:            timeout,
		workdir:            workdir,
		envVars:            envVars,
		retryCount:         retryCount,
		retryDelay:         retryDelay,
		title:              title,
		description:        description,
		callbackCompletion: callbackCompletion,
		callbackFailure:    callbackFailure,
		jobID:              jobID,
		executionMode:      executionMode,
		runNow:             runNow,
	}, nil
}

func buildSubmitJobData(opts *submitJobOptions, now time.Time) map[string]any {
	jobData := map[string]any{
		objects.FieldKeyID:                opts.jobID,
		objects.FieldKeyKind:              schedulerKindJob,
		objects.FieldKeySchemaVersion:     objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:            submitStatusActive,
		objects.FieldKeyJobType:           schedulerJobTypeRunWrapper,
		objects.FieldKeyTriggerType:       schedulerTriggerImmediate,
		objects.FieldKeyCategory:          schedulerpkg.CategoryManual,
		objects.FieldKeyPriority:          schedulerpkg.JobPriorityHigh,
		objects.FieldKeyExecutionMode:     opts.executionMode,
		objects.FieldKeyMaxRuntimeSeconds: opts.timeout,
		objects.FieldKeyEnabled:           true,
		objects.FieldKeyTitle:             opts.title,
		objects.FieldKeyDescription:       opts.description,
		objects.FieldKeyCommand:           opts.command,
		objects.FieldKeyCommandArgs:       opts.commandArgs,
		objects.FieldKeyRetryCount:        opts.retryCount,
		objects.FieldKeyRetryDelaySeconds: opts.retryDelay,
		objects.FieldKeyCreatedAt:         now.Format(time.RFC3339),
		objects.FieldKeyCreatedBy:         submitSystemAccountID,
		objects.FieldKeyUpdatedAt:         now.Format(time.RFC3339),
		objects.FieldKeyUpdatedBy:         submitSystemAccountID,
		objects.FieldKeyOriginProject:     submitOriginProject,
		objects.FieldKeyOriginSystem:      submitOriginSystem,
	}
	if opts.workdir != emptyValue {
		jobData[objects.FieldKeyWorkingDirectory] = opts.workdir
	}
	if len(opts.envVars) > 0 {
		jobData[objects.FieldKeyEnvironmentVariables] = opts.envVars
	}
	if opts.callbackCompletion != emptyValue {
		jobData[objects.FieldKeyCallbackOnCompletion] = opts.callbackCompletion
	}
	if opts.callbackFailure != emptyValue {
		jobData[objects.FieldKeyCallbackOnError] = opts.callbackFailure
	}
	return jobData
}

func reuseExistingOneTimeJob(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageProvider storage.ObjectStorageProvider,
	cmd *cobra.Command,
	projectRoot string,
	opts *submitJobOptions,
) error {
	// Update the existing job: reset enabled, revive archived→active, update timestamps/command
	updates := map[string]any{
		objects.FieldKeyEnabled:  true,
		objects.FieldKeyStatus:   submitStatusActive,
		objects.FieldKeyPriority: schedulerpkg.JobPriorityHigh,
	}
	if opts.command != emptyValue {
		updates[objects.FieldKeyCommand] = opts.command
	}
	if len(opts.commandArgs) > 0 {
		updates[objects.FieldKeyCommandArgs] = opts.commandArgs
	}
	if opts.title != emptyValue {
		updates[objects.FieldKeyTitle] = opts.title
	}
	if opts.description != emptyValue {
		updates[objects.FieldKeyDescription] = opts.description
	}
	if opts.timeout > 0 {
		updates[objects.FieldKeyMaxRuntimeSeconds] = opts.timeout
	}
	if opts.workdir != emptyValue {
		updates[objects.FieldKeyWorkingDirectory] = opts.workdir
	}
	if len(opts.envVars) > 0 {
		updates[objects.FieldKeyEnvironmentVariables] = opts.envVars
	}
	if opts.callbackCompletion != emptyValue {
		updates[objects.FieldKeyCallbackOnCompletion] = opts.callbackCompletion
	}
	if opts.callbackFailure != emptyValue {
		updates[objects.FieldKeyCallbackOnError] = opts.callbackFailure
	}

	// Use the id field value as the object ID for Update()
	// For CAS objects, storage.Update() will handle the ID->hash mapping internally
	if err := storageProvider.Update(ctx, secCtx, opts.jobID, updates); err != nil {
		return errfmt.Newf("failed to update existing scheduler job").Wrap(err)
	}
	flushSubmittedSchedulerJob(storageProvider, projectRoot)

	out := clipkg.NewParagraphBuilder().
		AddLinef("Reusing existing job: %s (updated for new run)", opts.jobID).
		AddLineWithIndentf(2, "Command: %s", opts.command).
		AddIf(len(opts.commandArgs) > 0, " "+strings.Join(opts.commandArgs, " "))
	out.AddLine("").AddLineWithIndentf(2, "Timeout: %d seconds", opts.timeout).
		BlankLine().
		AddLinef(paths.RewriteCanonicalCLIInvocations("View status: zqk scheduler activity --job-id %s"), opts.jobID).
		AddLinef(paths.RewriteCanonicalCLIInvocations("View history: zqk scheduler history --job-id %s"), opts.jobID)
	if err := cli.WriteOutput(cmd, []byte(out.Build())); err != nil {
		return err
	}

	if opts.runNow {
		return runSubmittedJobOnDemand(ctx, storageProvider, projectRoot, opts.jobID)
	}
	triggerQueue := schedulerpkg.NewJobTriggerQueue(projectRoot)
	if err := triggerQueue.EnqueueTriggerRequestWithOrigin(opts.jobID, schedulerpkg.TriggerOriginCLISubmit); err != nil {
		return errfmt.Newf("failed to enqueue trigger request").Wrap(err)
	}
	return nil
}

func createAndTriggerNewSubmitJob(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageProvider storage.ObjectStorageProvider,
	cmd *cobra.Command,
	projectRoot string,
	opts *submitJobOptions,
	jobData map[string]any,
) error {
	jobID := opts.jobID
	// Create the job (retry once if ID collision occurs)
	var createErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			jobID = newSubmitJobID(time.Now().UTC())
			jobData[objects.FieldKeyID] = jobID
		}
		createErr = storageProvider.Create(ctx, secCtx, jobData)
		if createErr == nil {
			break
		}
		if errors.Is(createErr, storage.ErrObjectExists) || strings.Contains(createErr.Error(), "already exists") {
			continue
		}
		return errfmt.Newf("failed to create scheduler job").Wrap(createErr)
	}
	if createErr != nil {
		return errfmt.Newf("failed to create scheduler job after retries").Wrap(createErr)
	}
	flushSubmittedSchedulerJob(storageProvider, projectRoot)

	if opts.runNow {
		if err := runSubmittedJobOnDemand(ctx, storageProvider, projectRoot, jobID); err != nil {
			return err
		}
	} else {
		// Immediate jobs only run once the daemon receives a trigger request; without
		// this the job object is created but never executes (no history, no metrics).
		triggerQueue := schedulerpkg.NewJobTriggerQueue(projectRoot)
		if err := triggerQueue.EnqueueTriggerRequestWithOrigin(jobID, schedulerpkg.TriggerOriginCLISubmit); err != nil {
			return errfmt.Newf("failed to enqueue trigger request").Wrap(err)
		}
	}

	// Output job ID (POL-CODE-007 / MCP: cli.WriteOutput for test capture)
	out := clipkg.NewParagraphBuilder().
		AddLinef("Job submitted: %s", jobID).
		AddLineWithIndentf(2, "Command: %s", opts.command).
		AddIf(len(opts.commandArgs) > 0, " "+strings.Join(opts.commandArgs, " ")).
		AddLine("").AddLineWithIndentf(2, "Timeout: %d seconds", opts.timeout)
	if opts.workdir != emptyValue {
		out.AddLineWithIndentf(2, "Working directory: %s", opts.workdir)
	}
	if opts.retryCount > 0 {
		out.AddLineWithIndentf(2, "Retries: %d (delay: %d seconds)", opts.retryCount, opts.retryDelay)
	}
	out.BlankLine().
		AddLinef(paths.RewriteCanonicalCLIInvocations("View status: zqk scheduler activity --job-id %s"), jobID).
		AddLinef(paths.RewriteCanonicalCLIInvocations("View history: zqk scheduler history --job-id %s"), jobID)

	return cli.WriteOutput(cmd, []byte(out.Build()))
}

func submitJob(cliCtx *cli.Context, cmd *cobra.Command, args []string) error {
	ctx := pkgctx.NewSystemContext()

	projectRoot, err := cli.ResolveCommandProjectRoot(cmd)
	if err != nil {
		return err
	}

	storageProvider, err := storage.GetGlobalStorageProviderCache().GetOrCreate(ctx, projectRoot)
	if err != nil {
		return err
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	// Use nanosecond resolution so concurrent CLI processes cannot overwrite a
	// submission merely because they started within the same wall-clock second.
	now := time.Now().UTC()
	opts, err := parseSubmitJobOptions(cmd, args, now)
	if err != nil {
		return err
	}
	jobData := buildSubmitJobData(opts, now)

	// Check if a job with this ID already exists (for one_time jobs, reuse existing)
	// This prevents creating duplicate objects - instead update the existing job
	existingJobs, listErr := storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{
		Kind:    schedulerKindJob,
		Filters: map[string]any{objects.FieldKeyID: opts.jobID},
		Limit:   1,
	})
	if listErr == nil && len(existingJobs.Objects) > 0 {
		existingJob := existingJobs.Objects[0]
		existingMode, _ := existingJob[objects.FieldKeyExecutionMode].(string)
		if existingMode == submitExecutionModeOneTime {
			return reuseExistingOneTimeJob(ctx, secCtx, storageProvider, cmd, projectRoot, opts)
		}
		return errfmt.Errorf("scheduler job with ID %s already exists (execution_mode: %s). Use a different ID or update the existing job", opts.jobID, existingMode)
	}

	return createAndTriggerNewSubmitJob(ctx, secCtx, storageProvider, cmd, projectRoot, opts, jobData)
}

func runSubmittedJobOnDemand(ctx context.Context, storageProvider storage.ObjectStorageProvider, projectRoot, jobID string) error {
	sched := schedulerpkg.NewSchedulerWithProjectRoot(storageProvider, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), projectRoot, nil).(*schedulerpkg.Scheduler)
	runCtx := schedulerpkg.ContextWithTriggerOrigin(ctx, schedulerpkg.TriggerOriginCLISubmit)
	if err := sched.RunJobNow(runCtx, jobID); err != nil {
		return errfmt.Newf("failed to execute submitted job %s on demand", jobID).Wrap(err)
	}
	return nil
}

func newSubmitJobID(now time.Time) string {
	return fmt.Sprintf(submitJobIDPrefix, now.UnixNano())
}

func flushSubmittedSchedulerJob(provider storage.ObjectStorageProvider, projectRoot string) {
	flushCtx, cancel := storage.DurabilityFlushContext()
	defer cancel()
	if err := storage.EnsureCLIObjectMutationVisibleForProvider(flushCtx, provider, projectRoot, []string{schedulerKindJob}); err != nil {
		logging.LogSwallowedError(err)
	}
}

// submitEnvFlagValues reads --env from the live command flag type.
// Generated CLI builders register StringArray; some unit tests still register
// StringSlice. Prefer GetStringArray, then fall back so both paths work.
func submitEnvFlagValues(cmd *cobra.Command) []string {
	if cmd == nil || cmd.Flags().Lookup("env") == nil {
		return nil
	}
	if values, err := cmd.Flags().GetStringArray("env"); err == nil {
		return values
	}
	values, err := cmd.Flags().GetStringSlice("env")
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	return values
}
