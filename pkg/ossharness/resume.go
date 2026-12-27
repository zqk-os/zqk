package ossharness

import (
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	maxSteerSummaryBytes   = 600
	maxStatusMessageBytes  = 800
	maxPreparedBriefBytes  = 24000
	maxInProgressListed    = 10
	resumeBriefHeader      = "# Kernel handoff for seat %s\n"
	resumeOrientationLines = "No active plan, task, steering or prior status was found. Orient first: call the whats-next tool (or run `%s workflow whats-next --agent-id %s`) and pick the lead in-progress backlog item.\n"
)

// BacklogRef is an in-progress backlog item on the lead plan.
type BacklogRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Steer is an unacked inbound feed event the seat must answer or act on.
type Steer struct {
	EventID     string `json:"event_id"`
	FromAgentID string `json:"from_agent_id,omitempty"`
	ToAgentID   string `json:"to_agent_id,omitempty"`
	Timestamp   string `json:"timestamp,omitempty"`
	Summary     string `json:"summary"`
}

// Status is the last mesh_status a seat emitted.
type Status struct {
	AgentID   string `json:"agent_id"`
	Timestamp string `json:"timestamp,omitempty"`
	Message   string `json:"message"`
}

// ResumeBrief is the kernel handoff a launched model starts from.
type ResumeBrief struct {
	SeatID           string       `json:"seat_id"`
	PersonaRef       string       `json:"persona_ref,omitempty"`
	ResumeFrom       string       `json:"resume_from,omitempty"`
	LeadPlanID       string       `json:"lead_plan_id,omitempty"`
	LeadPlanTitle    string       `json:"lead_plan_title,omitempty"`
	AgentInstruction string       `json:"agent_instruction,omitempty"`
	InProgress       []BacklogRef `json:"in_progress,omitempty"`
	TaskID           string       `json:"task_id,omitempty"`
	PreparedContext  string       `json:"-"`
	Steers           []Steer      `json:"steers,omitempty"`
	LastStatus       *Status      `json:"last_status,omitempty"`
	OperatorPrompt   string       `json:"operator_prompt,omitempty"`
}

// Empty reports whether the kernel offered nothing to resume.
func (b ResumeBrief) Empty() bool {
	return b.LeadPlanID == "" && b.TaskID == "" && len(b.Steers) == 0 && b.LastStatus == nil &&
		strings.TrimSpace(b.PreparedContext) == ""
}

// Render formats the brief as the first user turn of the harness run.
func (b ResumeBrief) Render() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, resumeBriefHeader, b.SeatID)
	if b.PersonaRef != "" {
		fmt.Fprintf(&sb, "Persona: %s\n", b.PersonaRef)
	}
	if b.ResumeFrom != "" {
		fmt.Fprintf(&sb, "Resuming from seat: %s\n", b.ResumeFrom)
	}
	if b.Empty() {
		sb.WriteString("\n")
		fmt.Fprintf(&sb, resumeOrientationLines, brand.ExecutableName(), b.SeatID)
		b.writeOperatorPrompt(&sb)
		return sb.String()
	}
	b.writePlan(&sb)
	b.writeHandoff(&sb)
	if ctx := strings.TrimSpace(b.PreparedContext); ctx != "" {
		fmt.Fprintf(&sb, "\n## Prepared context for %s\n%s\n", b.TaskID, clip(ctx, maxPreparedBriefBytes))
	}
	b.writeOperatorPrompt(&sb)
	sb.WriteString("\nContinue the previous agent's work from here. Use the kernel tools; emit a status when you finish or hand off.\n")
	return sb.String()
}

func (b ResumeBrief) writePlan(sb *strings.Builder) {
	if b.LeadPlanID == "" {
		return
	}
	fmt.Fprintf(sb, "\n## Active plan (whats-next)\n%s — %s\n", b.LeadPlanID, b.LeadPlanTitle)
	if b.AgentInstruction != "" {
		fmt.Fprintf(sb, "Instruction: %s\n", b.AgentInstruction)
	}
	for i, item := range b.InProgress {
		if i == maxInProgressListed {
			fmt.Fprintf(sb, "- … %d more in progress\n", len(b.InProgress)-maxInProgressListed)
			break
		}
		fmt.Fprintf(sb, "- %s (in_progress): %s\n", item.ID, item.Title)
	}
	if b.TaskID != "" {
		fmt.Fprintf(sb, "Resume task: %s\n", b.TaskID)
	}
}

func (b ResumeBrief) writeHandoff(sb *strings.Builder) {
	if b.LastStatus != nil {
		fmt.Fprintf(sb, "\n## Last status from %s (%s)\n%s\n", b.LastStatus.AgentID, b.LastStatus.Timestamp, clip(b.LastStatus.Message, maxStatusMessageBytes))
	}
	if len(b.Steers) == 0 {
		return
	}
	sb.WriteString("\n## Unacked steering (answer or act on these first)\n")
	for _, s := range b.Steers {
		from := s.FromAgentID
		if from == "" {
			from = "unknown"
		}
		fmt.Fprintf(sb, "- [%s from %s] %s\n", s.EventID, from, clip(s.Summary, maxSteerSummaryBytes))
	}
}

func (b ResumeBrief) writeOperatorPrompt(sb *strings.Builder) {
	if p := strings.TrimSpace(b.OperatorPrompt); p != "" {
		fmt.Fprintf(sb, "\n## Operator instruction\n%s\n", p)
	}
}

var briefClip = strutil.Truncation{Marker: strutil.Ellipsis, Bytes: true, TrimSpace: true}

func clip(s string, limit int) string {
	return briefClip.Apply(s, limit)
}
