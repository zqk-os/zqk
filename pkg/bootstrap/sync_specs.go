package bootstrap

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// SyncSpecsOptions configures built-in spec synchronization from the embedded bootstrap archive.
type SyncSpecsOptions struct {
	// DryRun reports outdated or missing spec files without modifying disk.
	DryRun bool
}

// SyncSpecsResult summarizes the outcome of synchronizing built-in specs into a project.
type SyncSpecsResult struct {
	DryRun   bool     `json:"dry_run" yaml:"dry_run"`
	Updated  []string `json:"updated" yaml:"updated"`
	Outdated []string `json:"outdated" yaml:"outdated"`
	UpToDate []string `json:"up_to_date" yaml:"up_to_date"`
	// UpdatedCount, OutdatedCount, and UpToDateCount mirror the list lengths so
	// JSON consumers can see file counts when a list is null.
	UpdatedCount  int `json:"updated_count" yaml:"updated_count"`
	OutdatedCount int `json:"outdated_count" yaml:"outdated_count"`
	UpToDateCount int `json:"up_to_date_count" yaml:"up_to_date_count"`
	// WouldUpdateCount is the number of built-in spec files that apply writes,
	// or that a dry run reports as outdated or missing.
	WouldUpdateCount int `json:"would_update_count" yaml:"would_update_count"`
}

// SyncBuiltinSpecs refreshes project-local built-in specs (.zqk/specs/** and .zqk/cli/specs/**)
// from the bootstrap archive embedded in the running binary.
//
// Files are compared using LF-normalized bytes so CRLF/LF differences do not cause spurious rewrites.
// Non-spec archive trees (scripts/, cleanup_config/) are intentionally untouched.
func SyncBuiltinSpecs(projectRoot string, opts SyncSpecsOptions) (*SyncSpecsResult, error) {
	data, err := archiveFS.ReadFile(embeddedBootstrapArchivePath)
	if err != nil {
		return nil, errfmt.Newf("failed to read embedded bootstrap archive").Wrap(err)
	}
	return SyncBuiltinSpecsFromGzipTar(data, projectRoot, opts)
}

// SyncBuiltinSpecsFromGzipTar refreshes project-local built-in specs from an explicit gzip-tar archive.
func SyncBuiltinSpecsFromGzipTar(data []byte, projectRoot string, opts SyncSpecsOptions) (*SyncSpecsResult, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil, errfmt.Errorf("project root is required")
	}
	if len(data) == 0 {
		return nil, errfmt.Errorf("bootstrap archive is empty")
	}

	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, errfmt.Newf("failed to open gzip stream").Wrap(err)
	}
	defer zr.Close()

	internalDir, cliSpecsDir := bootstrapSpecDirs(projectRoot)

	result := &SyncSpecsResult{DryRun: opts.DryRun}
	tr := tar.NewReader(newCappedDecompressionReader(zr, maxDecompressedBootstrapBytes))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errfmt.Newf("failed to read bootstrap archive").Wrap(err)
		}
		if strings.Contains(hdr.Name, "..") {
			return nil, errfmt.Errorf("archive entry contains invalid path traversal '..': %s", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}

		name := normalizeArchiveEntryName(hdr.Name)
		if name == emptyValue || name == "." {
			continue
		}
		if appledouble.SkipPathInTreeWalk(name) {
			continue
		}
		if zqkenv.IsCommunityEdition && shouldExcludeCommunityCommandSpec(name) {
			continue
		}
		// Only synchronize built-in specs (.zqk/specs/** and .zqk/cli/specs/**).
		if strings.HasPrefix(name, archivePrefixScripts) || strings.HasPrefix(name, archivePrefixCleanupConfig) {
			continue
		}

		targetPath, err := resolveSpecSyncTargetPath(name, hdr.Name, internalDir, cliSpecsDir)
		if err != nil {
			return nil, err
		}
		if hdr.Size < 0 || hdr.Size > maxFileSize {
			return nil, errfmt.Errorf("archive entry %s has invalid or oversized length %d", hdr.Name, hdr.Size)
		}

		embeddedBytes, err := io.ReadAll(io.LimitReader(tr, maxFileSize))
		if err != nil {
			return nil, errfmt.Errorf("failed to read archive entry %s: %w", hdr.Name, err)
		}

		relPath, err := filepath.Rel(projectRoot, targetPath)
		if err != nil {
			relPath = targetPath
		}
		relSlash := filepath.ToSlash(relPath)

		localBytes, readErr := fileutil.ReadFile(targetPath)
		if readErr == nil && bytesEqualLFNormalized(localBytes, embeddedBytes) {
			result.UpToDate = append(result.UpToDate, relSlash)
			continue
		}
		if readErr != nil && !fileutil.IsNotExist(readErr) {
			return nil, errfmt.Errorf("failed to read existing spec %s: %w", relSlash, readErr)
		}

		if opts.DryRun {
			result.Outdated = append(result.Outdated, relSlash)
			continue
		}

		if err := fileutil.EnsureDir(filepath.Dir(targetPath)); err != nil {
			return nil, errfmt.Errorf("failed to create directory for %s: %w", relSlash, err)
		}
		if err := fileutil.WriteFile(targetPath, embeddedBytes, bootstrapFilePerm); err != nil {
			return nil, errfmt.Errorf("failed to write spec %s: %w", relSlash, err)
		}
		result.Updated = append(result.Updated, relSlash)
	}

	sort.Strings(result.Updated)
	sort.Strings(result.Outdated)
	sort.Strings(result.UpToDate)
	result.UpdatedCount = len(result.Updated)
	result.OutdatedCount = len(result.Outdated)
	result.UpToDateCount = len(result.UpToDate)
	result.WouldUpdateCount = result.UpdatedCount + result.OutdatedCount
	return result, nil
}

