package system

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestNewAlignCmd(t *testing.T) {
	t.Parallel()
	cmd := NewAlignCmd()
	if cmd == nil {
		t.Fatal("NewAlignCmd() returned nil")
	}
	if cmd.Use != "align" {
		t.Errorf("expected Use \"align\", got %q", cmd.Use)
	}
	if cmd.Short == emptyValue {
		t.Error("command should have a short description")
	}
}

func TestAlignCommandFlags(t *testing.T) {
	t.Parallel()
	cmd := NewAlignCmd()
	for _, name := range []string{"gaps", "goal", "score", "dashboard", "include-inactive", "vision"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("command should have --%s flag", name)
		}
	}
}

func TestGoalRefsFromObject(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		obj  map[string]any
		want int
	}{
		{"nil goal_refs", map[string]any{objects.FieldKeyID: "BLI-1"}, 0},
		{"empty slice", map[string]any{objects.FieldKeyGoalRefs: []any{}}, 0},
		{"one ref", map[string]any{objects.FieldKeyGoalRefs: []any{"GOAL-001"}}, 1},
		{"two refs", map[string]any{objects.FieldKeyGoalRefs: []any{"GOAL-001", "GOAL-002"}}, 2},
		{"string slice", map[string]any{objects.FieldKeyGoalRefs: []string{"GOAL-A"}}, 1},
		{"empty string omitted", map[string]any{objects.FieldKeyGoalRefs: []any{"GOAL-001", ""}}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refs := GoalRefsFromObject(tt.obj)
			if len(refs) != tt.want {
				t.Errorf("goalRefsFromObject() got %d refs, want %d", len(refs), tt.want)
			}
		})
	}
}

func TestRoundTwo(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   float64
		want float64
	}{
		{0, 0},
		{17.5, 17.5},
		{17.501, 17.5},
		{17.505, 17.51},
		{17.509, 17.51},
		{100, 100},
	}
	for _, tt := range tests {
		got := RoundTwo(tt.in)
		if got != tt.want {
			t.Errorf("roundTwo(%v) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestRunAlign_PersistsAlignCacheAtomicallyWithComputedAt(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	store := &mockAlignStorage{
		objects: map[string]map[string]any{
			"GOAL-100": {
				objects.FieldKeyID:     "GOAL-100",
				"_kind":                objects.KindGoal,
				objects.FieldKeyStatus: objects.ObjectStatusActive,
			},
			"BLI-100": {
				objects.FieldKeyID:       "BLI-100",
				"_kind":                  objects.KindBacklogItem,
				objects.FieldKeyStatus:   objects.ObjectStatusPlanned,
				objects.FieldKeyGoalRefs: []string{"GOAL-100"},
			},
		},
	}

	before := time.Now().UTC().Truncate(time.Second)
	cmd := NewAlignCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	initTestAlignContext(t, cmd, proj.Root, store, &outBuf)

	require.NoError(t, runAlign(cmd, false, "", false, false, false, ""))
	after := time.Now().UTC().Add(time.Second)

	cachePath := filepath.Join(proj.Root, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	raw, err := fileutil.ReadFile(cachePath)
	require.NoError(t, err, "zqk system align must persist .zqk/state/ambient/align-latest.json")

	var payload map[string]any
	require.NoError(t, json.Unmarshal(raw, &payload))
	assert.Equal(t, 100.0, payload["alignment_score"])
	assert.Equal(t, float64(1), payload["goals_count"])

	computedAtRaw, ok := payload["computed_at"].(string)
	require.True(t, ok, "align-latest.json must include computed_at")
	computedAt, err := time.Parse(time.RFC3339, computedAtRaw)
	require.NoError(t, err, "computed_at must be valid RFC3339")
	assert.False(t, computedAt.Before(before), "computed_at %s should not be before %s", computedAt, before)
	assert.False(t, computedAt.After(after), "computed_at %s should not be after %s", computedAt, after)

	// Verify no orphaned temp files left behind by atomic write.
	entries, err := os.ReadDir(filepath.Dir(cachePath))
	require.NoError(t, err)
	for _, entry := range entries {
		assert.False(t, strings.HasSuffix(entry.Name(), ".tmp"), "unexpected orphaned temp file: %s", entry.Name())
	}
}

func TestRunAlign_GoalFilterDoesNotOverwriteGlobalCache(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	cachePath := filepath.Join(proj.Root, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755))
	initialComputedAt := time.Now().UTC().Format(time.RFC3339)
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(`{"alignment_score": 100.0, "computed_at": "`+initialComputedAt+`"}`), paths.FilePerm644))

	store := &mockAlignStorage{
		objects: map[string]map[string]any{
			"GOAL-100": {
				objects.FieldKeyID:     "GOAL-100",
				"_kind":                objects.KindGoal,
				objects.FieldKeyStatus: objects.ObjectStatusActive,
			},
			"BLI-100": {
				objects.FieldKeyID:       "BLI-100",
				"_kind":                  objects.KindBacklogItem,
				objects.FieldKeyStatus:   objects.ObjectStatusPlanned,
				objects.FieldKeyGoalRefs: []string{"GOAL-100"},
			},
			"BLI-200": {
				objects.FieldKeyID:       "BLI-200",
				"_kind":                  objects.KindBacklogItem,
				objects.FieldKeyStatus:   objects.ObjectStatusPlanned,
				objects.FieldKeyGoalRefs: []string{"GOAL-200"},
			},
		},
	}

	cmd := NewAlignCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	initTestAlignContext(t, cmd, proj.Root, store, &outBuf)

	require.NoError(t, runAlign(cmd, false, "GOAL-100", false, false, false, ""))

	raw, err := fileutil.ReadFile(cachePath)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(raw, &payload))
	assert.Equal(t, 100.0, payload["alignment_score"], "goal-filtered run must not overwrite global workspace cache")
}

