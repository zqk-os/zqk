package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/rootruntime"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedSingleCASObjectForPlan349(t *testing.T, projectRoot, kind, id, status string) string {
	t.Helper()
	dirName := objects.GetDirectoryFromKind(kind)
	kindDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), dirName)
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll %s: %v", kindDir, err)
	}
	raw := []byte("id: " + id + "\nkind: " + kind + "\nschema_version: \"" + objects.DefaultSchemaVersion + "\"\ntitle: " + id + "\nstatus: " + status + "\n")
	hash := filecas.CalculateSHA256Hash(raw)
	fp := filepath.Join(kindDir, hash+".yaml")
	if err := fileutil.WriteFile(fp, raw, paths.FilePerm644); err != nil {
		t.Fatalf("write CAS file %s: %v", id, err)
	}
	cas := storagepkg.NewContentAddressableStorage(kindDir, kind)
	if err := cas.GetIndex().SetMapping(id, hash); err != nil {
		t.Fatalf("SetMapping %s: %v", id, err)
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("save CAS index: %v", err)
	}
	return fp
}

func TestSystemCheck_NonexistentExplicitID_FailsClosed_GH3538(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.check.gh3538",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })

	validID := "GOAL-1798306091000000001-35380001"
	seedSingleCASObjectForPlan349(t, project.Root, objects.KindGoal, validID, objects.ObjectStatusActive)

	missingID := "BLI-1111111111111111111-00000000"
	var outBuf, errBuf bytes.Buffer
	cmd := NewCheckCmd()
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{missingID, "--workers", "1", "--fast"})
	cli.SetContext(cmd, cli.ContextForProjectAndProfile(project.Root, "test"))
	ctx, cancel := context.WithTimeout(pkgctx.WithCommandOutputWriter(context.Background(), &outBuf), 30*time.Second)
	defer cancel()
	cmd.SetContext(ctx)

	err := cmd.Execute()
	if err == nil {
		t.Fatalf("expected non-zero not-found error for nonexistent ID %s, got nil\nstdout:\n%s\nstderr:\n%s", missingID, outBuf.String(), errBuf.String())
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not found") || !strings.Contains(err.Error(), missingID) {
		t.Fatalf("expected error naming %s as not found, got: %v", missingID, err)
	}
	if code := rootruntime.ExitCodeFromError(err); code == 0 {
		t.Fatalf("expected non-zero exit code for missing ID, got 0")
	}
	combined := outBuf.String() + errBuf.String()
	if strings.Contains(combined, "Validating 0 objects") {
		t.Fatalf("must not print 'Validating 0 objects' for nonexistent ID, got:\n%s", combined)
	}
	if strings.Contains(combined, "No CAS object issues found") {
		t.Fatalf("must not report 'No CAS object issues found' for nonexistent ID, got:\n%s", combined)
	}
}

func TestSystemCheck_MixedValidAndMissingIDs_FailsClosed_GH3538(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.check.gh3538.mixed",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })

	validID := "GOAL-1798306091000000002-35380002"
	seedSingleCASObjectForPlan349(t, project.Root, objects.KindGoal, validID, objects.ObjectStatusActive)

	missingID := "BLI-1111111111111111111-00000001"
	var outBuf, errBuf bytes.Buffer
	cmd := NewCheckCmd()
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{validID, missingID, "--workers", "1", "--fast"})
	cli.SetContext(cmd, cli.ContextForProjectAndProfile(project.Root, "test"))
	ctx, cancel := context.WithTimeout(pkgctx.WithCommandOutputWriter(context.Background(), &outBuf), 30*time.Second)
	defer cancel()
	cmd.SetContext(ctx)

	err := cmd.Execute()
	if err == nil {
		t.Fatalf("expected error when any explicit ID is missing, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not found") || !strings.Contains(err.Error(), missingID) {
		t.Fatalf("expected not-found error naming %s, got: %v", missingID, err)
	}
	if strings.Contains(err.Error(), validID) {
		t.Fatalf("valid ID %s should not be listed as missing, got: %v", validID, err)
	}
}

func TestSystemCheck_ValidExplicitID_SucceedsDiscovery_GH3538(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.check.gh3538.valid",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })

	validID := "GOAL-1798306091000000003-35380003"
	seedSingleCASObjectForPlan349(t, project.Root, objects.KindGoal, validID, objects.ObjectStatusActive)

	var outBuf, errBuf bytes.Buffer
	cmd := NewCheckCmd()
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{validID, "--workers", "1", "--fast"})
	cli.SetContext(cmd, cli.ContextForProjectAndProfile(project.Root, "test"))
	ctx, cancel := context.WithTimeout(pkgctx.WithCommandOutputWriter(context.Background(), &outBuf), 30*time.Second)
	defer cancel()
	cmd.SetContext(ctx)

	err := cmd.Execute()
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("valid explicit ID %s should not return not found, got: %v", validID, err)
	}
	if err != nil && !isCompletedSystemCheckError(err) {
		t.Fatalf("unexpected non-verdict error for valid explicit ID %s: %v", validID, err)
	}
}

