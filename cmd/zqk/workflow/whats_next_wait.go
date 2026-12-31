package workflow

import (
	"context"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
)

const agentInstructionWait = "wait"

func applyWhatsNextLiveWaits(ctx context.Context, sp workflowStorage, projectRoot, planID, agentID string, out *whatsNextOut, now time.Time) {
	if out == nil {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	liveWaits, err := agentfeed.ListLiveWaits(projectRoot, now)
	if err != nil {
		return
	}
	liveObjWaits := make(map[string]agentfeed.WaitRecord)
	var waitIDs []string
	seenWaitID := make(map[string]struct{})
	addWaitID := func(id string) {
		if id == "" {
			return
		}
		if _, ok := seenWaitID[id]; ok {
			return
		}
		seenWaitID[id] = struct{}{}
		waitIDs = append(waitIDs, id)
	}

	seatWaiting := false
	trimmedSeat := strings.TrimSpace(agentID)
	for _, w := range liveWaits {
		if oid := strings.TrimSpace(w.ObjectID); oid != "" {
			liveObjWaits[oid] = w
		}
		if trimmedSeat != "" && strings.EqualFold(strings.TrimSpace(w.SeatID), trimmedSeat) {
			seatWaiting = true
			addWaitID(w.ID)
		}
	}

	if sp != nil {
		qb := storage.DefaultQueryFactory.
			NotArchived(objects.KindBacklogItem).
			IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef, objects.FieldKeyWaitState)
		if planID != emptyValue {
			qb = storage.DefaultQueryFactory.
				ForPlan(objects.KindBacklogItem, planID).
				StatusNot(objects.ObjectStatusArchived).
				IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef, objects.FieldKeyWaitState)
		}
		if res, err := listWorkflowObjects(ctx, sp, qb.Build()); err == nil && res != nil {
			for _, o := range res.Objects {
				id := koi.ID(o)
				st := koi.Status(o)
				w, hasStoreWait := liveObjWaits[id]
				hasObjWait := agentfeed.ObjectHasLiveWait(o, now)
				if !hasStoreWait && !hasObjWait {
					continue
				}
				if hasStoreWait {
					addWaitID(w.ID)
				}
				if out.BacklogCountsByStatus != nil && st != "" && !strings.EqualFold(st, objects.ObjectStatusWaiting) {
					if cur := out.BacklogCountsByStatus[st]; cur > 0 {
						out.BacklogCountsByStatus[st] = cur - 1
					}
				}
			}
		}
	}

	if len(waitIDs) > 0 {
		out.LiveWaitIDs = waitIDs
	}

	inboxCount := 0
	if out.Correspondence != nil {
		inboxCount = len(out.Correspondence.InboxUnacked)
	}
	remainingOpen := 0
	if out.BacklogCountsByStatus != nil {
		c := out.BacklogCountsByStatus
		remainingOpen = c["in_progress"] + c["verifying"] + c["planned"] + c["blocked"] + c["validated"] + c["exploring"]
	}
	if inboxCount == 0 && (seatWaiting || (len(waitIDs) > 0 && remainingOpen == 0)) {
		out.Waiting = true
		out.AgentInstruction = agentInstructionWait
	}
}
