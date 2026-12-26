package bootstrap

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/appledouble"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	yamlFileExt            = ".yaml"
	dotSlashPrefix         = "./"
	bootstrapReadmeRelPath = "pkg/bootstrap/README.md"
	readmeBuildTargetToken = "make bootstrap-archive"
	readmeCLISpecsToken    = ".zqk/cli/specs"
	parkSpecSubdir         = "object"
	parkSpecFilename       = "park_command.yaml"
	parkFlagDryRun         = "dry-run"
	parkFlagReason         = "reason"
	diagPrefixMissing      = "missing in bootstrap archive:"
	diagPrefixExtra        = "extra orphaned entry in bootstrap archive:"
	diagPrefixDrift        = "content drift in "
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readEmbeddedCLISpecContents(t *testing.T) map[string][]byte {
	t.Helper()
	specs := make(map[string][]byte)
	err := walkEmbeddedBootstrapTar(func(hdr *tar.Header, tr *tar.Reader) (bool, error) {
		if hdr.Typeflag != tar.TypeReg {
			return false, nil
		}
		name := strings.TrimPrefix(filepath.Clean(filepath.ToSlash(hdr.Name)), dotSlashPrefix)
		if appledouble.SkipPathInTreeWalk(name) {
			return false, nil
		}
		if !strings.HasPrefix(name, archivePrefixCLISpecs) || !strings.HasSuffix(name, yamlFileExt) {
			return false, nil
		}
		data, readErr := io.ReadAll(io.LimitReader(tr, maxFileSize))
		if readErr != nil {
			return false, readErr
		}
		specs[name] = data
		return false, nil
	})
	if err != nil {
		t.Fatalf("read embedded CLI specs from bootstrap archive: %v", err)
	}
	if len(specs) == 0 {
		t.Fatal("embedded bootstrap archive contains zero cli_specs/*.yaml entries; run make bootstrap-archive")
	}
	return specs
}

