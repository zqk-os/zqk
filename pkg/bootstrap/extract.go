package bootstrap

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vds"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	embeddedBootstrapArchivePath                   = "archive/bootstrap.tar.gz"
	archivePrefixCLISpecs                          = "cli_specs/"
	archivePrefixScripts                           = "scripts/"
	archivePrefixCleanupConfig                     = "cleanup_config/"
	scriptsSubdir                                  = "scripts"
	bootstrapDirPerm             fileutil.FileMode = paths.DirPerm755
	bootstrapFilePerm            fileutil.FileMode = paths.FilePerm600
	// maxFileSize limits extracted file size to avoid decompression-bomb DoS (gosec G110)
	maxFileSize = 50 << 20 // 50 MiB per file
	// maxDecompressedBootstrapBytes caps the cumulative decompressed archive stream.
	maxDecompressedBootstrapBytes = 512 << 20
)

var (
	internalSubdir      = paths.ProcessInternalDir
	cleanupConfigSubdir = paths.ProjectDataDir + "/cleanup"
)

// ExtractTo extracts the kernel's embedded bootstrap archive into the project
// and seeds the default community VDS profile pack under docs/quality/.
// Composition roots with their own archive call ExtractGzipTar.
// projectRoot is the repo root. Archive entries are mapped as follows:
//   - entries under "cli_specs/" -> projectRoot/.zqk/cli/specs/
//   - entries under "scripts/" -> projectRoot/scripts/ (e.g. scheduler_jobs maintenance templates)
//   - entries under "cleanup_config/" -> projectRoot/.zqk/cleanup/ (cleanup config for SCH-cleanup job)
//   - all other entries -> projectRoot/.zqk/specs/
//
// Preserves directory structure. When force is true, overwrites existing files.
// REQ-9010: Init command extracts bootstrap archive; preserve structure; respect --force; clear errors.
func ExtractTo(projectRoot string, logger logging.Logger, force bool) error {
	data, err := archiveFS.ReadFile(embeddedBootstrapArchivePath)
	if err != nil {
		return errfmt.Newf("failed to read embedded bootstrap archive").Wrap(err)
	}
	if err := ExtractGzipTar(data, projectRoot, logger, force); err != nil {
		return err
	}
	if _, err := vds.InitDefaultProfilePack(projectRoot, force); err != nil {
		return errfmt.Newf("failed to seed default VDS profiles").Wrap(err)
	}
	return nil
}

// ExtractGzipTar unpacks a gzip-compressed tar bootstrap archive into projectRoot.
// The kernel binary passes its embedded archive through ExtractTo. A composition
// root passes its own archive bytes and keeps this unpacker.
func ExtractGzipTar(data []byte, projectRoot string, logger logging.Logger, force bool) error {
	if len(data) == 0 {
		return errfmt.Errorf("bootstrap archive is empty")
	}

	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return errfmt.Newf("failed to open gzip stream").Wrap(err)
	}
	defer zr.Close()

	internalDir, cliSpecsDir := bootstrapSpecDirs(projectRoot)
	scriptsDir := filepath.Join(projectRoot, scriptsSubdir)
	cleanupConfigDir := filepath.Join(projectRoot, cleanupConfigSubdir)

	tr := tar.NewReader(newCappedDecompressionReader(zr, maxDecompressedBootstrapBytes))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errfmt.Newf("failed to read archive").Wrap(err)
		}

		if strings.Contains(hdr.Name, "..") {
			return errfmt.Errorf("archive entry contains invalid path traversal '..': %s", hdr.Name)
		}

		name := filepath.Clean(hdr.Name)
		// Skip macOS AppleDouble / resource-fork sidecar files (._*) that may be bundled if the
		// archive was built from a tree that contained them; they are not valid YAML/spec payloads.
		if appledouble.SkipPathInTreeWalk(name) {
			if hdr.Typeflag == tar.TypeReg && hdr.Size > 0 {
				if _, err := io.CopyN(io.Discard, tr, hdr.Size); err != nil {
					return errfmt.Errorf("failed to skip archive entry %s: %w", hdr.Name, err)
				}
			}
			continue
		}
		if after, ok := strings.CutPrefix(name, "./"); ok {
			name = after
		} else if after, ok := strings.CutPrefix(name, ".\\"); ok {
			name = after
		}
		// Community edition: omit CAP/MMORCH/orchestrate/TPM + operator-only paths
		// (seed impermeability — not limited to cli_specs; scheduler job templates and
		// default skills can also leak pack ontology into stranger init).
		if zqkenv.IsCommunityEdition && shouldExcludeCommunityCommandSpec(name) {
			if hdr.Typeflag == tar.TypeReg && hdr.Size > 0 {
				if _, err := io.CopyN(io.Discard, tr, hdr.Size); err != nil {
					return errfmt.Errorf("failed to skip community-denied archive entry %s: %w", hdr.Name, err)
				}
			}
			continue
		}

		targetPath, err := resolveArchiveTargetPath(name, hdr.Name, internalDir, cliSpecsDir, scriptsDir, cleanupConfigDir)
		if err != nil {
			return err
		}

		if err := extractArchiveEntry(tr, hdr, targetPath, force, logger); err != nil {
			return err
		}
	}

	if logger != nil {
		logging.Fluent(logger).Info("Bootstrap archive extracted successfully").
			ProjectRoot(projectRoot).
			Log()
	}
	return nil
}

