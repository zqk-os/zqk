package projecttemp

import (
	"errors"
	"io"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func discardLogger() logging.Logger {
	return logging.NewLogger(io.Discard, logging.InfoLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))
}

// NewIsolatedRootStripPipeline builds the standard two-stage strip: guard (empty / git) then layout removal.
// Metrics are disabled (discard logger, no metrics sink) so nested use inside storage's larger teardown pipeline
// does not double-count.
func NewIsolatedRootStripPipeline() *pipeline.Pipeline {
	return pipeline.NewBuilder(PipelineKindIsolatedRootStrip, discardLogger()).
		AddStage(StageGuardStripPreconditions, stageGuardStripPreconditions()).
		AddStage(StageStripZQKLayout, stageStripZQKLayout()).
		Build()
}

func isUnsafeStripRoot(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == emptyValue {
		return true
	}
	clean := filepath.Clean(trimmed)
	return clean == "." || clean == ".." || clean == string(filepath.Separator) || filepath.Dir(clean) == clean
}

func stageGuardStripPreconditions() pipeline.StageFunc {
	return func(pctx *pipeline.Context, payload any) (any, error) {
		root, _ := payload.(string)
		if isUnsafeStripRoot(root) {
			pctx.Outcome[OutcomeStripSkippedEmpty] = true
			return payload, nil
		}
		if IsProbableGitWorktreeRoot(root) {
			pctx.Outcome[OutcomeStripSkippedGitWorktree] = true
		}
		return payload, nil
	}
}

func outcomeSkipStrip(pctx *pipeline.Context) bool {
	if pctx == nil || pctx.Outcome == nil {
		return false
	}
	if v, ok := pctx.Outcome[OutcomeStripSkippedEmpty].(bool); ok && v {
		return true
	}
	if v, ok := pctx.Outcome[OutcomeStripSkippedGitWorktree].(bool); ok && v {
		return true
	}
	return false
}

func isRetryableDirNotEmptyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST) || errors.Is(err, syscall.EBUSY) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "directory not empty") || strings.Contains(msg, "file exists") || strings.Contains(msg, "resource busy")
}

func removeAllWithRetry(target string, maxAttempts int, backoff time.Duration) error {
	return removeAllWithRetryFn(target, maxAttempts, backoff, fileutil.RemoveAll)
}

func removeAllWithRetryFn(target string, maxAttempts int, backoff time.Duration, removeFn func(string) error) error {
	if maxAttempts <= 0 {
		maxAttempts = 10
	}
	if backoff <= 0 {
		backoff = 25 * time.Millisecond
	}
	var err error
	for attempt := range maxAttempts {
		err = removeFn(target)
		if err == nil || !isRetryableDirNotEmptyError(err) {
			return err
		}
		if attempt < maxAttempts-1 {
			time.Sleep(backoff)
		}
	}
	return err
}

func stageStripZQKLayout() pipeline.StageFunc {
	return func(pctx *pipeline.Context, payload any) (any, error) {
		if outcomeSkipStrip(pctx) {
			return nil, nil
		}
		root, ok := payload.(string)
		if !ok || root == emptyValue {
			return nil, nil
		}
		if err := removeAllWithRetry(datacell.ProcessPrimaryDir(root), 10, 25*time.Millisecond); err != nil {
			return nil, err
		}
		if err := removeAllWithRetry(filepath.Join(root, paths.ProjectDataDir), 10, 25*time.Millisecond); err != nil {
			return nil, err
		}
		return nil, nil
	}
}

// RunIsolatedRootStrip runs [NewIsolatedRootStripPipeline] for projectRoot. It is safe for import from
// pkg/validation and other packages that cannot depend on pkg/storage.
func RunIsolatedRootStrip(projectRoot string) error {
	pl := NewIsolatedRootStripPipeline()
	pctx := &pipeline.Context{Ctx: pkgctx.NewSystemContext(), Outcome: make(map[string]any)}
	_, err := pl.Run(pctx, projectRoot)
	return err
}