func TestValidateRequestedTargetIDsFound_DraftPlaneAndMultiple_GH3538(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	draftID := "DOC-1798306091000000004-3538draft"
	draftPath := storagepkg.ObjectDraftPlanePath(root, objects.KindDocEntry, draftID)
	if err := fileutil.MkdirAll(filepath.Dir(draftPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir draft dir: %v", err)
	}
	if err := fileutil.WriteFile(draftPath, []byte("id: "+draftID+"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write draft file: %v", err)
	}

	draftCtx := &AsyncCheckContext{
		ProjectRoot:       root,
		TargetIDs:         []string{draftID},
		EnqueuedObjectIDs: map[string]bool{},
	}
	err := validateRequestedTargetIDsFound(draftCtx)
	if err == nil || !strings.Contains(err.Error(), "not found") || !strings.Contains(err.Error(), "draft plane") {
		t.Fatalf("expected draft-plane not-found error, got: %v", err)
	}

	multiCtx := &AsyncCheckContext{
		ProjectRoot:       root,
		TargetIDs:         []string{draftID, "BLI-MISSING-1", "BLI-MISSING-1"},
		EnqueuedObjectIDs: map[string]bool{},
	}
	errMulti := validateRequestedTargetIDsFound(multiCtx)
	if errMulti == nil || !strings.Contains(errMulti.Error(), "objects not found") || !strings.Contains(errMulti.Error(), "BLI-MISSING-1") {
		t.Fatalf("expected multi not-found error, got: %v", errMulti)
	}
}

func buildTierCheckTestCmd(t *testing.T, outBuf *bytes.Buffer, tier int, extraFlags ...string) (*cobra.Command, *cli.Context) {
	t.Helper()
	cmd := NewCheckCmd()
	if err := cmd.Flags().Set("tier", strconv.Itoa(tier)); err != nil {
		t.Fatalf("set --tier: %v", err)
	}
	if err := cmd.Flags().Set("fast", "true"); err != nil {
		t.Fatalf("set --fast: %v", err)
	}
	for i := 0; i+1 < len(extraFlags); i += 2 {
		if err := cmd.Flags().Set(extraFlags[i], extraFlags[i+1]); err != nil {
			t.Fatalf("set --%s: %v", extraFlags[i], err)
		}
	}
	root := t.TempDir()
	ctx := cli.ContextForProjectAndProfile(root, "test")
	cli.SetContext(cmd, ctx)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), outBuf))
	return cmd, ctx
}

func TestSystemCheck_Tier1PreservesLayer2AndLayer3Tables_GH3536(t *testing.T) {
	t.Parallel()

	rawResults := []CheckResult{
		{
			ObjectID:   "GOAL-3536-READY",
			ObjectKind: objects.KindGoal,
			Status:     objects.ObjectStatusActive,
			Issues:     nil,
		},
		{
			ObjectID:   "BLI-3536-DONE",
			ObjectKind: objects.KindBacklogItem,
			Status:     objects.ObjectStatusComplete,
			Issues:     nil,
		},
		{
			ObjectID:   "BLI-3536-WARN",
			ObjectKind: objects.KindBacklogItem,
			Status:     objects.ObjectStatusPlanned,
			Issues: []Issue{
				{
					Tier:     2,
					Category: "instance_validation",
					Message:  "advisory warning only",
				},
			},
		},
	}

	var plainBuf bytes.Buffer
	plainCmd, plainCtx := buildTierCheckTestCmd(t, &plainBuf, 0)
	plainErr := outputResultsWithUnfiltered(plainCmd, plainCtx, rawResults, rawResults, nil, nil, nil)
	if scErr, ok := plainErr.(*SystemCheckError); !ok || scErr.ExitCode() != 3 {
		t.Fatalf("expected plain check with tier-2 warning to exit 3, got %v", plainErr)
	}

	var tier1Buf bytes.Buffer
	tier1Cmd, tier1Ctx := buildTierCheckTestCmd(t, &tier1Buf, 1)
	filtered := filterResultsByTierIfNeeded(tier1Cmd, rawResults)
	tier1Err := outputResultsWithUnfiltered(tier1Cmd, tier1Ctx, filtered, rawResults, nil, nil, nil)
	if tier1Err != nil {
		t.Fatalf("expected --tier 1 with only tier-2 warning to exit 0, got %v", tier1Err)
	}

	tier1Out := tier1Buf.String()
	if strings.Contains(tier1Out, "No objects ready for execution") {
		t.Fatalf("--tier 1 must preserve Layer 2 ready objects, got:\n%s", tier1Out)
	}
	if strings.Contains(tier1Out, "No completed objects found") {
		t.Fatalf("--tier 1 must preserve Layer 3 completed objects, got:\n%s", tier1Out)
	}
	if !strings.Contains(tier1Out, "Goal") || !strings.Contains(tier1Out, "Backlog item") {
		t.Fatalf("--tier 1 table missing expected Layer 2/3 kind rows, got:\n%s", tier1Out)
	}
	if !strings.Contains(tier1Out, "1 active") || !strings.Contains(tier1Out, "1 complete") {
		t.Fatalf("--tier 1 table missing expected Layer 2/3 status breakdown counts, got:\n%s", tier1Out)
	}
	if !strings.Contains(tier1Out, "No Tier 1 CAS object issues found.") {
		t.Fatalf("expected honest Tier 1 empty message in Layer 1, got:\n%s", tier1Out)
	}
	if strings.Contains(tier1Out, "advisory warning only") {
		t.Fatalf("--tier 1 must not leak Tier 2 warning into Layer 1, got:\n%s", tier1Out)
	}
}