func TestRunAlign_ClearsStaleDoctorAlignmentWarning(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	// Seed a stale align-latest.json (2 hours old in both computed_at and mtime).
	cachePath := filepath.Join(proj.Root, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755))
	staleTime := time.Now().UTC().Add(-2 * time.Hour)
	staleBody := `{"alignment_score": 100.0, "computed_at": "` + staleTime.Format(time.RFC3339) + `"}`
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(staleBody), paths.FilePerm644))
	require.NoError(t, os.Chtimes(cachePath, staleTime, staleTime))

	// Doctor warns about stale alignment cache before running zqk system align.
	deps := allPassDoctorDeps()
	deps.checkAlignment = checkDoctorAlignment
	beforeOut, err := runDoctorCmdForTest(t, proj.Root, deps, map[string]string{"check": doctorCheckAlignment})
	require.NoError(t, err)
	assert.Contains(t, beforeOut, "WARN")
	assert.Contains(t, beforeOut, "stale")

	// Run zqk system align (normal invocation).
	store := &mockAlignStorage{
		objects: map[string]map[string]any{
			"GOAL-100": {
				objects.FieldKeyID:     "GOAL-100",
				"_kind":                objects.KindGoal,
				objects.FieldKeyStatus: objects.ObjectStatusActive,
			},
			"BLI-100": {
				objects.FieldKeyID:       "BLI-100",
				"_kind":                  objects.KindBacklogItem,
				objects.FieldKeyStatus:   objects.ObjectStatusPlanned,
				objects.FieldKeyGoalRefs: []string{"GOAL-100"},
			},
		},
	}
	alignCmd := NewAlignCmd()
	var alignOut bytes.Buffer
	alignCmd.SetOut(&alignOut)
	initTestAlignContext(t, alignCmd, proj.Root, store, &alignOut)
	require.NoError(t, runAlign(alignCmd, false, "", false, false, false, ""))

	// Doctor now clears the stale warning and reports PASS.
	chk := checkDoctorAlignment(context.Background(), proj.Root)
	assert.Equal(t, DoctorStatusPass, chk.Status)
	assert.Contains(t, chk.Detail, "100.0%")
	assert.Contains(t, chk.Detail, "fresh")

	afterOut, err := runDoctorCmdForTest(t, proj.Root, deps, map[string]string{"check": doctorCheckAlignment})
	require.NoError(t, err)
	assert.Contains(t, afterOut, "PASS")
	assert.NotContains(t, afterOut, "stale")
}