func readDiskCLISpecContents(cliSpecsRoot string) (map[string][]byte, error) {
	specs := make(map[string][]byte)
	walkErr := filepath.WalkDir(cliSpecsRoot, func(path string, d fs.DirEntry, entryErr error) error {
		if entryErr != nil {
			return entryErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), yamlFileExt) || appledouble.SkipPathInTreeWalk(path) {
			return nil
		}
		rel, relErr := filepath.Rel(cliSpecsRoot, path)
		if relErr != nil {
			return relErr
		}
		archivePath := archivePrefixCLISpecs + filepath.ToSlash(rel)
		if shouldExcludeCommunityCommandSpec(archivePath) {
			return nil
		}
		data, readErr := fileutil.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		specs[archivePath] = data
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	return specs, nil
}

// compareCLISpecMaps compares disk and archive CLI spec maps by path, exact bytes,
// and SHA-256 digest, returning sorted, actionable diagnostics for missing, extra
// orphaned, or drifted entries.
func compareCLISpecMaps(disk, archive map[string][]byte) []string {
	keySet := make(map[string]struct{}, len(disk)+len(archive))
	for k := range disk {
		keySet[k] = struct{}{}
	}
	for k := range archive {
		keySet[k] = struct{}{}
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var diagnostics []string
	for _, k := range keys {
		diskBytes, inDisk := disk[k]
		archiveBytes, inArchive := archive[k]
		switch {
		case inDisk && !inArchive:
			diagnostics = append(diagnostics, fmt.Sprintf("%s %s (disk sha256=%s); run %s", diagPrefixMissing, k, sha256Hex(diskBytes), readmeBuildTargetToken))
		case !inDisk && inArchive:
			diagnostics = append(diagnostics, fmt.Sprintf("%s %s (archive sha256=%s); run %s", diagPrefixExtra, k, sha256Hex(archiveBytes), readmeBuildTargetToken))
		case !bytes.Equal(diskBytes, archiveBytes):
			diagnostics = append(diagnostics, fmt.Sprintf("%s%s: disk sha256=%s != archive sha256=%s; run %s", diagPrefixDrift, k, sha256Hex(diskBytes), sha256Hex(archiveBytes), readmeBuildTargetToken))
		}
	}
	return diagnostics
}

// TestBootstrapCLISpecParity_StaticFloor_ArchiveMatchesDisk is the Static Floor proof:
// every non-denied tracked .zqk/cli/specs/**/*.yaml must match pkg/bootstrap/archive/bootstrap.tar.gz
// in path and SHA-256/bytes with zero missing, extra, or drifted entries, and pkg/bootstrap/README.md
// must document the rebuild parity contract.
func TestBootstrapCLISpecParity_StaticFloor_ArchiveMatchesDisk(t *testing.T) {
	t.Parallel()
	moduleRoot := mustModuleRoot(t)
	cliSpecsRoot := filepath.Join(moduleRoot, paths.CLICommandSpecsDir)

	diskSpecs, err := readDiskCLISpecContents(cliSpecsRoot)
	if err != nil {
		t.Fatalf("walk %s: %v", cliSpecsRoot, err)
	}
	if len(diskSpecs) == 0 {
		t.Fatalf("expected non-zero community CLI specs under %s", cliSpecsRoot)
	}

	archiveSpecs := readEmbeddedCLISpecContents(t)
	if diags := compareCLISpecMaps(diskSpecs, archiveSpecs); len(diags) > 0 {
		t.Fatalf("bootstrap CLI spec parity failed (%d issue(s)); run %s:\n%s", len(diags), readmeBuildTargetToken, strings.Join(diags, "\n"))
	}

	readmePath := filepath.Join(moduleRoot, filepath.FromSlash(bootstrapReadmeRelPath))
	readmeBytes, err := fileutil.ReadFile(readmePath)
	if err != nil {
		t.Fatalf("read %s: %v", readmePath, err)
	}
	readmeText := string(readmeBytes)
	if !strings.Contains(readmeText, readmeBuildTargetToken) {
		t.Errorf("%s must document %q rebuild command", bootstrapReadmeRelPath, readmeBuildTargetToken)
	}
	if !strings.Contains(readmeText, readmeCLISpecsToken) {
		t.Errorf("%s must document %q parity source directory", bootstrapReadmeRelPath, readmeCLISpecsToken)
	}
}

// TestBootstrapCLISpecParity_OperationalDynamic_ExtractedParkSpecHasFlags is the Operational
// Dynamic proof: ExtractTo materializes .zqk/cli/specs/object/park_command.yaml with
// both --dry-run (name: dry-run) and --reason (name: reason) flags matching disk.
func TestBootstrapCLISpecParity_OperationalDynamic_ExtractedParkSpecHasFlags(t *testing.T) {
	t.Parallel()
	projectRoot := t.TempDir()
	logger := logging.NewLogger(io.Discard, logging.InfoLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))
	if err := ExtractTo(projectRoot, logger, true); err != nil {
		t.Fatalf("ExtractTo temp project: %v", err)
	}

	extractedPath := filepath.Join(projectRoot, paths.CLICommandSpecsDir, parkSpecSubdir, parkSpecFilename)
	extractedBytes, err := fileutil.ReadFile(extractedPath)
	if err != nil {
		t.Fatalf("read extracted park command spec %s: %v", extractedPath, err)
	}

	var parsed struct {
		Flags []struct {
			Name string `yaml:"name"`
		} `yaml:"flags"`
	}
	if err := yaml.Unmarshal(extractedBytes, &parsed); err != nil {
		t.Fatalf("unmarshal extracted park command spec: %v", err)
	}

	flagNames := make([]string, 0, len(parsed.Flags))
	for _, fl := range parsed.Flags {
		flagNames = append(flagNames, fl.Name)
	}
	for _, wantFlag := range []string{parkFlagDryRun, parkFlagReason} {
		if !slices.Contains(flagNames, wantFlag) {
			t.Errorf("extracted %s missing flag %q; got flags %v", parkSpecFilename, wantFlag, flagNames)
		}
	}

	trackedPath := filepath.Join(mustModuleRoot(t), paths.CLICommandSpecsDir, parkSpecSubdir, parkSpecFilename)
	trackedBytes, err := fileutil.ReadFile(trackedPath)
	if err != nil {
		t.Fatalf("read tracked park command spec %s: %v", trackedPath, err)
	}
	if !bytes.Equal(extractedBytes, trackedBytes) {
		t.Fatalf("extracted %s differs from tracked %s; run %s", extractedPath, trackedPath, readmeBuildTargetToken)
	}
}

// TestBootstrapCLISpecParity_NegativeBoundary_DetectsDriftMissingAndExtra is the Negative
// Adversarial Boundary proof: compareCLISpecMaps catches mutated content, missing archive
// entries, and extra orphaned archive entries with deterministic, actionable diagnostics.
func TestBootstrapCLISpecParity_NegativeBoundary_DetectsDriftMissingAndExtra(t *testing.T) {
	t.Parallel()
	const (
		promoteKey = archivePrefixCLISpecs + "object/promote_command.yaml"
		parkKey    = archivePrefixCLISpecs + "object/park_command.yaml"
		demoteKey  = archivePrefixCLISpecs + "object/demote_command.yaml"
		orphanKey  = archivePrefixCLISpecs + "object/orphaned_command.yaml"
	)

	disk := map[string][]byte{
		promoteKey: []byte("name: promote\n"),
		parkKey:    []byte("name: park\nflags: [dry-run, reason]\n"),
		demoteKey:  []byte("name: demote\n"),
	}
	archive := map[string][]byte{
		promoteKey: []byte("name: promote\n"),
		parkKey:    []byte("name: park\nflags: []\n"),
		orphanKey:  []byte("name: orphaned\n"),
	}

	if cleanDiags := compareCLISpecMaps(disk, disk); len(cleanDiags) != 0 {
		t.Fatalf("expected zero diagnostics for identical maps, got %v", cleanDiags)
	}

	diags := compareCLISpecMaps(disk, archive)
	diagsRepeat := compareCLISpecMaps(disk, archive)
	if !slices.Equal(diags, diagsRepeat) {
		t.Fatalf("compareCLISpecMaps is non-deterministic: %v != %v", diags, diagsRepeat)
	}
	if len(diags) != 3 {
		t.Fatalf("expected 3 drift diagnostics (missing, extra, drift), got %d: %v", len(diags), diags)
	}

	expectedChecks := []struct {
		diag   string
		prefix string
		key    string
	}{
		{diag: diags[0], prefix: diagPrefixMissing, key: demoteKey},
		{diag: diags[1], prefix: diagPrefixExtra, key: orphanKey},
		{diag: diags[2], prefix: diagPrefixDrift, key: parkKey},
	}
	for _, chk := range expectedChecks {
		if !strings.HasPrefix(chk.diag, chk.prefix) {
			t.Errorf("diagnostic %q missing expected prefix %q", chk.diag, chk.prefix)
		}
		if !strings.Contains(chk.diag, chk.key) {
			t.Errorf("diagnostic %q missing spec key %q", chk.diag, chk.key)
		}
		if !strings.Contains(chk.diag, readmeBuildTargetToken) {
			t.Errorf("diagnostic %q missing actionable remediation %q", chk.diag, readmeBuildTargetToken)
		}
	}
}