func TestSystemCheck_Tier1WithTier1Blocker_AndFormatIDsBoundary_GH3536(t *testing.T) {
	t.Parallel()

	rawResults := []CheckResult{
		{
			ObjectID:   "GOAL-3536-READY-2",
			ObjectKind: objects.KindGoal,
			Status:     objects.ObjectStatusActive,
		},
		{
			ObjectID:   "BLI-3536-DONE-2",
			ObjectKind: objects.KindBacklogItem,
			Status:     objects.ObjectStatusComplete,
		},
		{
			ObjectID:   "BLI-3536-BLOCKER",
			ObjectKind: objects.KindBacklogItem,
			Status:     objects.ObjectStatusPlanned,
			Issues: []Issue{
				{
					Tier:     1,
					Category: "instance_validation",
					Message:  "missing required priority_plan_ref",
				},
			},
		},
	}

	var tableBuf bytes.Buffer
	tableCmd, tableCtx := buildTierCheckTestCmd(t, &tableBuf, 1)
	filtered := filterResultsByTierIfNeeded(tableCmd, rawResults)
	err := outputResultsWithUnfiltered(tableCmd, tableCtx, filtered, rawResults, nil, nil, nil)
	if scErr, ok := err.(*SystemCheckError); !ok || scErr.ExitCode() != 1 {
		t.Fatalf("expected exit 1 SystemCheckError for Tier 1 blocker, got %v", err)
	}
	out := tableBuf.String()
	if !strings.Contains(out, "missing required priority_plan_ref") {
		t.Fatalf("expected Tier 1 blocker in Layer 1, got:\n%s", out)
	}
	if strings.Contains(out, "No objects ready for execution") || strings.Contains(out, "No completed objects found") {
		t.Fatalf("expected Layer 2 and Layer 3 counts to remain populated alongside Tier 1 blocker, got:\n%s", out)
	}
	if !strings.Contains(out, "1 active") || !strings.Contains(out, "1 complete") {
		t.Fatalf("expected Layer 2/3 status breakdown counts alongside Tier 1 blocker, got:\n%s", out)
	}

	// Negative boundary: --tier 1 --format ids must only emit Tier 1 failing IDs, never clean Layer 2/3 objects.
	var idsBuf bytes.Buffer
	idsCmd, idsCtx := buildTierCheckTestCmd(t, &idsBuf, 1, "format", "ids")
	filteredIDs := filterResultsByTierIfNeeded(idsCmd, rawResults)
	if err := outputResultsWithUnfiltered(idsCmd, idsCtx, filteredIDs, rawResults, nil, nil, nil); err != nil {
		t.Fatalf("--format ids returned unexpected error: %v", err)
	}
	gotIDs := strings.TrimSpace(idsBuf.String())
	if gotIDs != "BLI-3536-BLOCKER" {
		t.Fatalf("expected only Tier 1 failing ID in --format ids, got %q", gotIDs)
	}

	// Boundary: explicit --layer 1 with --tier 1 still honors --layer 1.
	var layer1Buf bytes.Buffer
	layer1Cmd, layer1Ctx := buildTierCheckTestCmd(t, &layer1Buf, 1, "layer", "1")
	filteredL1 := filterResultsByTierIfNeeded(layer1Cmd, rawResults)
	layer1Err := outputResultsWithUnfiltered(layer1Cmd, layer1Ctx, filteredL1, rawResults, nil, nil, nil)
	if scErr, ok := layer1Err.(*SystemCheckError); !ok || scErr.ExitCode() != 1 {
		t.Fatalf("expected exit 1 SystemCheckError for --tier 1 --layer 1, got %v", layer1Err)
	}
	if !strings.Contains(layer1Buf.String(), "No completed objects found") {
		t.Fatalf("expected --layer 1 to exclude Layer 3 completed objects, got:\n%s", layer1Buf.String())
	}
}
