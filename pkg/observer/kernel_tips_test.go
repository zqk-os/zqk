package observer

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCollectKernelConditionTips_Issue3682FreshProject(t *testing.T) {
	root := t.TempDir()
	in := KernelConditionInput{
		ProjectRoot: root,
		Skills: []map[string]any{{
			objects.FieldKeyID:           "ASK-NOBODY-1",
			objects.FieldKeyStatus:       objects.ObjectStatusApproved,
			objects.FieldKeyTitle:        "Core Skillset for Nobody Equipped",
			objects.FieldKeyInstructions: "TODO: Add instructions here.",
		}},
		Goals: []map[string]any{{
			objects.FieldKeyID:     "GOAL-PARKED-1",
			objects.FieldKeyStatus: objects.ObjectStatusOriginated,
			objects.FieldKeyTitle:  "Parked goal",
		}},
		Milestones: []map[string]any{{
			objects.FieldKeyID:     "MIL-NODATE-1",
			objects.FieldKeyStatus: objects.ObjectStatusOriginated,
			objects.FieldKeyTitle:  "No date",
		}},
	}

	tips := CollectKernelConditionTips(in)
	joined := strings.Join(tips, "\n")
	for _, want := range []string{
		"ASK-NOBODY-1",
		"unwritten",
		"host export",
		"GOAL-PARKED-1",
		"interim",
		"MIL-NODATE-1",
		"no date",
	} {
		if !strings.Contains(strings.ToLower(joined), strings.ToLower(want)) {
			t.Fatalf("tips missing %q:\n%s", want, joined)
		}
	}
}

func TestCollectKernelConditionTips_PlansRequirementsAndExport(t *testing.T) {
	root := t.TempDir()
	writeExportedSkillPack(t, root, "ready-skill", "ASK-READY-1")

	in := KernelConditionInput{
		ProjectRoot: root,
		Skills: []map[string]any{
			{
				objects.FieldKeyID:           "ASK-READY-1",
				objects.FieldKeyStatus:       objects.ObjectStatusApproved,
				objects.FieldKeyTitle:        "Ready Skill",
				objects.FieldKeyInstructions: "# Ready Skill\n\nDo the work.",
			},
			{
				objects.FieldKeyID:           "ASK-MISSING-PACK",
				objects.FieldKeyStatus:       objects.ObjectStatusApproved,
				objects.FieldKeyTitle:        "Missing Pack",
				objects.FieldKeyInstructions: "# Missing Pack\n\nWritten instructions.",
			},
		},
		Plans: []map[string]any{{
			objects.FieldKeyID:     "PRI-EMPTY-1",
			objects.FieldKeyStatus: objects.ObjectStatusActive,
			objects.FieldKeyTitle:  "Empty plan",
		}},
		BacklogItems: []map[string]any{{
			objects.FieldKeyID:              "BLI-OTHER-1",
			objects.FieldKeyStatus:          objects.ObjectStatusComplete,
			objects.FieldKeyPriorityPlanRef: "PRI-EMPTY-1",
		}},
		Requirements: []map[string]any{{
			objects.FieldKeyID:     "REQ-NOCRIT-1",
			objects.FieldKeyStatus: objects.ObjectStatusActive,
			objects.FieldKeyTitle:  "Bare requirement",
		}},
		Goals: []map[string]any{{
			objects.FieldKeyID:     "GOAL-ACTIVE-1",
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		}},
		Milestones: []map[string]any{{
			objects.FieldKeyID:         "MIL-DATED-1",
			objects.FieldKeyStatus:     objects.ObjectStatusActive,
			objects.FieldKeyTargetDate: "2026-12-31",
		}},
	}

	joined := strings.ToLower(strings.Join(CollectKernelConditionTips(in), "\n"))
	for _, want := range []string{"ask-missing-pack", "host export", "pri-empty-1", "no ready work", "req-nocrit-1", "no criteria"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("tips missing %q:\n%s", want, joined)
		}
	}
	for _, avoid := range []string{"ask-ready-1", "goal-active-1", "mil-dated-1"} {
		if strings.Contains(joined, avoid) {
			t.Fatalf("healthy object %q should not be tipped:\n%s", avoid, joined)
		}
	}
}

func TestMergeCoachTips_PrefersKernelThenCache(t *testing.T) {
	got := MergeCoachTips(
		[]string{"kernel tip A", "shared tip"},
		[]string{"shared tip", "cached tip B"},
	)
	if len(got) != 3 || got[0] != "kernel tip A" || got[1] != "shared tip" || got[2] != "cached tip B" {
		t.Fatalf("MergeCoachTips = %v", got)
	}
	if got := MergeCoachTips(nil, nil); got != nil {
		t.Fatalf("empty merge should stay nil, got %v", got)
	}
	if got := MergeCoachTips([]string{"  ", ""}, []string{"cached"}); len(got) != 1 || got[0] != "cached" {
		t.Fatalf("blank tips should be dropped, got %v", got)
	}
}

