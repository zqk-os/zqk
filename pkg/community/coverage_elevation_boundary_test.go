package community

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type testStoreCtx = pkgctx.StorageContext

type errListStorage struct {
	storage.ObjectStorageProvider
	listFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, filter storage.ListFilter) (*storage.QueryResult, error)
}

func (s *errListStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, _ *testStoreCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	return s.listFn(ctx, secCtx, filter)
}

// TestCoverageElevation_CAPGovernorFilesystemAndDefaults exercises CAPGovernor
// fallback defaults, AllowedTools sanitization, SetOperatorEngaged without an
// existing gate file, and cross-OS EISDIR/ENOTDIR failure boundaries.
func TestCoverageElevation_CAPGovernorFilesystemAndDefaults(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	gov, err := NewCAPGovernor(CAPGovernorOptions{ProjectRoot: dir, AgentID: "seat-a"})
	require.NoError(t, err)
	gov.vendor = "" // exercise empty-vendor fallback inside StartGate

	started, err := gov.StartGate(CAPGateStartOptions{
		AllowedTools: []string{"  ", "zqk", " go_test "},
	})
	require.NoError(t, err)
	assert.Equal(t, DefaultCAPGateVendor, started.Vendor)
	assert.Equal(t, "seat-a", started.AgentID)
	assert.Equal(t, DefaultCAPGateActor, started.StartedBy)
	assert.Equal(t, []string{"zqk", "go_test"}, started.AllowedTools)

	stopped, err := gov.StopGate(CAPGateStopOptions{})
	require.NoError(t, err)
	assert.Equal(t, DefaultCAPGateActor, stopped.StoppedBy)

	// SetOperatorEngaged when cap_gate.json does not yet exist.
	freshDir := t.TempDir()
	freshGov, err := NewCAPGovernor(CAPGovernorOptions{ProjectRoot: freshDir, AgentID: "seat-b", Vendor: "custom"})
	require.NoError(t, err)
	engaged, err := freshGov.SetOperatorEngaged(true, "alice", "manual check")
	require.NoError(t, err)
	assert.True(t, engaged.OperatorEngaged)
	assert.Equal(t, "custom", engaged.Vendor)
	assert.Equal(t, "alice", engaged.StoppedBy)

	// Corrupt cap_gate.json fails StopGate and SetOperatorEngaged.
	require.NoError(t, fileutil.WriteFile(freshGov.GateStatePath(), []byte("{broken"), paths.FilePerm644))
	_, err = freshGov.StopGate(CAPGateStopOptions{})
	require.Error(t, err)
	_, err = freshGov.SetOperatorEngaged(false, "", "")
	require.Error(t, err)
}

// TestCoverageElevation_CAPGovernorIOErrors exercises cross-OS directory/file
// collision errors on LoadGateState, writeGateState, StartGate, StopGate,
// SetOperatorEngaged, Activate, and Deactivate.
func TestCoverageElevation_CAPGovernorIOErrors(t *testing.T) {
	t.Parallel()

	// 1. State path blocked by a regular file -> MkdirAll errors on StartGate/Activate/SetOperatorEngaged.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(blockedRoot, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir, capStateDirName), []byte("file"), paths.FilePerm644))
	blockedGov, err := NewCAPGovernor(CAPGovernorOptions{ProjectRoot: blockedRoot})
	require.NoError(t, err)
	_, err = blockedGov.StartGate(CAPGateStartOptions{})
	require.Error(t, err)
	require.Error(t, blockedGov.Activate())
	_, err = blockedGov.SetOperatorEngaged(true, "op", "reason")
	require.Error(t, err)
	_, err = blockedGov.StopGate(CAPGateStopOptions{})
	require.Error(t, err)

	// 2. cap_gate.json is a directory -> LoadGateState read error and writeGateState write error.
	dirGateRoot := t.TempDir()
	dirGateGov, err := NewCAPGovernor(CAPGovernorOptions{ProjectRoot: dirGateRoot})
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(dirGateGov.GateStatePath(), paths.DirPerm755))
	_, _, err = dirGateGov.LoadGateState()
	require.Error(t, err)
	require.Error(t, dirGateGov.writeGateState(CAPGateState{Enabled: true}))

	// 3. cap_loop_active is a non-empty directory -> StartGate Activate fail, Deactivate fail, StopGate Deactivate fail.
	dirMarkerRoot := t.TempDir()
	dirMarkerGov, err := NewCAPGovernor(CAPGovernorOptions{ProjectRoot: dirMarkerRoot})
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(dirMarkerGov.MarkerPath(), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dirMarkerGov.MarkerPath(), "child"), []byte("x"), paths.FilePerm644))
	_, err = dirMarkerGov.StartGate(CAPGateStartOptions{})
	require.Error(t, err)
	require.Error(t, dirMarkerGov.Deactivate())
	_, err = dirMarkerGov.StopGate(CAPGateStopOptions{})
	require.Error(t, err)
}

