package object

import (
	"fmt"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/objects"
)

// emitAgentSkillPackNote warns on stderr when a newly created agent_skill is not approved yet:
// agent roster export and agent-onboard only write SKILL.md packs for approved skills, and
// create --promote stops one hop past the draft plane.
func emitAgentSkillPackNote(cmd *cobra.Command, kind string, objData map[string]any) {
	if kind != objects.KindAgentSkill {
		return
	}
	id := objects.GetString(objData, objects.FieldKeyID)
	note := agentonboard.UnapprovedSkillPackNote(id, objects.GetString(objData, objects.FieldKeyStatus))
	if note == "" {
		return
	}
	fmt.Fprintln(cmd.ErrOrStderr(), color.YellowString("Note: agent_skill %s %s", id, note))
}
