package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func chdirIsolatedTempProject(t *testing.T) (string, string) {
	t.Helper()
	isolateSystemTestHostEnv(t)
	userCfgPath := config.WithIsolatedUserConfigDir(t)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SkipSetupTestEnvironment: true,
		SkipFileStorage:          true,
	})
	origDir, err := fileutil.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(origDir); chErr != nil {
			t.Logf("restore working directory: %v", chErr)
		}
	})
	require.NoError(t, fileutil.Chdir(proj.Root))
	return proj.Root, userCfgPath
}

func casObjectExists(projectRoot, kind, id string) bool {
	dir := filepath.Join(projectRoot, paths.ProcessDir, objects.GetDirectoryFromKind(kind))
	cas := filecas.NewContentAddressableStorage(dir, kind)
	_, err := cas.Read(id)
	return err == nil
}

func countPresentStarterSpineObjects(projectRoot string) []string {
	var present []string
	for _, spec := range CanonicalStarterSpineObjects() {
		if casObjectExists(projectRoot, spec.Kind, spec.ID) {
			present = append(present, spec.ID)
		}
	}
	return present
}

func writeStarterCheckCASObject(t *testing.T, projectRoot, kind, id, yamlBody string) {
	t.Helper()
	dir := filepath.Join(projectRoot, paths.ProcessDir, objects.GetDirectoryFromKind(kind))
	cas := filecas.NewContentAddressableStorage(dir, kind)
	require.NoError(t, cas.Create(id, []byte(yamlBody)))
}

type starterCheckJSONOutput struct {
	Summary struct {
		Warnings         int `json:"warnings"`
		PublicWarnings   int `json:"public_warnings"`
		InternalWarnings int `json:"internal_warnings"`
	} `json:"summary"`
	ResultsByKind map[string][]struct {
		ID     string `json:"id"`
		Issues []struct {
			Tier     int    `json:"tier"`
			Category string `json:"category"`
			Message  string `json:"message"`
		} `json:"issues"`
	} `json:"results_by_kind"`
}

// captureCommandOutput runs fn after routing the command's output to a buffer.
// Command output is read from the command context, so the process-wide
// os.Stdout stays unchanged and background loggers can read it without a race.
func captureCommandOutput(t *testing.T, cmd *cobra.Command, fn func()) []byte {
	t.Helper()
	var buf bytes.Buffer
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &buf))
	cmd.SetOut(&buf)
	fn()
	return buf.Bytes()
}

func assertSystemCheckZeroSpineIssuesAndWarnings(t *testing.T) {
	t.Helper()
	chk := NewCheckCmd()
	chk.SilenceUsage = true
	chk.SilenceErrors = true
	chk.SetArgs([]string{"-f", "json"})
	rawJSON := captureCommandOutput(t, chk, func() {
		if chkRunErr := chk.Execute(); chkRunErr != nil {
			// Bundled ASK/PROMPT templates may have pre-existing Tier 1 issues; inspect parsed JSON directly below.
			t.Logf("system check returned error (inspecting parsed JSON for spine/warnings): %v", chkRunErr)
		}
	})
	var report starterCheckJSONOutput
	require.NoError(t, json.Unmarshal(rawJSON, &report), "parse system check JSON: %s", string(rawJSON))
	assert.Equal(t, 0, report.Summary.Warnings, "expected zero warnings from system check")
	assert.Equal(t, 0, report.Summary.PublicWarnings, "expected zero public warnings from system check")
	assert.Equal(t, 0, report.Summary.InternalWarnings, "expected zero internal warnings from system check")

	checkedKinds := []string{
		objects.KindAccount,
		objects.KindOrganization,
		objects.KindMission,
		objects.KindVision,
		objects.KindGoal,
		objects.KindWorkstream,
		objects.KindMilestone,
		objects.KindPriorityPlan,
		objects.KindRequirement,
		objects.KindCriteria,
		objects.KindTestCase,
		objects.KindBacklogItem,
	}
	for _, kind := range checkedKinds {
		for _, entry := range report.ResultsByKind[kind] {
			assert.Empty(t, entry.Issues, "expected zero issues on %s (%s), got: %+v", entry.ID, kind, entry.Issues)
		}
	}
}

func TestInit_NoStarterAndExperiencedFlags(t *testing.T) {
	root, _ := chdirIsolatedTempProject(t)

	// Verify --experienced dry-run and flag resolution trigger no-starter mode.
	dryCmd := NewInitCmd()
	var dryOut bytes.Buffer
	dryCmd.SetOut(&dryOut)
	dryCmd.SetArgs([]string{"--experienced", "--dry-run"})
	require.NoError(t, dryCmd.Execute())
	assert.Contains(t, dryOut.String(), "skipped (--no-starter / user preference")

	cmd := NewInitCmd()
	cmd.SetArgs([]string{"--no-starter"})
	require.NoError(t, cmd.Execute())

	assert.Empty(t, countPresentStarterSpineObjects(root),
		"expected 0 starter spine objects with --no-starter")
	assert.True(t, casObjectExists(root, objects.KindAccount, pkgctx.SystemAccountID),
		"ACC-SYSTEM should still be seeded")

	payload, err := whatsnext.GetOrRecoverPayload(context.Background(), nil, root, 30*time.Second)
	require.NoError(t, err)
	require.NotNil(t, payload)
	assert.Nil(t, payload.LeadPlan, "clean init should not populate a starter lead plan")

	assertSystemCheckZeroSpineIssuesAndWarnings(t)
}

