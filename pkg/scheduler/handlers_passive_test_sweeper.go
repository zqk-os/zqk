package scheduler

import (
	"context"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testrunner"
)

// JobTypePassiveTestSweeper defines the job_type for background test sweeping.
const JobTypePassiveTestSweeper = "passive_test_sweeper"

// PassiveTestSweeperHandler passively checks in_progress backlog items with linked test cases,
// runs their verification suites, and cascades Shockwave criteria status.
type PassiveTestSweeperHandler struct {
	storage     storagepkg.ObjectStorageProvider
	projectRoot string
	logger      logging.Logger
}

// NewPassiveTestSweeperHandler creates a new passive test sweeper handler.
func NewPassiveTestSweeperHandler(storage storagepkg.ObjectStorageProvider, projectRoot string, logger logging.Logger) JobHandler {
	if logger == nil {
		logger = logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	}
	return &PassiveTestSweeperHandler{
		storage:     storage,
		projectRoot: projectRoot,
		logger:      logger,
	}
}

func collectInProgressBacklogItems(objs []map[string]any) []map[string]any {
	var inProgressBLIs []map[string]any
	for _, obj := range objs {
		if status, _ := obj[objects.FieldKeyStatus].(string); status == objects.ObjectStatusInProgress {
			inProgressBLIs = append(inProgressBLIs, obj)
		}
	}
	return inProgressBLIs
}

func collectMatchingTestCasesForSweeper(inProgressBLIs, testCases []map[string]any) map[string]map[string]any {
	testCasesToRun := make(map[string]map[string]any)
	byBacklogItem := make(map[string][]map[string]any)
	byCriterion := make(map[string][]map[string]any)
	for _, tc := range testCases {
		if tcStatus, _ := tc[objects.FieldKeyStatus].(string); tcStatus == objects.ObjectStatusComplete {
			continue
		}
		if tcID, _ := tc[objects.FieldKeyID].(string); tcID != "" {
			for _, b := range toStringSlice(tc[objects.FieldKeyBacklogItemRefs]) {
				byBacklogItem[b] = append(byBacklogItem[b], tc)
			}
			for _, crit := range toStringSlice(tc[objects.FieldKeyCriteriaRefs]) {
				if crit != "" {
					byCriterion[crit] = append(byCriterion[crit], tc)
				}
			}
		}
	}
	for _, bli := range inProgressBLIs {
		bliID, _ := bli[objects.FieldKeyID].(string)
		for _, tc := range byBacklogItem[bliID] {
			tcID, _ := tc[objects.FieldKeyID].(string)
			testCasesToRun[tcID] = tc
		}
		for _, crit := range toStringSlice(bli[objects.FieldKeyCriteriaRefs]) {
			for _, tc := range byCriterion[crit] {
				tcID, _ := tc[objects.FieldKeyID].(string)
				testCasesToRun[tcID] = tc
			}
		}
	}
	return testCasesToRun
}

func (h *PassiveTestSweeperHandler) runSweeperTestCases(ctx context.Context, testCases map[string]map[string]any) (int, int) {
	sweptCount := 0
	passedCount := 0
	for tcID := range testCases {
		sweptCount++
		opts := testrunner.RunOptions{Timeout: 45 * time.Second}
		runRes, runErr := testrunner.RunTestCase(ctx, h.storage, h.projectRoot, tcID, opts)
		if runErr != nil {
			SLog(h.logger).Warn("passive_test_sweeper_tc_run_error").
				ObjectID(tcID).
				WithError(runErr).
				Log()
			continue
		}
		if runRes != nil && runRes.PassedCriteria > 0 && runRes.FailedCriteria == 0 {
			passedCount++
			SLog(h.logger).Info("passive_test_sweeper_tc_passed").
				ObjectID(tcID).
				Count(runRes.PassedCriteria).
				Log()
		}
	}
	return sweptCount, passedCount
}

// Execute scans for in_progress BLIs, finds linked test cases, and executes them.
func (h *PassiveTestSweeperHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	SLog(h.logger).Info("passive_test_sweeper_started").JobID(job.ID).Log()
	if h.storage == nil {
		return nil
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	res, err := h.storage.List(ctx, secCtx, storageCtx, storagepkg.ListFilter{Kind: objects.KindBacklogItem})
	if err != nil || res == nil {
		SLog(h.logger).Warn("passive_test_sweeper_list_blis_failed").WithError(err).Log()
		return nil
	}
	inProgressBLIs := collectInProgressBacklogItems(res.Objects)
	if len(inProgressBLIs) == 0 {
		SLog(h.logger).Debug("passive_test_sweeper_no_in_progress_blis").Log()
		return nil
	}

	tcRes, err := h.storage.List(ctx, secCtx, storageCtx, storagepkg.ListFilter{Kind: objects.KindTestCase})
	if err != nil || tcRes == nil {
		SLog(h.logger).Warn("passive_test_sweeper_list_test_cases_failed").WithError(err).Log()
		return nil
	}
	testCasesToRun := collectMatchingTestCasesForSweeper(inProgressBLIs, tcRes.Objects)
	if len(testCasesToRun) == 0 {
		SLog(h.logger).Debug("passive_test_sweeper_no_matching_test_cases").Log()
		return nil
	}

	sweptCount, passedCount := h.runSweeperTestCases(ctx, testCasesToRun)
	SLog(h.logger).Info("passive_test_sweeper_completed").
		Count(sweptCount).
		Int("passed", passedCount).
		Log()
	return nil
}

func toStringSlice(val any) []string {
	if val == nil {
		return nil
	}
	switch v := val.(type) {
	case []string:
		return v
	case []any:
		var res []string
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				res = append(res, s)
			}
		}
		return res
	}
	return nil
}
