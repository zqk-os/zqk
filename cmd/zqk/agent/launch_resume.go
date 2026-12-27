package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/ossharness"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

const launchSteerLimit = 10

// assembleLaunchBrief builds the kernel handoff the launched model resumes from:
// the whats-next lead plan and its in-progress items, the prepare-context brief for
// the resume task, unacked steering for both seats, and the previous seat's last
// status. Each source degrades to a warning so a sparse kernel still yields a brief.
func assembleLaunchBrief(ctx context.Context, proc *cli.Processor, seat launchSeat, opts launchOptions) (ossharness.ResumeBrief, []string) {
	root, sp, sec := proc.ProjectRoot(), proc.Storage(), procSecurity(proc)
	brief := ossharness.ResumeBrief{
		SeatID:         seat.SeatID,
		PersonaRef:     seat.PersonaRef,
		ResumeFrom:     opts.resumeFrom,
		TaskID:         opts.taskID,
		OperatorPrompt: opts.prompt,
	}
	var warnings []string

	wn, err := whatsnext.Execute(ctx, sp, root, &whatsnext.QueryRequest{
		SkipMeasure:       true,
		AgentID:           seat.SeatID,
		SkipPersonaFilter: true,
	})
	switch {
	case err != nil:
		warnings = append(warnings, fmt.Sprintf("whats-next degraded: %v", err))
	case wn.PriorityPlan != nil:
		brief.LeadPlanID, brief.LeadPlanTitle = wn.PriorityPlan.ID, wn.PriorityPlan.Title
		brief.AgentInstruction = wn.AgentInstruction
	}
	for _, bli := range listOpenPlanBLIs(ctx, sec, sp, brief.LeadPlanID) {
		if bli.Status == objects.ObjectStatusInProgress {
			brief.InProgress = append(brief.InProgress, ossharness.BacklogRef{ID: bli.ID, Title: bli.Title})
		}
	}
	if brief.TaskID == "" && len(brief.InProgress) > 0 {
		brief.TaskID = brief.InProgress[0].ID
	}

	brief.PreparedContext, err = launchPreparedContext(ctx, proc, brief)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("prepare-context degraded: %v", err))
	}
	if brief.Steers, err = launchSteers(root, seat.SeatID, seat.PersonaRef, opts.resumeFrom); err != nil {
		warnings = append(warnings, fmt.Sprintf("feed steering degraded: %v", err))
	}
	statusSeat := opts.resumeFrom
	if statusSeat == "" {
		statusSeat = seat.SeatID
	}
	if brief.LastStatus, err = launchLastStatus(root, statusSeat); err != nil {
		warnings = append(warnings, fmt.Sprintf("feed status degraded: %v", err))
	}
	return brief, warnings
}

// launchPreparedContext is the prepare-context brief for the resume task, or the
// pre-subagent standing context when there is no task to resume.
func launchPreparedContext(ctx context.Context, proc *cli.Processor, brief ossharness.ResumeBrief) (string, error) {
	in := PreparedContextInput{
		TaskID:         brief.TaskID,
		Persona:        brief.PersonaRef,
		ProjectRoot:    proc.ProjectRoot(),
		IncludeTDD:     true,
		Host:           agentprompt.HostGeneric,
		CompactContext: true,
	}
	if brief.TaskID == "" {
		in = launchStandingContextInput(proc.ProjectRoot())
	}
	prepared, err := AssemblePreparedContext(ctx, procSecurity(proc), proc.Storage(), in)
	if err != nil {
		return "", err
	}
	return prepared.Prompt, nil
}

// launchStandingContextInput mirrors the pre-subagent hook's narrow standing
// context, composed for the generic host the launched model runs on.
func launchStandingContextInput(projectRoot string) PreparedContextInput {
	return PreparedContextInput{
		Description:          standingContextDescription(""),
		ProjectRoot:          projectRoot,
		IncludeTDD:           true,
		Host:                 agentprompt.HostGeneric,
		CompactContext:       true,
		SkipAuditPersist:     true,
		Scope:                agentprompt.ContextScopeNarrow,
		OmitMutationMandate:  true,
		OmitTaskSteps:        true,
		IncludeProjectIntent: true,
	}
}

func launchSteers(root, seatID, personaRef, resumeFrom string) ([]ossharness.Steer, error) {
	seen := map[string]bool{}
	var steers []ossharness.Steer
	for _, agentID := range []string{seatID, resumeFrom} {
		if agentID == "" {
			continue
		}
		snap, err := agentfeed.LoadCorrespondence(root, agentfeed.Seat{AgentID: agentID, PersonaRef: personaRef}, launchSteerLimit)
		if err != nil {
			return steers, err
		}
		for _, item := range snap.InboxUnacked {
			if seen[item.EventID] || len(steers) == launchSteerLimit {
				continue
			}
			seen[item.EventID] = true
			summary := strings.TrimSpace(item.Message)
			if summary == "" {
				summary = item.Summary
			}
			steers = append(steers, ossharness.Steer{
				EventID:     item.EventID,
				FromAgentID: item.FromAgentID,
				ToAgentID:   item.ToAgentID,
				Timestamp:   item.Timestamp,
				Summary:     summary,
			})
		}
	}
	return steers, nil
}

func launchLastStatus(root, agentID string) (*ossharness.Status, error) {
	res, err := agentfeed.TailEvents(root, agentfeed.TailFilter{
		Limit:      1,
		Since:      agentfeed.MaxTailLookback,
		EventTypes: []string{agentfeed.FeedEventTypeMeshStatus},
		AgentID:    agentID,
	})
	if err != nil || len(res.Events) == 0 {
		return nil, err
	}
	last := res.Events[len(res.Events)-1]
	return &ossharness.Status{AgentID: last.AgentID, Timestamp: last.Timestamp, Message: last.Message}, nil
}