func TestInit_UserConfigNoStarterPreference(t *testing.T) {
	root, cfgPath := chdirIsolatedTempProject(t)
	require.NoError(t, config.SetUserInitNoStarter(true))
	assert.FileExists(t, cfgPath)

	cmd := NewInitCmd()
	cmd.SetArgs([]string{})
	require.NoError(t, cmd.Execute())

	assert.Empty(t, countPresentStarterSpineObjects(root),
		"user config init.no_starter=true should skip starter spine seeding without CLI flags")
}

func TestStarterRemove_DryRunAndAtomicExecution(t *testing.T) {
	root, _ := chdirIsolatedTempProject(t)

	initCmd := NewInitCmd()
	initCmd.SetArgs([]string{})
	require.NoError(t, initCmd.Execute())
	require.Len(t, countPresentStarterSpineObjects(root), len(CanonicalStarterSpineObjects()))

	assertSystemCheckZeroSpineIssuesAndWarnings(t)

	now := time.Now().UTC().Format(time.RFC3339)
	writeStarterCheckCASObject(t, root, objects.KindGoal, "GOAL-USER-001",
		"id: GOAL-USER-001\nkind: goal\nschema_version: 2.0.0\nnamespace_id: zqk:kernel\ntitle: \"User primary engineering goal\"\ndescription: \"User primary goal description for starter removal verification.\"\nmetric: first user milestone delivered\ntarget: \"1\"\nstatus: active\ncreated_by: ACC-SYSTEM\nupdated_by: ACC-SYSTEM\ncreated_at: \""+now+"\"\nupdated_at: \""+now+"\"\n",
	)
	writeStarterCheckCASObject(t, root, objects.KindVision, "VIS-USER-001",
		"id: VIS-USER-001\nkind: vision\nschema_version: 2.0.0\nnamespace_id: zqk:kernel\ntitle: User Product Vision\nnarrative: \"User product engineering narrative for starter removal verification.\"\ndescription: \"User product vision description for starter removal verification.\"\nstatus: active\ngoal_refs:\n  - GOAL-USER-001\n  - GOAL-STARTER-COMMUNITY-001\ncreated_by: ACC-SYSTEM\nupdated_by: ACC-SYSTEM\ncreated_at: \""+now+"\"\nupdated_at: \""+now+"\"\n",
	)

	dryCmd := NewStarterRemoveCmd()
	dryCmd.SetArgs([]string{"--dry-run", "-f", "json"})
	dryBytes := captureCommandOutput(t, dryCmd, func() {
		require.NoError(t, dryCmd.Execute())
	})
	var dryReport StarterRemoveReport
	require.NoError(t, json.Unmarshal(dryBytes, &dryReport), "dry-run JSON: %s", string(dryBytes))
	assert.True(t, dryReport.DryRun)
	assert.Equal(t, len(CanonicalStarterSpineObjects()), dryReport.StarterFoundCount)
	assert.Equal(t, 0, dryReport.RemovedCount)
	assert.NotEmpty(t, dryReport.Unlinked)
	assert.Len(t, countPresentStarterSpineObjects(root), len(CanonicalStarterSpineObjects()))

	rmCmd := NewStarterRemoveCmd()
	rmCmd.SetArgs([]string{"-f", "json"})
	rmBytes := captureCommandOutput(t, rmCmd, func() {
		require.NoError(t, rmCmd.Execute())
	})
	var rmReport StarterRemoveReport
	require.NoError(t, json.Unmarshal(rmBytes, &rmReport), "remove JSON: %s", string(rmBytes))
	assert.False(t, rmReport.DryRun)
	assert.Equal(t, len(CanonicalStarterSpineObjects()), rmReport.RemovedCount)
	assert.Empty(t, countPresentStarterSpineObjects(root), "all starter objects including ORG-STARTER-COMMUNITY-001 must be removed")

	visDir := filepath.Join(root, paths.ProcessDir, objects.GetDirectoryFromKind(objects.KindVision))
	visCAS := filecas.NewContentAddressableStorage(visDir, objects.KindVision)
	visRaw, err := visCAS.Read("VIS-USER-001")
	require.NoError(t, err)
	assert.Contains(t, string(visRaw), "GOAL-USER-001")
	assert.NotContains(t, string(visRaw), "GOAL-STARTER-COMMUNITY-001")

	assertSystemCheckZeroSpineIssuesAndWarnings(t)
}
