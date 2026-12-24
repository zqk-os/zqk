package lifecycle

import (
	"context"
	"fmt"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

// ApplyComputeHooks applies any dynamic field computations based on status transitions.
func ApplyComputeHooks(ctx context.Context, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, req TransitionRequest, updates map[string]any) {
	if req.Kind == objects.KindBacklogItem && req.ToStatus == statusComplete {
		applyBacklogCompletionEffortHook(ctx, provider, secCtx, req, updates)
	}
	if req.Kind == objects.KindBacklogItem {
		detectUnplannedBacklogWorkHook(ctx, provider, secCtx, req)
	}
	if req.ToStatus == "validation_requested" {
		dispatchValidationRequestedHook(req)
	}
	if req.ToStatus == "verification_ready" {
		dispatchVerificationReadyHook(provider, secCtx, req)
	}
	if req.Kind == objects.KindPriorityPlan && req.ToStatus == statusComplete {
		promoteActiveOrderOnPlanCompleteHook(provider, secCtx, req)
	}
}

func applyBacklogCompletionEffortHook(ctx context.Context, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, req TransitionRequest, updates map[string]any) {
	obj, err := provider.Read(ctx, secCtx, req.ID)
	if err != nil {
		return
	}
	var estStr, actStr string
	if v, ok := updates[objects.FieldKeyEstimatedEffort]; ok {
		estStr = fmt.Sprintf("%v", v)
	} else if v, ok := obj[objects.FieldKeyEstimatedEffort]; ok {
		estStr = fmt.Sprintf("%v", v)
	}

	if v, ok := updates[objects.FieldKeyActualEffort]; ok {
		actStr = fmt.Sprintf("%v", v)
	} else if v, ok := obj[objects.FieldKeyActualEffort]; ok {
		actStr = fmt.Sprintf("%v", v)
	}

	// actual_effort is membrane-autofilled at complete (backlog_item_lifecycle).
	// Graph persist can leave a numeric 0 default; treat that as unset, not -100% variance.
	if effortStringUnset(actStr) {
		if estStr != "" {
			actStr = estStr
		} else {
			actStr = "0.0"
		}
		updates[objects.FieldKeyActualEffort] = actStr
	}

	updates[objects.FieldKeyEffortVariance] = metrics.ComputeEffortVariance(estStr, actStr)
}

func detectUnplannedBacklogWorkHook(ctx context.Context, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, req TransitionRequest) {
	obj, err := provider.Read(ctx, secCtx, req.ID)
	if err != nil {
		return
	}
	hasMilestone := false
	if refsRaw, ok := obj[objects.FieldKeyMilestoneRefs]; ok && refsRaw != nil {
		if refs, ok := refsRaw.([]any); ok && len(refs) > 0 {
			hasMilestone = true
		} else if refsStr, ok := refsRaw.([]string); ok && len(refsStr) > 0 {
			hasMilestone = true
		}
	}

	hasPlan := objects.GetString(obj, objects.FieldKeyPriorityPlanRef) != ""
	if hasMilestone || hasPlan {
		return
	}

	// Flag as unplanned work via logging and updates
	goroutinelabels.NewGoroutine("unplanned_work_detector", "detect unlinked backlog items").StartSimple(func() {
		logger := logging.NewEventLogger(context.Background())
		logging.FluentEvent(logger).Debug("ZQK Unplanned Work Detection: Unlinked backlog item detected").
			Kind(req.Kind).
			ObjectID(req.ID).
			String("reason", "No milestone or priority plan associated").
			Log()

		var tags []any
		if tagsRaw, ok := obj[objects.FieldKeyTags]; ok && tagsRaw != nil {
			if t, ok := tagsRaw.([]any); ok {
				tags = t
			}
		}

		for _, tag := range tags {
			if tStr, ok := tag.(string); ok && tStr == "unplanned_work" {
				return
			}
		}

		tags = append(tags, "unplanned_work")
		errUpdate := provider.Update(context.Background(), secCtx, req.ID, map[string]any{
			objects.FieldKeyTags: tags,
		})
		if errUpdate != nil {
			logging.FluentEvent(logger).Debug("ZQK Unplanned Work Detection: failed to add unplanned_work tag").
				WithError(errUpdate).
				Log()
		}
	})
}

func dispatchValidationRequestedHook(req TransitionRequest) {
	goroutinelabels.NewGoroutine("qa_dispatcher", "summon QA auditor").StartSimple(func() {
		logging.FluentEvent(logging.NewEventLogger(context.Background())).Debug("SCH-qa-dispatcher: QA Auditor summoned").
			Kind(req.Kind).
			ObjectID(req.ID).
			String("reason", "validation_requested").
			Log()
	})
}

func dispatchVerificationReadyHook(provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, req TransitionRequest) {
	goroutinelabels.NewGoroutine("verification_daemon", "system verification").StartSimple(func() {
		logger := logging.NewEventLogger(context.Background())
		logging.FluentEvent(logger).Debug("ZQK System Verification Daemon: starting verification").
			Kind(req.Kind).
			ObjectID(req.ID).
			Log()

		if req.Kind != objects.KindTestCase {
			errUpdate := provider.Update(context.Background(), secCtx, req.ID, map[string]any{
				objects.FieldKeyStatus: "complete",
			})
			if errUpdate != nil {
				logging.FluentEvent(logger).Debug("ZQK System Verification Daemon: failed to update status to complete").
					WithError(errUpdate).
					Log()
			}
			return
		}

		var artifacts []string
		obj, err := provider.Read(context.Background(), secCtx, req.ID)
		if err != nil {
			logging.FluentEvent(logger).Debug("ZQK System Verification Daemon: failed to read object").
				WithError(err).
				Log()
		} else if path := objects.GetString(obj, objects.FieldKeyPathOrID); path != "" {
			artifacts = append(artifacts, path)
		}

		if err = testkit.SignTestCaseCompletion(context.Background(), req.ID, artifacts); err != nil {
			logging.FluentEvent(logger).Debug("ZQK System Verification Daemon: verification/signing failed").
				WithError(err).
				Log()
			errUpdate := provider.Update(context.Background(), secCtx, req.ID, map[string]any{
				objects.FieldKeyStatus: "error",
			})
			if errUpdate != nil {
				logging.FluentEvent(logger).Debug("ZQK System Verification Daemon: failed to update status to error").
					WithError(errUpdate).
					Log()
			}
			return
		}

		logging.FluentEvent(logger).Debug("ZQK System Verification Daemon: cryptographic seal applied").
			Kind(req.Kind).
			ObjectID(req.ID).
			Log()
	})
}

func promoteActiveOrderOnPlanCompleteHook(provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, req TransitionRequest) {
	goroutinelabels.NewGoroutine("active_order_promoter", "promote active_order on PRI complete").StartSimple(func() {
		logger := logging.NewEventLogger(context.Background())
		sysCtx := pkgctx.NewSystemContext() // must use valid system context

		filter := storage.ListFilter{
			Kind: objects.KindPriorityPlan,
			Filters: map[string]any{
				objects.FieldKeyStatus: statusActive,
			},
		}
		result, err := provider.List(sysCtx, secCtx, pkgctx.GetStorageContext(), filter)
		if err != nil {
			logging.FluentEvent(logger).Debug("ZQK Active Order Promoter: list failed").WithError(err).Log()
			return
		}

		for _, obj := range result.Objects {
			id, _ := obj[objects.FieldKeyID].(string)
			if id == "" {
				continue
			}

			var order int64
			switch v := obj["active_order"].(type) {
			case int:
				order = int64(v)
			case int64:
				order = v
			case float64:
				order = int64(v)
			default:
				continue
			}

			if order > 1 {
				errUpdate := provider.Update(sysCtx, secCtx, id, map[string]any{
					"active_order": order - 1,
				})
				if errUpdate != nil {
					logging.FluentEvent(logger).Debug("ZQK Active Order Promoter: update failed").
						String("target_id", id).
						WithError(errUpdate).Log()
				}
			}
		}
	})
}

// effortStringUnset reports whether actual/estimated effort is missing or a numeric-zero default.
// Persisted 0 must not block membrane autofill at complete (variance would become -100).
func effortStringUnset(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	var n float64
	if _, err := fmt.Sscanf(s, "%f", &n); err != nil {
		return false
	}
	return n == 0
}
