package bootstrap

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vds"
)

func prepareVDSBootstrapRoot(t *testing.T) (string, logging.Logger) {
	t.Helper()
	if ManifestPaths() == nil {
		t.Skip("no embedded manifest (archive missing from this build)")
	}
	logger := logging.NewLogger(io.Discard, logging.InfoLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))
	return t.TempDir(), logger
}

func TestExtractTo_SeedsDefaultVDSProfilesAndEvaluatesPass(t *testing.T) {
	t.Parallel()
	projectRoot, logger := prepareVDSBootstrapRoot(t)
	if err := ExtractTo(projectRoot, logger, false); err != nil {
		t.Fatalf("ExtractTo failed: %v", err)
	}

	// Verify all 3 default VDS files exist under docs/quality/.
	for _, rel := range []string{
		vds.DefaultSpineProfileRel,
		vds.DefaultCustomizationProfileRel,
		vds.DefaultChunksRel,
	} {
		full := filepath.Join(projectRoot, rel)
		data, err := fileutil.ReadFile(full)
		if err != nil {
			t.Fatalf("expected bootstrap to seed %s: %v", rel, err)
		}
		lower := strings.ToLower(string(data))
		for _, frag := range CommunityBootstrapDenylist() {
			if strings.Contains(lower, strings.ToLower(frag)) {
				t.Fatalf("seed impermeability violation: %s contains denylist fragment %q", rel, frag)
			}
		}
	}

	// Verify VDS evaluate passes out of the box on the bootstrapped workspace.
	spine, cust, err := vds.ResolveProfiles(projectRoot, "", "")
	if err != nil {
		t.Fatalf("vds.ResolveProfiles failed: %v", err)
	}
	chunks, err := vds.LoadChunks(filepath.Join(projectRoot, vds.DefaultChunksRel))
	if err != nil {
		t.Fatalf("vds.LoadChunks failed: %v", err)
	}
	rep := vds.Evaluate(context.Background(), chunks, spine, cust, vds.EvalOptions{ProjectRoot: projectRoot})
	if !rep.Passed() {
		t.Fatalf("expected bootstrapped VDS profiles to evaluate PASS, got verdict=%s failed=%v", rep.Verdict, rep.FailedChunkIDs)
	}
	if rep.CustomizationID != "verifiable_decomposition_customization_v1" {
		t.Fatalf("expected default customization profile loaded, got %q", rep.CustomizationID)
	}

	// Non-force re-extract preserves custom edits.
	custPath := filepath.Join(projectRoot, vds.DefaultCustomizationProfileRel)
	customData := "schema_version: 1\nprofile_id: user_custom_v1\nproject_id: sample\n"
	if err := fileutil.WriteFile(custPath, []byte(customData), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing custom customization file: %v", err)
	}
	if err := ExtractTo(projectRoot, logger, false); err != nil {
		t.Fatalf("second ExtractTo(force=false) failed: %v", err)
	}
	got, err := fileutil.ReadFile(custPath)
	if err != nil {
		t.Fatalf("failed reading customization file: %v", err)
	}
	if string(got) != customData {
		t.Fatal("ExtractTo(force=false) unexpectedly overwrote user customization profile")
	}

	// Force re-extract restores defaults.
	if err := ExtractTo(projectRoot, logger, true); err != nil {
		t.Fatalf("ExtractTo(force=true) failed: %v", err)
	}
	restored, err := fileutil.ReadFile(custPath)
	if err != nil {
		t.Fatalf("failed reading restored customization file: %v", err)
	}
	if string(restored) != vds.DefaultEmbeddedCustomizationProfileYAML {
		t.Fatal("ExtractTo(force=true) did not restore default customization profile")
	}
}

func TestExtractTo_VDSSeedBlockedDirReturnsError(t *testing.T) {
	t.Parallel()
	projectRoot, logger := prepareVDSBootstrapRoot(t)
	if err := fileutil.WriteFile(filepath.Join(projectRoot, "docs"), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing docs blocker: %v", err)
	}
	err := ExtractTo(projectRoot, logger, false)
	if err == nil || !strings.Contains(err.Error(), "failed to seed default VDS profiles") {
		t.Fatalf("expected VDS profile seed error when docs/ is blocked, got: %v", err)
	}
}
