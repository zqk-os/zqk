package system

import (
	"strings"
	"testing"
)

func TestSystemHelpVisibility_StateAndSnapshotCommandsVisible_GH2730(t *testing.T) {
	t.Parallel()
	sysCmd := NewSystemCmd()

	wantVisible := []string{
		"state-commit",
		"state-diff",
		"state-restore",
		"snapshot-scenario",
		"snapshot-expand",
		"snapshot-verify",
	}

	found := make(map[string]bool, len(wantVisible))
	for _, sub := range sysCmd.Commands() {
		if sub.Hidden {
			for _, name := range wantVisible {
				if sub.Name() == name {
					t.Errorf("expected zqk system %s to be visible in help, but Hidden=true", name)
				}
			}
		} else {
			found[sub.Name()] = true
		}
	}
	for _, name := range wantVisible {
		if !found[name] {
			t.Errorf("expected zqk system %s to be registered and visible", name)
		}
	}
}

func TestSnapshotHelpExamples_NoUnknownVerboseFlag_GH2730(t *testing.T) {
	t.Parallel()
	for _, cmd := range []*struct {
		name string
		long string
	}{
		{name: "snapshot-expand", long: NewSnapshotExpandCmd().Long},
		{name: "snapshot-verify", long: NewSnapshotVerifyCmd().Long},
	} {
		if strings.Contains(cmd.long, "--verbose") {
			t.Errorf("zqk system %s help still references unsupported --verbose flag:\n%s", cmd.name, cmd.long)
		}
	}
}

func TestZQKExpertSkillContent_IncludesStateSnapshots_GH2730(t *testing.T) {
	t.Parallel()
	required := []string{
		"state-commit",
		"state-diff",
		"state-restore",
		"snapshot-scenario",
		"snapshot-expand",
		"snapshot-verify",
		".csnap",
	}
	for _, needle := range required {
		if !strings.Contains(ZQKExpertSkillContent, needle) {
			t.Errorf("ZQKExpertSkillContent missing state snapshot reference %q", needle)
		}
	}
}
