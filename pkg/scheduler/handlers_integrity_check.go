package scheduler

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
)

// Log events for integrity_check handler (POL-CODE-007 stable keys).
const (
	LogEventIntegrityCheckJobStart           = JobTypeIntegrityCheck + "_job_start"
	LogEventIntegrityCheckProcessing         = JobTypeIntegrityCheck + "_processing"
	LogEventIntegrityCheckCommandFailed      = JobTypeIntegrityCheck + "_command_failed"
	LogEventIntegrityCheckCriticalViolations = JobTypeIntegrityCheck + "_critical_violations"
	LogEventIntegrityCheckJobCompleted       = JobTypeIntegrityCheck + "_job_completed"
)

// integrityCheckCommandArgs is the scheduler subprocess for cache/hash repair.
// --fast (or --check-refs=false) cannot combine with --auto-fix/--force
// (check_fast_contract). Fixes still batch via --auto-fix-scheduler.
func integrityCheckCommandArgs() []string {
	return []string{"system", "check", "--auto-fix", "--auto-fix-scheduler"}
}

// IntegrityCheckHandler handles integrity check jobs for caches and hash indexes
type IntegrityCheckHandler struct {
	storage storagepkg.ObjectStorageProvider
	logger  logging.Logger
}

// NewIntegrityCheckHandler creates a new integrity check handler
// NewIntegrityCheckHandler creates a new integrity check handler
func NewIntegrityCheckHandler(storage storagepkg.ObjectStorageProvider) IntegrityCheckHandlerInterface {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	return &IntegrityCheckHandler{
		storage: storage,
		logger:  logger,
	}
}

// Execute executes integrity checks on caches and hash indexes
func (h *IntegrityCheckHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	return RunIntegrityCheckViaPipeline(ctx, h, job)
}

func (h *IntegrityCheckHandler) resolveIntegrityCheckProjectRoot() (string, error) {
	var projectRoot string
	if fileStorage, ok := h.storage.(*storagepkg.FileObjectStorage); ok {
		projectRoot = fileStorage.GetProjectRoot()
	}
	if projectRoot != emptyValue {
		return projectRoot, nil
	}
	wd, err := fileutil.Getwd()
	if err != nil {
		return "", errfmt.Newf("failed to get working directory").Wrap(err)
	}
	projectRoot = paths.ResolveProjectRoot(wd)
	if projectRoot == emptyValue {
		return "", errfmt.Errorf("project root not found - storage must be initialized with explicit project root")
	}
	return projectRoot, nil
}

func extractValidatedCallbackIDs(raw any) []string {
	var out []string
	switch v := raw.(type) {
	case []string:
		for _, s := range v {
			if validCallbackJobIDRe.MatchString(s) && !strings.Contains(s, "..") {
				out = append(out, s)
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && validCallbackJobIDRe.MatchString(s) && !strings.Contains(s, "..") {
				out = append(out, s)
			}
		}
	}
	return out
}

func extractIntegrityCheckTargets(ctx context.Context) ([]string, []string) {
	eventData := ctx.Value(evtDataKey{})
	if eventData == nil {
		return nil, nil
	}
	eventDataMap, ok := eventData.(map[string]any)
	if !ok {
		return nil, nil
	}
	var targetKinds []string
	if kindsInterface, ok := eventDataMap["kinds"]; ok {
		targetKinds = extractValidatedCallbackIDs(kindsInterface)
	}
	var targetIDs []string
	if idsInterface, ok := eventDataMap["object_ids"]; ok {
		targetIDs = extractValidatedCallbackIDs(idsInterface)
	}
	return targetKinds, targetIDs
}

func computeIntegrityCheckTimeoutSeconds(job *ScheduledJob) int {
	timeoutSeconds := job.MaxRuntimeSeconds
	when.When(func() bool { return timeoutSeconds <= 0 }).Then(func() {
		timeoutSeconds = 1500 // 25 minutes default
	}).OrElse(func() {
		timeoutSeconds = int(float64(timeoutSeconds) * 0.95)
		if timeoutSeconds < 60 {
			timeoutSeconds = 60
		}
	}).Run()
	return timeoutSeconds
}

// executeIntegrityCheckCore executes integrity checks.
// Called from RunIntegrityCheckViaPipeline NORMALIZE stage.
func (h *IntegrityCheckHandler) executeIntegrityCheckCore(ctx context.Context, job *ScheduledJob) error {
	SLog(h.logger).Info(LogEventIntegrityCheckJobStart).
		JobID(job.ID).
		Log()

	projectRoot, err := h.resolveIntegrityCheckProjectRoot()
	if err != nil {
		return err
	}

	targetKinds, targetIDs := extractIntegrityCheckTargets(ctx)
	checkArgs := integrityCheckCommandArgs()
	checkArgs = append(checkArgs, "--timeout", fmt.Sprintf("%ds", computeIntegrityCheckTimeoutSeconds(job)))
	if len(targetIDs) > 0 {
		checkArgs = append(checkArgs, targetIDs...)
	} else if len(targetKinds) > 0 {
		checkArgs = append(checkArgs, targetKinds...)
	}

	zqkBin := resolveSchedulerCLIBinary(projectRoot)
	SLog(h.logger).Info(LogEventIntegrityCheckProcessing).
		JobID(job.ID).
		ProjectRoot(projectRoot).
		String("command", fmt.Sprintf("%s %s", zqkBin, strings.Join(checkArgs, " "))).
		String("target_kinds", strings.Join(targetKinds, ",")).
		String("target_ids", strings.Join(targetIDs, ",")).
		Log()

	cmd := execwrap.CommandContext(ctx, zqkBin, checkArgs...)
	cmd.Dir = projectRoot
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("%s=%s", zqkenv.ProjectRoot().Name(), projectRoot),
	)

	output, err := cmd.CombinedOutput()
	if err != nil {
		SLog(h.logger).Error(LogEventIntegrityCheckCommandFailed, err).
			JobID(job.ID).
			ProjectRoot(projectRoot).
			String("output", string(output)).
			Log()
		return errfmt.Newf("integrity check failed").Wrap(err)
	}

	outputStr := string(output)
	if strings.Contains(outputStr, "Tier 1") || strings.Contains(outputStr, "blocking") {
		SLog(h.logger).Warn(LogEventIntegrityCheckCriticalViolations).
			JobID(job.ID).
			ProjectRoot(projectRoot).
			String("output", outputStr).
			Log()
	}

	SLog(h.logger).Info(LogEventIntegrityCheckJobCompleted).
		JobID(job.ID).
		ProjectRoot(projectRoot).
		String("output_length", fmt.Sprintf("%d", len(outputStr))).
		Log()

	return nil
}