// TestCoverageElevation_CAPGovernorInspectBranches exercises Inspect storage
// error/blank-ID filtering, active-plan fallback, auto-heal failure, and
// countOpenBacklogItems nil/error/status paths.
func TestCoverageElevation_CAPGovernorInspectBranches(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	assert.Equal(t, 0, countOpenBacklogItems(ctx, sec, nil))

	errStore := &errListStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (*storage.QueryResult, error) {
			return nil, errors.New("storage unavailable")
		},
	}
	assert.Equal(t, 0, countOpenBacklogItems(ctx, sec, errStore))

	// First status (in_progress) returns blank ID; second status (active) returns valid plan.
	// Marker path is blocked by a directory so auto-heal Activate fails deterministically.
	root := t.TempDir()
	gov, err := NewCAPGovernor(CAPGovernorOptions{ProjectRoot: root})
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(gov.MarkerPath(), paths.DirPerm755))

	mixedStore := &errListStorage{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Kind == objects.KindPriorityPlan {
				if filter.Filters[objects.FieldKeyStatus] == objects.ObjectStatusInProgress {
					return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "   "}}}, nil
				}
				return &storage.QueryResult{Objects: []map[string]any{{
					objects.FieldKeyID:    "PRI-ACTIVE-2",
					objects.FieldKeyTitle: "Active Plan",
				}}}, nil
			}
			return &storage.QueryResult{}, nil
		},
	}
	_, err = gov.Inspect(ctx, sec, mixedStore)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to auto-heal cap marker")

	// Fresh marker with nil storage stays active awaiting work allocation.
	cleanRoot := t.TempDir()
	cleanGov, err := NewCAPGovernor(CAPGovernorOptions{ProjectRoot: cleanRoot})
	require.NoError(t, err)
	require.NoError(t, cleanGov.Activate())
	st, err := cleanGov.Inspect(ctx, sec, nil)
	require.NoError(t, err)
	assert.True(t, st.ShouldContinue)
}

// TestCoverageElevation_CoverageRollupErrorPaths exercises malformed cover
// profile lines, root-level filenames, oversized scanner lines, directory
// collisions on write, and tampered/wrong-schema artifact verification.
func TestCoverageElevation_CoverageRollupErrorPaths(t *testing.T) {
	t.Parallel()

	// Directory passed to ParseCoverProfile triggers read error.
	dirPath := t.TempDir()
	_, err := ParseCoverProfile(dirPath)
	require.Error(t, err)

	// Malformed lines skipped, standalone file triggers pkgName == "." fallback.
	profile := strings.Join([]string{
		"mode: atomic",
		"short_line",
		"pkg/a.go:1.1,2.2 notanint 1",
		"pkg/a.go:1.1,2.2 0 1",
		"pkg/a.go:1.1,2.2 3 badcount",
		"standalone.go:1.1,2.2 4 4",
	}, "\n")
	report, err := ParseCoverProfileBytes([]byte(profile))
	require.NoError(t, err)
	require.Len(t, report.Packages, 1)
	assert.Equal(t, "standalone.go", report.Packages[0].Package)

	// Oversized line exceeds CoverProfileMaxBufferSize and returns scanner error.
	huge := []byte("mode: atomic\n" + strings.Repeat("a", CoverProfileMaxBufferSize+64) + ":1.1,2.2 1 1\n")
	_, err = ParseCoverProfileBytes(huge)
	require.Error(t, err)

	// WriteVerifiedCoverageArtifact errors: file-as-dir, artifact-as-dir, checksum-as-dir.
	fileAsDir := filepath.Join(dirPath, "not-a-dir")
	require.NoError(t, fileutil.WriteFile(fileAsDir, []byte("x"), paths.FilePerm644))
	_, _, err = WriteVerifiedCoverageArtifact(fileAsDir, report)
	require.Error(t, err)

	artDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(artDir, CoverageArtifactFilename), paths.DirPerm755))
	_, _, err = WriteVerifiedCoverageArtifact(artDir, report)
	require.Error(t, err)

	chkDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(chkDir, CoverageArtifactFilename+".sha256"), paths.DirPerm755))
	_, _, err = WriteVerifiedCoverageArtifact(chkDir, report)
	require.Error(t, err)
}

