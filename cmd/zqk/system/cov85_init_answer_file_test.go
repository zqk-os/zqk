package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestCov85Init_SeedKernelFromAnswerFile_NoStorageShapes(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name, root, content, wantErr string
		skipFile                     bool
	}{
		{name: "empty arguments", root: "", skipFile: true},
		{name: "missing file", root: dir, skipFile: true, wantErr: "read answer file"},
		{name: "map without kind or objects", root: dir, content: "project: demo\n"},
		{name: "objects list without maps", root: dir, content: "objects:\n  - 5\n  - plain\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "answers.yaml")
			if !tc.skipFile {
				cov85InitWriteFile(t, path, tc.content)
			}
			if tc.root == "" {
				path = ""
			}
			created, err := SeedKernelFromAnswerFile(tc.root, path, cov85InitLogger())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || created != 0 {
				t.Fatalf("SeedKernelFromAnswerFile = (%d, %v), want (0, nil)", created, err)
			}
		})
	}
}

func TestCov85Init_SeedKernelFromAnswerFile_SkipsIncompleteAndReportsCreateFailure(t *testing.T) {
	root := cov85InitProject(t, "cmd.system.cov85.init.answerfile")
	answers := t.TempDir()

	single := filepath.Join(answers, "single.yaml")
	cov85InitWriteFile(t, single, "kind: goal\ntitle: Goal without id\n")
	if created, err := SeedKernelFromAnswerFile(root, single, cov85InitLogger()); err != nil || created != 0 {
		t.Errorf("single object without id = (%d, %v), want (0, nil)", created, err)
	}

	listed := filepath.Join(answers, "listed.yaml")
	cov85InitWriteFile(t, listed, "objects:\n  - id: GOAL-COV85-NOKIND\n    title: No kind\n")
	if created, err := SeedKernelFromAnswerFile(root, listed, cov85InitLogger()); err != nil || created != 0 {
		t.Errorf("objects entry without kind = (%d, %v), want (0, nil)", created, err)
	}

	invalid := filepath.Join(answers, "invalid.yaml")
	cov85InitWriteFile(t, invalid, "- kind: cov85_not_a_kind\n  id: XYZ-COV85-1\n  title: Unknown kind\n")
	created, err := SeedKernelFromAnswerFile(root, invalid, cov85InitLogger())
	if err == nil || !strings.Contains(err.Error(), "answer file seed created 0 objects") {
		t.Fatalf("unknown kind = (%d, %v), want created 0 objects error", created, err)
	}
}

func TestCov85Init_AnswerFileVisibilityStatuses_UnknownInputs(t *testing.T) {
	createStatus, leaveStatus := seedAnswerFileVisibilityStatuses("")
	if createStatus != "" || leaveStatus != "" {
		t.Errorf("seedAnswerFileVisibilityStatuses(\"\") = (%q, %q), want empty", createStatus, leaveStatus)
	}
	if got := firstNonPreliminaryPromoteLeave(nil, objects.KindGoal, "draft"); got != "draft" {
		t.Errorf("nil loader leave = %q, want origin", got)
	}
	loader := objects.NewLifecycleLoader("")
	if got := firstNonPreliminaryPromoteLeave(loader, objects.KindGoal, ""); got != "" {
		t.Errorf("empty origin leave = %q, want empty", got)
	}
}
