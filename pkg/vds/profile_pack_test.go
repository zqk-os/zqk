package vds

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDefaultEmbeddedProfiles_StaticFloorAndSeedImpermeability(t *testing.T) {
	t.Parallel()

	var spine SpineProfile
	if err := yaml.Unmarshal([]byte(DefaultEmbeddedSpineProfileYAML), &spine); err != nil {
		t.Fatalf("DefaultEmbeddedSpineProfileYAML failed to parse: %v", err)
	}
	if spine.ProfileID != "verifiable_decomposition_spine_v1" {
		t.Fatalf("unexpected spine profile_id: %q", spine.ProfileID)
	}
	if len(spine.Stages) != len(StageIDs) {
		t.Fatalf("expected %d rigid stages, got %d", len(StageIDs), len(spine.Stages))
	}

	var cust Customization
	if err := yaml.Unmarshal([]byte(DefaultEmbeddedCustomizationProfileYAML), &cust); err != nil {
		t.Fatalf("DefaultEmbeddedCustomizationProfileYAML failed to parse: %v", err)
	}
	if cust.ProfileID != "verifiable_decomposition_customization_v1" {
		t.Fatalf("unexpected customization profile_id: %q", cust.ProfileID)
	}
	if cust.TestExecution.Mode != "foreground" {
		t.Fatalf("expected default test_execution.mode 'foreground', got %q", cust.TestExecution.Mode)
	}
	if cust.ProcessData.Mutation != "cli_only" {
		t.Fatalf("expected process_data.mutation 'cli_only', got %q", cust.ProcessData.Mutation)
	}

	// Seed impermeability: embedded defaults must carry zero studio/pack ontology fragments.
	denyFragments := []string{
		"mmorch",
		"cap_night_duty",
		"cap_background",
		"tpm_orchestration",
		"orchestrate_command",
		"paste_applescript",
		"zqk_cursor",
	}
	payloads := map[string]string{
		"spine":         DefaultEmbeddedSpineProfileYAML,
		"customization": DefaultEmbeddedCustomizationProfileYAML,
		"chunks":        exampleChunksYAML(),
	}
	for name, body := range payloads {
		lower := strings.ToLower(body)
		for _, frag := range denyFragments {
			if strings.Contains(lower, frag) {
				t.Fatalf("seed impermeability violation: %s template contains forbidden fragment %q", name, frag)
			}
		}
	}
}

func TestEnsureDefaultProfilePack_ShovelReadyEvaluateAndIdempotency(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	res, err := EnsureDefaultProfilePack(dir)
	if err != nil {
		t.Fatalf("EnsureDefaultProfilePack failed: %v", err)
	}
	if !res.SpineCreated || !res.CustomizationCreated || !res.ChunksCreated {
		t.Fatalf("expected all 3 default VDS files created on fresh dir, got %+v", res)
	}

	// Verify out-of-the-box evaluation passes cleanly with loaded spine + customization.
	spine, cust, err := ResolveProfiles(dir, "", "")
	if err != nil {
		t.Fatalf("ResolveProfiles failed: %v", err)
	}
	chunks, err := LoadChunks(res.ChunksPath)
	if err != nil {
		t.Fatalf("LoadChunks failed: %v", err)
	}
	rep := Evaluate(context.Background(), chunks, spine, cust, EvalOptions{ProjectRoot: dir})
	if !rep.Passed() {
		t.Fatalf("expected default VDS profile pack evaluation to PASS, got verdict=%s failed=%v", rep.Verdict, rep.FailedChunkIDs)
	}
	if rep.SpineProfileID != "verifiable_decomposition_spine_v1" {
		t.Fatalf("expected SpineProfileID 'verifiable_decomposition_spine_v1', got %q", rep.SpineProfileID)
	}
	if rep.CustomizationID != "verifiable_decomposition_customization_v1" {
		t.Fatalf("expected CustomizationID 'verifiable_decomposition_customization_v1', got %q", rep.CustomizationID)
	}
	if rep.TestMode != "foreground" {
		t.Fatalf("expected TestMode 'foreground', got %q", rep.TestMode)
	}

	// Customize file and verify second non-force call preserves user edits.
	customOverride := "schema_version: 1\nprofile_id: custom_local_v1\nproject_id: custom\n"
	if err := fileutil.WriteFile(res.CustomizationPath, []byte(customOverride), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing custom override: %v", err)
	}
	res2, err := EnsureDefaultProfilePack(dir)
	if err != nil {
		t.Fatalf("second EnsureDefaultProfilePack failed: %v", err)
	}
	if res2.SpineCreated || res2.CustomizationCreated || res2.ChunksCreated {
		t.Fatalf("expected second EnsureDefaultProfilePack to preserve existing files, got %+v", res2)
	}
	got, err := fileutil.ReadFile(res.CustomizationPath)
	if err != nil {
		t.Fatalf("failed reading customization file: %v", err)
	}
	if string(got) != customOverride {
		t.Fatalf("non-force EnsureDefaultProfilePack overwrote user customization")
	}

	// Force re-init restores defaults.
	resForce, err := InitDefaultProfilePack(dir, true)
	if err != nil {
		t.Fatalf("InitDefaultProfilePack(force=true) failed: %v", err)
	}
	if !resForce.SpineCreated || !resForce.CustomizationCreated || !resForce.ChunksCreated {
		t.Fatalf("expected force=true to recreate all 3 files, got %+v", resForce)
	}
	restored, err := fileutil.ReadFile(res.CustomizationPath)
	if err != nil {
		t.Fatalf("failed reading restored customization file: %v", err)
	}
	if string(restored) != DefaultEmbeddedCustomizationProfileYAML {
		t.Fatalf("force=true did not restore DefaultEmbeddedCustomizationProfileYAML")
	}
}

func TestEnsureCustomizationProfile_Standalone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	p, created, err := EnsureCustomizationProfile(dir)
	if err != nil || !created {
		t.Fatalf("EnsureCustomizationProfile failed: created=%v err=%v", created, err)
	}
	if p != filepath.Join(dir, DefaultCustomizationProfileRel) {
		t.Fatalf("unexpected customization path: %s", p)
	}
	_, created2, err := EnsureCustomizationProfile(dir)
	if err != nil || created2 {
		t.Fatalf("second EnsureCustomizationProfile should be no-op: created=%v err=%v", created2, err)
	}
}

func TestDefaultProfilePack_NegativeBoundaries(t *testing.T) {
	t.Parallel()

	for _, root := range []string{"", "   "} {
		if _, err := EnsureDefaultProfilePack(root); err == nil {
			t.Fatalf("expected error for empty projectRoot %q in EnsureDefaultProfilePack", root)
		}
		if _, _, err := EnsureCustomizationProfile(root); err == nil {
			t.Fatalf("expected error for empty projectRoot %q in EnsureCustomizationProfile", root)
		}
		if _, _, err := InitChunksFile(root, false); err == nil {
			t.Fatalf("expected error for empty projectRoot %q in InitChunksFile", root)
		}
	}

	// Blocked parent directory (regular file at docs/) should return an error cleanly.
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "docs")
	if err := fileutil.WriteFile(blocker, []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing blocker file: %v", err)
	}
	if _, err := EnsureDefaultProfilePack(tmp); err == nil {
		t.Fatal("expected error when docs/ is blocked by a regular file")
	}
}