// TestCoverageElevation_CoverageRollupVerifyDecodeAndSchema exercises missing
// artifact, invalid JSON with matching checksum, and unexpected schema errors.
func TestCoverageElevation_CoverageRollupVerifyDecodeAndSchema(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	_, err := VerifyCoverageArtifact(filepath.Join(dir, "missing.json"))
	require.Error(t, err)

	writeWithChecksum := func(name string, body []byte) string {
		p := filepath.Join(dir, name)
		require.NoError(t, fileutil.WriteFile(p, body, paths.FilePerm644))
		sum := sha256.Sum256(body)
		chk := hex.EncodeToString(sum[:]) + "  " + name + "\n"
		require.NoError(t, fileutil.WriteFile(p+".sha256", []byte(chk), paths.FilePerm644))
		return p
	}

	badJSONPath := writeWithChecksum("bad.json", []byte("{invalid-json"))
	_, err = VerifyCoverageArtifact(badJSONPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decode artifact")

	badSchemaPath := writeWithChecksum("bad-schema.json", []byte(`{"schema":"wrong_v0"}`))
	_, err = VerifyCoverageArtifact(badSchemaPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected schema")
}

// TestCoverageElevation_DistributionValidationAndErrors exercises all boundary
// error paths in ParseChecksumManifest, GenerateHomebrewFormula,
// VerifyChecksumManifest, VerifyHomebrewFormula, and ValidateReleaseTag.
func TestCoverageElevation_DistributionValidationAndErrors(t *testing.T) {
	t.Parallel()

	// ParseChecksumManifest: comments, blank lines, <2 fields, invalid hash length.
	goodHash := strings.Repeat("a", 64)
	parsed, err := ParseChecksumManifest("# comment\n\nonlyonefield\n" + goodHash + "  dir/file.tar.gz\n")
	require.NoError(t, err)
	assert.Equal(t, goodHash, parsed["file.tar.gz"])

	_, err = ParseChecksumManifest("deadbeef  bad.tar.gz\n")
	require.Error(t, err)

	// GenerateHomebrewFormula: incomplete checksums map.
	_, err = GenerateHomebrewFormula("v1.0.0", map[string]string{})
	require.Error(t, err)

	// VerifyChecksumManifest: missing file, parse error, insufficient entries.
	emptyDir := t.TempDir()
	require.Error(t, VerifyChecksumManifest(emptyDir))

	badManifestDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(badManifestDir, "checksums.txt"), []byte("short  a.tar.gz\n"), paths.FilePerm644))
	require.Error(t, VerifyChecksumManifest(badManifestDir))

	fewDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(fewDir, "checksums.txt"), []byte(goodHash+"  a.tar.gz\n"), paths.FilePerm644))
	require.Error(t, VerifyChecksumManifest(fewDir))

	// VerifyHomebrewFormula: missing manifest, bad manifest, missing formula,
	// missing platform entry, and missing bin.install alias.
	tmp := t.TempDir()
	require.Error(t, VerifyHomebrewFormula(filepath.Join(tmp, "f.rb"), filepath.Join(tmp, "missing.txt")))

	badManPath := filepath.Join(tmp, "bad.txt")
	require.NoError(t, fileutil.WriteFile(badManPath, []byte("short  a.tar.gz\n"), paths.FilePerm644))
	require.Error(t, VerifyHomebrewFormula(filepath.Join(tmp, "f.rb"), badManPath))

	partialManPath := filepath.Join(tmp, "partial.txt")
	require.NoError(t, fileutil.WriteFile(partialManPath, []byte(goodHash+"  zqk-community_1.0.0_darwin_arm64.tar.gz\n"), paths.FilePerm644))
	require.Error(t, VerifyHomebrewFormula(filepath.Join(tmp, "missing.rb"), partialManPath))

	formulaNoAlias := filepath.Join(tmp, "no_alias.rb")
	require.NoError(t, fileutil.WriteFile(formulaNoAlias, []byte(goodHash+"\n"), paths.FilePerm644))
	require.Error(t, VerifyHomebrewFormula(formulaNoAlias, partialManPath))

	fullManLines := make([]string, 0, len(SupportedPlatforms))
	for _, p := range SupportedPlatforms {
		fullManLines = append(fullManLines, goodHash+"  "+FormatArchiveName("v1.0.0", p.OS, p.Arch))
	}
	fullManPath := filepath.Join(tmp, "full.txt")
	require.NoError(t, fileutil.WriteFile(fullManPath, []byte(strings.Join(fullManLines, "\n")+"\n"), paths.FilePerm644))
	err = VerifyHomebrewFormula(formulaNoAlias, fullManPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing binary alias")

	// ValidateReleaseTag: empty, missing v, invalid semver, valid semver.
	require.Error(t, ValidateReleaseTag(""))
	require.Error(t, ValidateReleaseTag("1.2.3"))
	require.Error(t, ValidateReleaseTag("v1.2"))
	require.NoError(t, ValidateReleaseTag("v1.2.3-rc.1+build.42"))
}

