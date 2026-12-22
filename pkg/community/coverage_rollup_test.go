package community_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupTestProfile(t *testing.T, profile string) (string, string, *community.CoverageRollupReport) {
	t.Helper()
	dir := t.TempDir()
	profilePath := filepath.Join(dir, "coverage.out")
	require.NoError(t, fileutil.WriteFile(profilePath, []byte(profile), paths.FilePerm644))

	report, err := community.ParseCoverProfile(profilePath)
	require.NoError(t, err)
	return dir, profilePath, report
}

// TestCoverageRollup_ParseAndVerifyArtifact satisfies CRIT-1793575220034202000-1b185e5b:
// automated package coverage rollups emit a verified statement-coverage telemetry artifact.
func TestCoverageRollup_ParseAndVerifyArtifact(t *testing.T) {
	t.Parallel()

	profile := strings.Join([]string{
		"mode: atomic",
		"github.com/zqk-os/zqk/pkg/community/coverage_rollup.go:10.2,20.3 5 1",
		"github.com/zqk-os/zqk/pkg/community/coverage_rollup.go:21.2,30.3 5 0",
		"github.com/zqk-os/zqk/pkg/paths/constants.go:1.1,10.2 10 10",
		"github.com/zqk-os/zqk/cmd/zqk/main.go:1.1,5.2 2 0",
		"",
	}, "\n")

	dir, _, report := setupTestProfile(t, profile)
	require.NotNil(t, report)

	assert.Equal(t, community.CoverageRollupSchema, report.Schema)
	assert.Equal(t, 22, report.TotalStatements)
	assert.Equal(t, 15, report.CoveredStatements)
	assert.InDelta(t, 68.1818, report.CoveragePct, 0.01)
	assert.Equal(t, 3, report.PackageCount)
	assert.Equal(t, 1, report.HighCount)   // pkg/paths @ 100%
	assert.Equal(t, 1, report.MediumCount) // pkg/community @ 50%
	assert.Equal(t, 1, report.LowCount)    // cmd/zqk @ 0%
	assert.False(t, report.MeetsThreshold)
	assert.Equal(t, community.DefaultCoverageThresholdPct, report.ThresholdPct)
	require.NotEmpty(t, report.SourceProfileSHA256)
	require.Len(t, report.Packages, 3)

	byPkg := map[string]community.PackageCoverageEntry{}
	for _, entry := range report.Packages {
		byPkg[entry.Package] = entry
	}
	assert.Equal(t, community.CoverageBandMedium, byPkg["pkg/community"].Band)
	assert.Equal(t, community.CoverageBandHigh, byPkg["pkg/paths"].Band)
	assert.Equal(t, community.CoverageBandLow, byPkg["cmd/zqk"].Band)

	artifactPath, checksumPath, err := community.WriteVerifiedCoverageArtifact(dir, report)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, community.CoverageArtifactFilename), artifactPath)
	assert.Equal(t, artifactPath+".sha256", checksumPath)
	require.FileExists(t, artifactPath)
	require.FileExists(t, checksumPath)

	verified, err := community.VerifyCoverageArtifact(artifactPath)
	require.NoError(t, err)
	require.NotNil(t, verified)
	assert.True(t, verified.Verified)
	assert.Equal(t, report.SourceProfileSHA256, verified.SourceProfileSHA256)
	assert.Equal(t, report.CoveragePct, verified.CoveragePct)

	raw, err := fileutil.ReadFile(artifactPath)
	require.NoError(t, err)
	var decoded community.CoverageRollupReport
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, community.CoverageRollupSchema, decoded.Schema)
}

func TestCoverageRollup_FailClosedOnMissingOrEmpty(t *testing.T) {
	t.Parallel()

	_, err := community.ParseCoverProfile(filepath.Join(t.TempDir(), "missing.out"))
	require.Error(t, err)
	assert.ErrorIs(t, err, community.ErrCoverageProfileMissing)

	emptyPath := filepath.Join(t.TempDir(), "empty.out")
	require.NoError(t, fileutil.WriteFile(emptyPath, []byte("mode: atomic\n"), paths.FilePerm644))
	_, err = community.ParseCoverProfile(emptyPath)
	require.Error(t, err)
	assert.ErrorIs(t, err, community.ErrCoverageProfileEmpty)

	_, err = community.ParseCoverProfileBytes(nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, community.ErrCoverageProfileEmpty)
}

func TestCoverageRollup_VerifyDetectsTamper(t *testing.T) {
	t.Parallel()

	profile := "mode: set\ngithub.com/zqk-os/zqk/pkg/community/a.go:1.1,2.2 4 4\n"
	dir, _, report := setupTestProfile(t, profile)
	report.ThresholdPct = 50
	report.MeetsThreshold = report.CoveragePct >= report.ThresholdPct

	artifactPath, _, err := community.WriteVerifiedCoverageArtifact(dir, report)
	require.NoError(t, err)

	tampered := []byte(`{"schema":"zqk_package_coverage_rollup_v1","total_statements":1}`)
	require.NoError(t, fileutil.WriteFile(artifactPath, tampered, paths.FilePerm644))

	_, err = community.VerifyCoverageArtifact(artifactPath)
	require.Error(t, err)
	assert.ErrorIs(t, err, community.ErrCoverageArtifactTampered)
}

func TestCoverageRollup_AtomicWriteAndConstantTimeVerify(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	profilePath := filepath.Join(dir, "coverage.out")
	profile := "mode: atomic\ngithub.com/zqk-os/zqk/pkg/community/coverage_rollup.go:1.1,10.2 10 1\n"
	require.NoError(t, fileutil.WriteFile(profilePath, []byte(profile), paths.FilePerm600))

	report, err := community.ParseCoverProfile(profilePath)
	require.NoError(t, err)

	artifactPath, checksumPath, err := community.WriteVerifiedCoverageArtifact(dir, report)
	require.NoError(t, err)

	_, err = community.VerifyCoverageArtifact(artifactPath)
	require.NoError(t, err)

	// Corrupt checksum and verify tamper detection.
	corruptChecksum := strings.Repeat("0", 64) + "  package-coverage-rollup.json\n"
	require.NoError(t, fileutil.WriteFileAtomic(checksumPath, []byte(corruptChecksum), paths.FilePerm600))

	_, err = community.VerifyCoverageArtifact(artifactPath)
	require.ErrorIs(t, err, community.ErrCoverageArtifactTampered)
}

func TestCoverageRollup_WriteAndVerifyEdgeCases(t *testing.T) {
	t.Parallel()

	_, _, err := community.WriteVerifiedCoverageArtifact("", &community.CoverageRollupReport{})
	require.Error(t, err)

	_, _, err = community.WriteVerifiedCoverageArtifact("dir", nil)
	require.ErrorIs(t, err, community.ErrNilCoverageReport)

	dir := t.TempDir()
	report := &community.CoverageRollupReport{
		TotalStatements:   100,
		CoveredStatements: 90,
		CoveragePct:       90,
	}
	artPath, chkPath, err := community.WriteVerifiedCoverageArtifact(dir, report)
	require.NoError(t, err)
	require.NotEmpty(t, artPath)
	require.NotEmpty(t, chkPath)

	// Missing checksum sidecar error
	require.NoError(t, fileutil.Remove(chkPath))
	_, err = community.VerifyCoverageArtifact(artPath)
	require.Error(t, err)

	// Empty checksum sidecar error
	require.NoError(t, fileutil.WriteFile(chkPath, []byte(""), paths.FilePerm644))
	_, err = community.VerifyCoverageArtifact(artPath)
	require.ErrorIs(t, err, community.ErrCoverageArtifactTampered)
}
