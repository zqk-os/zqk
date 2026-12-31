package whatsnext

import (
	"context"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
)

// EvaluateOffMainEvidenceAdvisories inspects complete priority_plans and complete
// backlog_items and returns non-blocking advisories for any whose commit_hashes are
// not reachable from the default remote branch (origin/main) or a merged/squash-merged PR.
// Runtime is bounded by gitevidence.AuditOffMainEvidence.
func EvaluateOffMainEvidenceAdvisories(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot string) []gitevidence.OffMainEvidenceItem {
	root := strings.TrimSpace(projectRoot)
	if root == "" || sp == nil {
		return nil
	}
	form, err := validation.LoadCompletionEvidenceForm(root)
	if err != nil || !form.UsesGit() {
		return nil
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	planRes, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		NotArchived(objects.KindPriorityPlan).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyBranchName, objects.FieldKeyBranchRef).
		Build())
	if err != nil || planRes == nil {
		return nil
	}
	completePlans := make(map[string]map[string]any)
	for _, p := range planRes.Objects {
		if !strings.EqualFold(strings.TrimSpace(objects.GetString(p, objects.FieldKeyStatus)), objects.ObjectStatusComplete) {
			continue
		}
		id := strings.TrimSpace(objects.GetString(p, objects.FieldKeyID))
		if id != "" {
			completePlans[id] = p
		}
	}

	bliRes, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		NotArchived(objects.KindBacklogItem).
		IncludeFields(
			objects.FieldKeyID,
			objects.FieldKeyTitle,
			objects.FieldKeyStatus,
			objects.FieldKeyPriorityPlanRef,
			objects.FieldKeyBranchName,
			objects.FieldKeyBranchRef,
			objects.FieldKeyCommitHashes,
			objects.FieldKeyDescription,
			objects.FieldKeyProblemStatement,
			objects.FieldKeyAcceptanceConsiderations,
			objects.FieldKeyNotes,
		).
		Build())
	if err != nil || bliRes == nil || len(bliRes.Objects) == 0 {
		return nil
	}

	var inputs []gitevidence.AuditItemInput
	for _, bli := range bliRes.Objects {
		if !strings.EqualFold(strings.TrimSpace(objects.GetString(bli, objects.FieldKeyStatus)), objects.ObjectStatusComplete) {
			continue
		}
		planRef := strings.TrimSpace(objects.GetString(bli, objects.FieldKeyPriorityPlanRef))
		planObj := completePlans[planRef]
		// Surface complete BLIs belonging to complete plans, or standalone complete BLIs with commit_hashes.
		if planRef != "" && planObj == nil {
			continue
		}
		in := validation.BuildAuditItemInput(bli, planObj)
		if len(in.CommitHashes) == 0 {
			continue
		}
		inputs = append(inputs, in)
	}
	if len(inputs) == 0 {
		return nil
	}
	return gitevidence.AuditOffMainEvidence(root, inputs, gitevidence.AuditOptions{})
}