func resolveArchiveTargetPath(name, origName, internalDir, cliSpecsDir, scriptsDir, cleanupConfigDir string) (string, error) {
	var targetPath string
	switch {
	case strings.HasPrefix(name, archivePrefixCLISpecs):
		if rest, ok := strings.CutPrefix(name, archivePrefixCLISpecs); ok {
			targetPath = filepath.Join(cliSpecsDir, rest)
		} else {
			targetPath = filepath.Join(internalDir, name)
		}
	case strings.HasPrefix(name, archivePrefixScripts):
		if rest, ok := strings.CutPrefix(name, archivePrefixScripts); ok {
			targetPath = filepath.Join(scriptsDir, rest)
		} else {
			targetPath = filepath.Join(internalDir, name)
		}
	case strings.HasPrefix(name, archivePrefixCleanupConfig):
		if rest, ok := strings.CutPrefix(name, archivePrefixCleanupConfig); ok {
			targetPath = filepath.Join(cleanupConfigDir, rest)
		} else {
			targetPath = filepath.Join(internalDir, name)
		}
	default:
		targetPath = filepath.Join(internalDir, name)
	}

	if !withinBase(internalDir, targetPath) && !withinBase(cliSpecsDir, targetPath) && !withinBase(scriptsDir, targetPath) && !withinBase(cleanupConfigDir, targetPath) {
		return "", errfmt.Errorf("archive entry path escapes target: %s", origName)
	}
	return targetPath, nil
}

func extractArchiveEntry(tr *tar.Reader, hdr *tar.Header, targetPath string, force bool, logger logging.Logger) error {
	baseDir := filepath.Dir(targetPath)
	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := fileutil.MkdirAll(targetPath, bootstrapDirPerm); err != nil {
			return errfmt.Errorf("failed to create directory %s: %w", hdr.Name, err)
		}
	case tar.TypeReg:
		if err := fileutil.MkdirAll(baseDir, bootstrapDirPerm); err != nil {
			return errfmt.Errorf("failed to create directory for %s: %w", hdr.Name, err)
		}
		if _, err := fileutil.Stat(targetPath); err == nil && !force {
			return nil
		}
		size := hdr.Size
		if size < 0 || size > maxFileSize {
			return errfmt.Errorf("archive entry %s has invalid or oversized length %d", hdr.Name, size)
		}
		flags := fileutil.O_WRONLY | fileutil.O_CREATE | fileutil.O_TRUNC
		f, err := fileutil.OpenFile(targetPath, flags, bootstrapFilePerm) //nolint:gosec // Bootstrap files - 0600 acceptable
		if err != nil {
			return errfmt.Errorf("failed to create file %s: %w", hdr.Name, err)
		}
		if _, err := io.CopyN(f, tr, size); err != nil {
			if closeErr := f.Close(); closeErr != nil {
				return errfmt.Errorf("failed to write %s: %w (close error: %v)", hdr.Name, err, closeErr)
			}
			return errfmt.Errorf("failed to write %s: %w", hdr.Name, err)
		}
		if err := f.Close(); err != nil {
			return errfmt.Errorf("failed to close %s: %w", hdr.Name, err)
		}
		if logger != nil {
			logging.Fluent(logger).Debug("Extracted bootstrap file").
				File(hdr.Name).
				Path(targetPath).
				Log()
		}
	}
	return nil
}

func bootstrapSpecDirs(projectRoot string) (internalDir, cliSpecsDir string) {
	return filepath.Join(projectRoot, internalSubdir), filepath.Join(projectRoot, paths.CLICommandSpecsDir)
}

func withinBase(base, path string) bool {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absPath)
	if err != nil {
		return false
	}
	return rel == "." || !strings.HasPrefix(rel, "..")
}