// TestCoverageElevation_ExportGateBoundaries exercises empty/missing/non-dir
// target resolution, walk error propagation, nested gitignored path matching,
// skipped directories, and extra prohibited patterns.
func TestCoverageElevation_ExportGateBoundaries(t *testing.T) {
	t.Parallel()

	// resolveExportGateDir: empty -> cwd, missing -> error, regular file -> error.
	resolvedCWD, err := resolveExportGateDir("")
	require.NoError(t, err)
	assert.NotEmpty(t, resolvedCWD)

	_, err = RunExportGate(filepath.Join(t.TempDir(), "does-not-exist"), nil)
	require.Error(t, err)

	tmp := t.TempDir()
	regularFile := filepath.Join(tmp, "file.txt")
	require.NoError(t, fileutil.WriteFile(regularFile, []byte("hi"), paths.FilePerm644))
	_, err = RunExportGate(regularFile, nil)
	require.Error(t, err)

	// auditExportGateEntry returns walkErr directly when non-nil.
	walkSentinel := errors.New("walk failed")
	err = auditExportGateEntry(tmp, tmp, nil, walkSentinel, nil, nil, &ExportGateResult{})
	require.ErrorIs(t, err, walkSentinel)

	// isExportPathIgnored matches nested children of an ignored directory.
	assert.True(t, isExportPathIgnored("ignored/sub/file.txt", map[string]bool{"ignored": true}))

	// Ignored single file + skipped vendor/node_modules + extra prohibited file.
	repo := t.TempDir()
	cmd := testkit.ManagedCommand(t, t.Context(), "git", "init", repo)
	require.NoError(t, cmd.Run())
	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, ".gitignore"), []byte("secret.key\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "secret.key"), []byte("ignored"), paths.FilePerm644))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(repo, "vendor"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "vendor", "bad.pem"), []byte("skip"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "custom_forbidden.txt"), []byte("flag"), paths.FilePerm644))

	res, err := RunExportGate(repo, []string{"custom_forbidden"})
	require.NoError(t, err)
	assert.False(t, res.Passed)
	require.Len(t, res.Violations, 1)
	assert.Equal(t, "custom_forbidden.txt", res.Violations[0].Path)
}
