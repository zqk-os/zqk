package community_test

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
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

type ciWorkflowDoc struct {
	Jobs map[string]ciWorkflowJob `yaml:"jobs"`
}

type ciWorkflowJob struct {
	Steps []ciWorkflowStep `yaml:"steps"`
}

type ciWorkflowStep struct {
	ID              string            `yaml:"id"`
	Name            string            `yaml:"name"`
	If              string            `yaml:"if"`
	Uses            string            `yaml:"uses"`
	Run             string            `yaml:"run"`
	ContinueOnError bool              `yaml:"continue-on-error"`
	With            map[string]string `yaml:"with"`
}

func findCIStepByID(steps []ciWorkflowStep, id string) (ciWorkflowStep, bool) {
	for _, s := range steps {
		if s.ID == id {
			return s, true
		}
	}
	return ciWorkflowStep{}, false
}

func findCIStepByName(steps []ciWorkflowStep, name string) (ciWorkflowStep, bool) {
	for _, s := range steps {
		if s.Name == name {
			return s, true
		}
	}
	return ciWorkflowStep{}, false
}

// TestCICoverageBaseline_FailClosedNineShardRollup verifies that
// impact-skipped unit-test shards restore cached main baseline coverage profiles (or fail closed
// by running full shard tests on cold cache) so Consolidate Matrix Coverage & Rollup always
// evaluates all 9 shards against the 85% repo-wide statement coverage floor.
func TestCICoverageBaseline_FailClosedNineShardRollup(t *testing.T) {
	t.Parallel()

	repoRoot := findRepoRoot(t)
	ciStr := readRepoFile(t, repoRoot, ".github", "workflows", "ci.yml")

	var doc ciWorkflowDoc
	require.NoError(t, yaml.Unmarshal([]byte(ciStr), &doc), ".github/workflows/ci.yml must be valid YAML")

	unitJob, ok := doc.Jobs["unit-tests"]
	require.True(t, ok, "unit-tests job must exist in .github/workflows/ci.yml")

	pinnedRestoreRE := regexp.MustCompile(`^actions/cache/restore@v[0-9]\.[0-9]\.[0-9]$`)
	pinnedSaveRE := regexp.MustCompile(`^actions/cache/save@v[0-9]\.[0-9]\.[0-9]$`)

	// 1. Impact-skipped shards attempt to restore main baseline coverage profile via pinned action.
	baselineCov, ok := findCIStepByID(unitJob.Steps, "baseline-cov")
	require.True(t, ok, "unit-tests must define baseline-cov restore step")
	assert.Regexp(t, pinnedRestoreRE, baselineCov.Uses, "baseline-cov must use SHA-pinned actions/cache/restore")
	assert.Contains(t, baselineCov.If, "steps.impact.outputs.impacted != 'true'")
	assert.Equal(t, "coverage-${{ matrix.suite }}.out", baselineCov.With["path"])
	assert.Equal(t, "ci-unit-cov-v1-${{ matrix.suite }}-${{ github.event.pull_request.base.sha }}", baselineCov.With["key"])
	assert.Contains(t, baselineCov.With["restore-keys"], "ci-unit-cov-v1-${{ matrix.suite }}-")

	// 2. Availability probe verifies file on disk (handles both exact hit and restore-keys match).
	covReady, ok := findCIStepByID(unitJob.Steps, "cov-ready")
	require.True(t, ok, "unit-tests must define cov-ready availability check step")
	assert.Contains(t, covReady.If, "steps.impact.outputs.impacted != 'true'")
	assert.Contains(t, covReady.Run, "have_baseline=true")
	assert.Contains(t, covReady.Run, "have_baseline=false")

	// 3. Impact skip summary only runs when baseline coverage is actually available.
	skipStep, ok := findCIStepByName(unitJob.Steps, "Skip (suite not impacted by import graph)")
	require.True(t, ok, "unit-tests must retain impact skip summary step")
	assert.Contains(t, skipStep.If, "steps.impact.outputs.impacted != 'true'")
	assert.Contains(t, skipStep.If, "steps.cov-ready.outputs.have_baseline == 'true'")

	// 4. Cold-cache fail-closed: Run Partitioned Unit Tests runs whenever impacted OR baseline missing.
	suiteRun, ok := findCIStepByID(unitJob.Steps, "suite-run")
	require.True(t, ok, "unit-tests must define suite-run step")
	assert.Contains(t, suiteRun.If, "steps.impact.outputs.impacted == 'true'")
	assert.Contains(t, suiteRun.If, "steps.cov-ready.outputs.have_baseline != 'true'")

	// 5. Push to main seeds baseline shard coverage cache via SHA-pinned actions/cache/save.
	saveStep, ok := findCIStepByName(unitJob.Steps, "Save baseline shard coverage")
	require.True(t, ok, "unit-tests must define Save baseline shard coverage step")
	assert.Regexp(t, pinnedSaveRE, saveStep.Uses, "save step must use SHA-pinned actions/cache/save")
	assert.True(t, saveStep.ContinueOnError, "save step should continue-on-error if key already exists")
	assert.Contains(t, saveStep.If, "github.event_name == 'push'")
	assert.Contains(t, saveStep.If, "steps.suite-run.outcome == 'success'")
	assert.Equal(t, "coverage-${{ matrix.suite }}.out", saveStep.With["path"])
	assert.Equal(t, "ci-unit-cov-v1-${{ matrix.suite }}-${{ github.sha }}", saveStep.With["key"])

	// 6. Artifact upload covers both executed shards and restored baseline shards.
	uploadStep, ok := findCIStepByName(unitJob.Steps, "Upload Shard Coverage Artifact")
	require.True(t, ok, "unit-tests must define Upload Shard Coverage Artifact step")
	assert.Contains(t, uploadStep.If, "steps.cov-ready.outputs.have_baseline == 'true'")
	assert.Contains(t, uploadStep.If, "steps.suite-run.outcome")

	// 7. Consolidate coverage preserves the 85% fail-below-threshold floor unchanged.
	rollupJob, ok := doc.Jobs["consolidate-coverage"]
	require.True(t, ok, "consolidate-coverage job must exist in .github/workflows/ci.yml")
	mergeStep, ok := findCIStepByName(rollupJob.Steps, "Merge Shard Profiles & Generate Verified Package Rollup")
	require.True(t, ok, "consolidate-coverage must retain Merge Shard Profiles step")
	assert.True(t, strings.Contains(mergeStep.Run, "-threshold 85"), "coverage threshold must remain 85")
	assert.True(t, strings.Contains(mergeStep.Run, "-fail-below-threshold"), "fail-below-threshold must remain enabled")
}