func normalizeArchiveEntryName(raw string) string {
	cleaned := filepath.ToSlash(filepath.Clean(raw))
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.TrimPrefix(cleaned, ".\\")
	return cleaned
}

func resolveSpecSyncTargetPath(name, origName, internalDir, cliSpecsDir string) (string, error) {
	var targetPath string
	if rest, ok := strings.CutPrefix(name, archivePrefixCLISpecs); ok {
		targetPath = filepath.Join(cliSpecsDir, filepath.FromSlash(rest))
	} else {
		targetPath = filepath.Join(internalDir, filepath.FromSlash(name))
	}
	if !withinBase(internalDir, targetPath) && !withinBase(cliSpecsDir, targetPath) {
		return emptyValue, errfmt.Errorf("archive entry path escapes target: %s", origName)
	}
	return targetPath, nil
}

func bytesEqualLFNormalized(a, b []byte) bool {
	normA := bytes.ReplaceAll(a, []byte("\r\n"), []byte("\n"))
	normB := bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return bytes.Equal(normA, normB)
}

// FormatSyncSpecsTextResult formats human-readable CLI output for SyncBuiltinSpecs
// and returns a non-nil error when dryRun detects outdated spec files.
func FormatSyncSpecsTextResult(res *SyncSpecsResult, dryRun bool, refreshInvocation string) (string, error) {
	var b strings.Builder
	if dryRun {
		if len(res.Outdated) == 0 {
			fmt.Fprintf(&b, "All %d built-in spec file(s) are up to date.\n", len(res.UpToDate))
			return b.String(), nil
		}
		fmt.Fprintf(&b, "Outdated or missing built-in spec files (%d):\n", len(res.Outdated))
		for _, p := range res.Outdated {
			fmt.Fprintf(&b, "  - %s\n", p)
		}
		fmt.Fprintf(&b, "Run '%s' to refresh built-in specs from this binary.\n", refreshInvocation)
		return b.String(), errfmt.Errorf("%d built-in spec file(s) out of date", len(res.Outdated))
	}

	if len(res.Updated) == 0 {
		fmt.Fprintf(&b, "All %d built-in spec file(s) are up to date.\n", len(res.UpToDate))
		return b.String(), nil
	}
	fmt.Fprintf(&b, "Synced %d built-in spec file(s) (%d already up to date):\n", len(res.Updated), len(res.UpToDate))
	for _, p := range res.Updated {
		fmt.Fprintf(&b, "  - %s\n", p)
	}
	return b.String(), nil
}
