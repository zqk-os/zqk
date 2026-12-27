package object

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestCreateAgentSkillPromote_WarnsSkillIsNotApprovedForPackExport_GH3624(t *testing.T) {
	tempDir, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	out, err := executeObjectCommand(t, tempDir, provider, "create", "agent_skill", "--promote", "--data",
		"title: Widget Wrangling\ndescription: Wrangles widgets.\ninstructions_summary: Wrangle widgets.\n")
	if err != nil {
		t.Fatalf("create agent_skill --promote: %v\n%s", err, out)
	}
	for _, want := range []string{"Note: agent_skill ASK-", `is "originated", not approved`, "--to approved"} {
		if !strings.Contains(out, want) {
			t.Fatalf("create output missing %q:\n%s", want, out)
		}
	}
}

func TestEmitAgentSkillPackNote_SilentForApprovedSkillsAndOtherKinds_GH3624(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		kind   string
		status string
	}{
		"approved skill":      {kind: objects.KindAgentSkill, status: objects.ObjectStatusApproved},
		"originated persona":  {kind: objects.KindPersona, status: objects.ObjectStatusOriginated},
		"in_progress skill":   {kind: objects.KindAgentSkill, status: objects.ObjectStatusInProgress},
		"implemented skill":   {kind: objects.KindAgentSkill, status: objects.ObjectStatusImplemented},
		"case-folded skill":   {kind: objects.KindAgentSkill, status: " Approved "},
		"originated backlog ": {kind: objects.KindBacklogItem, status: objects.ObjectStatusOriginated},
	} {
		var stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetErr(&stderr)
		emitAgentSkillPackNote(cmd, tc.kind, map[string]any{objects.FieldKeyID: "ASK-GH3624", objects.FieldKeyStatus: tc.status})
		if stderr.Len() != 0 {
			t.Fatalf("%s: unexpected note %q", name, stderr.String())
		}
	}
}