func TestCollectKernelConditionTips_HealthyAndCappedIDs(t *testing.T) {
	root := t.TempDir()
	writeExportedSkillPack(t, root, "ready-skill", "ASK-READY-1")
	skillsRoot := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	if err := fileutil.WriteFile(filepath.Join(skillsRoot, "README.txt"), []byte("not a pack"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	emptyPack := filepath.Join(skillsRoot, "empty-pack")
	if err := fileutil.EnsureDir(emptyPack); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(emptyPack, "SKILL.md"), []byte("# no kernel source\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	slugOnly := filepath.Join(skillsRoot, "slug-only")
	if err := fileutil.EnsureDir(slugOnly); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(slugOnly, "SKILL.md"), []byte("---\nname: slug-only-skill\n---\n# Slug Only\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	var goals []map[string]any
	for i := 0; i < 9; i++ {
		goals = append(goals, map[string]any{
			objects.FieldKeyID:     "GOAL-CAP-" + string(rune('A'+i)),
			objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		})
	}

	in := KernelConditionInput{
		ProjectRoot: root,
		Skills: []map[string]any{
			{
				objects.FieldKeyID:           "ASK-READY-1",
				objects.FieldKeyStatus:       objects.ObjectStatusApproved,
				objects.FieldKeyInstructions: "# Ready\n",
			},
			{
				objects.FieldKeyID:           "ASK-ARCHIVED",
				objects.FieldKeyStatus:       objects.ObjectStatusArchived,
				objects.FieldKeyInstructions: "",
			},
			{
				objects.FieldKeyID:           "ASK-DRAFT",
				objects.FieldKeyStatus:       objects.ObjectStatusDraft,
				objects.FieldKeyInstructions: "# Draft skill\n",
			},
			{
				objects.FieldKeyID:           "ASK-SLUG-ONLY",
				objects.FieldKeyStatus:       objects.ObjectStatusApproved,
				objects.FieldKeyTitle:        "Slug Only Skill",
				objects.FieldKeyInstructions: "# Slug Only Skill\n",
			},
		},
		Plans: []map[string]any{
			{
				objects.FieldKeyID:     "PRI-READY-1",
				objects.FieldKeyStatus: objects.ObjectStatusActive,
			},
			{
				objects.FieldKeyID:     "PRI-DONE-1",
				objects.FieldKeyStatus: objects.ObjectStatusComplete,
			},
		},
		BacklogItems: []map[string]any{{
			objects.FieldKeyID:              "BLI-READY-1",
			objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
			objects.FieldKeyPriorityPlanRef: "PRI-READY-1",
		}},
		Requirements: []map[string]any{
			{
				objects.FieldKeyID:           "REQ-OK-1",
				objects.FieldKeyStatus:       objects.ObjectStatusActive,
				objects.FieldKeyCriteriaRefs: []any{"CRIT-1"},
			},
			{
				objects.FieldKeyID:     "REQ-ARCHIVED",
				objects.FieldKeyStatus: objects.ObjectStatusArchived,
			},
		},
		Milestones: []map[string]any{{
			objects.FieldKeyID:       "MIL-DEADLINE",
			objects.FieldKeyStatus:   objects.ObjectStatusActive,
			objects.FieldKeyDeadline: "2026-12-31",
		}},
		Goals: goals,
	}

	tips := CollectKernelConditionTips(in)
	joined := strings.Join(tips, "\n")
	if !strings.Contains(joined, "(+1 more)") {
		t.Fatalf("expected capped interim IDs, got %v", tips)
	}
	if strings.Contains(joined, "ASK-READY-1") || strings.Contains(joined, "ASK-SLUG-ONLY") || strings.Contains(joined, "PRI-READY-1") || strings.Contains(joined, "REQ-OK-1") {
		t.Fatalf("healthy objects should not be tipped: %v", tips)
	}
	if got := CollectKernelConditionTips(KernelConditionInput{}); got != nil {
		t.Fatalf("empty snapshot should yield no tips, got %v", got)
	}
}

func TestDeriveCoachSkillSlug_MatchesHostPackNaming(t *testing.T) {
	cases := []struct {
		name string
		obj  map[string]any
		want string
	}{
		{name: "community semantic id", obj: map[string]any{objects.FieldKeyID: "ASK-COMMUNITY-ZQK-EXPERT"}, want: "zqk-expert"},
		{name: "explicit slug", obj: map[string]any{"slug": "Custom Slug", objects.FieldKeyID: "ASK-1"}, want: "custom-slug"},
		{name: "generated id uses title", obj: map[string]any{
			objects.FieldKeyID:    "ASK-1798492532123814000-ab12",
			objects.FieldKeyTitle: "Core Skillset for Nobody Equipped",
		}, want: "core-skillset-for-nobody-equipped"},
	}
	for _, tc := range cases {
		if got := deriveCoachSkillSlug(tc.obj); got != tc.want {
			t.Fatalf("%s: deriveCoachSkillSlug = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func writeExportedSkillPack(t *testing.T, root, slug, skillID string) {
	t.Helper()
	dir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, slug)
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	body := "---\nkernel_source: " + skillID + "\n---\n# " + slug + "\n"
	if err := fileutil.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
}
