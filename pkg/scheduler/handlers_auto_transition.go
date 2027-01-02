package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"sort"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/quality"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

type AutoTransitionHandler struct {
	storage storagepkg.ObjectStorageProvider
	logger  logging.Logger
}

func NewAutoTransitionHandler(storage storagepkg.ObjectStorageProvider) JobHandler {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	return &AutoTransitionHandler{
		storage: storage,
		logger:  logger,
	}
}

func collectAutoTransitionParentRefs(eventDataMap map[string]any) []string {
	var parentRefs []string
	for _, refKey := range []string{"backlog_item_refs", "requirement_refs"} {
		raw, ok := eventDataMap[refKey]
		if !ok || raw == nil {
			continue
		}
		switch arr := raw.(type) {
		case []any:
			for _, r := range arr {
				if s, ok := r.(string); ok && s != "" {
					parentRefs = append(parentRefs, s)
				}
			}
		case []string:
			for _, s := range arr {
				if s != "" {
					parentRefs = append(parentRefs, s)
				}
			}
		}
	}
	return parentRefs
}

func (h *AutoTransitionHandler) collectCompleteTestCaseHashes(objs []map[string]any) ([]string, bool) {
	var hashes []string
	for _, tc := range objs {
		tcStatus := objects.GetString(tc, objects.FieldKeyStatus)
		if tcStatus != "complete" && tcStatus != "passing" {
			return nil, false
		}
		if hash := objects.GetString(tc, objects.FieldKeyVerificationHash); hash != "" {
			hashes = append(hashes, objects.GetString(tc, objects.FieldKeyID)+":"+hash)
		}
	}
	return hashes, true
}

func (h *AutoTransitionHandler) updateParentVerificationHashAndMatrix(parentID, parentKind string, parentObj map[string]any, hashes []string) []error {
	if len(hashes) == 0 {
		return nil
	}
	sort.Strings(hashes)
	hasher := sha256.New()
	var errs []error
	for _, hashStr := range hashes {
		if _, err := hasher.Write([]byte(hashStr + "\n")); err != nil {
			SLog(h.logger).Error("hashing_error", err).Log()
			errs = append(errs, errfmt.Errorf("hashing error: %w", err))
		}
	}
	hashVal := hex.EncodeToString(hasher.Sum(nil))
	parentObj[objects.FieldKeyVerificationHash] = hashVal

	if parentKind != "requirement" {
		return errs
	}
	projectRoot := "."
	if getter, ok := h.storage.(interface{ GetProjectRoot() string }); ok {
		projectRoot = getter.GetProjectRoot()
	}
	csvPath := filepath.Join(projectRoot, "docs/quality/features_traceability.csv")
	profilePath := filepath.Join(projectRoot, "docs/quality/features_traceability_matrix_profile.yaml")
	if _, err1 := fileutil.Stat(csvPath); err1 == nil {
		if _, err2 := fileutil.Stat(profilePath); err2 == nil {
			setPairs := []string{"Delivered=Yes", "Verification Hash=" + hashVal}
			if _, updateErr := quality.UpdateMatrixCSVRow(csvPath, profilePath, "features_traceability", "Requirement ID", parentID, setPairs, nil, false, nil); updateErr != nil {
				SLog(h.logger).Error("matrix_update_error", updateErr).Log()
				errs = append(errs, errfmt.Errorf("failed to update matrix: %w", updateErr))
			}
		}
	}
	return errs
}

func (h *AutoTransitionHandler) processAutoTransitionParent(ctx context.Context, secCtx *pkgctx.SecurityContext, parentID string) []error {
	parentObj, err := h.storage.Read(ctx, secCtx, parentID)
	if err != nil {
		SLog(h.logger).Error("failed_read_parent", err).ParentID(parentID).Log()
		return []error{errfmt.Errorf("failed to read parent %s: %w", parentID, err)}
	}
	parentStatus := objects.GetString(parentObj, objects.FieldKeyStatus)
	parentKind := objects.GetString(parentObj, objects.FieldKeyKind)
	isTerminal, termErr := objects.GetGlobalLifecycleLoader().IsTerminalStatusForKind(parentKind, parentStatus)
	if termErr != nil {
		SLog(h.logger).Debug("lifecycle_terminal_check_failed").ParentID(parentID).WithError(termErr).Log()
	}
	if isTerminal {
		return nil
	}
	refKeyForParent := "backlog_item_refs"
	if parentKind == "requirement" {
		refKeyForParent = "requirement_refs"
	}
	filter := storagepkg.ListFilter{
		Kind: "test_case",
		Filters: map[string]any{
			refKeyForParent: map[string]any{string(storagepkg.OpHas): parentID},
		},
	}
	res, err := h.storage.List(ctx, secCtx, nil, filter)
	if err != nil {
		SLog(h.logger).Error("failed_list_children", err).ParentID(parentID).Log()
		return []error{errfmt.Errorf("failed to list children for %s: %w", parentID, err)}
	}
	if len(res.Objects) == 0 {
		return nil
	}
	hashes, allComplete := h.collectCompleteTestCaseHashes(res.Objects)
	if !allComplete {
		return nil
	}
	SLog(h.logger).Info("auto_transitioning_parent").ParentID(parentID).Log()
	parentObj[objects.FieldKeyStatus] = "complete"
	errs := h.updateParentVerificationHashAndMatrix(parentID, parentKind, parentObj, hashes)
	if err := h.storage.Update(ctx, secCtx, parentID, parentObj); err != nil {
		SLog(h.logger).Error("failed_to_auto_transition", err).ParentID(parentID).Log()
		errs = append(errs, errfmt.Errorf("failed to auto transition %s: %w", parentID, err))
	} else {
		projectRoot := ""
		if getter, ok := h.storage.(interface{ GetProjectRoot() string }); ok {
			projectRoot = getter.GetProjectRoot()
		}
		lifecycle.EnsureStatusTransitionInWAL(projectRoot, parentKind, parentID, parentStatus, "complete")
	}
	return errs
}

func (h *AutoTransitionHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	SLog(h.logger).Info("auto_transition_job_start").JobID(job.ID).Log()

	eventData := ctx.Value(evtDataKey{})
	if eventData == nil {
		SLog(h.logger).Warn("no_event_data_for_auto_transition").Log()
		return nil
	}
	eventDataMap, ok := eventData.(map[string]any)
	if !ok {
		return errfmt.Errorf("invalid event data format")
	}
	status := objects.GetString(eventDataMap, objects.FieldKeyStatus)
	if status != "complete" && status != "passing" {
		return nil
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	var errs []error
	for _, parentID := range collectAutoTransitionParentRefs(eventDataMap) {
		errs = append(errs, h.processAutoTransitionParent(ctx, secCtx, parentID)...)
	}
	return errors.Join(errs...)
}
