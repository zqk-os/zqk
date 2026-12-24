package qa

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// AuditorMigrateStatusMigrated indicates the private key was copied, verified, and removed from project root.
	AuditorMigrateStatusMigrated = "migrated"
	// AuditorMigrateStatusAlreadyMigrated indicates the project-root key is absent and external key is already in place.
	AuditorMigrateStatusAlreadyMigrated = "already_migrated"
	// AuditorMigrateStatusDryRun indicates no files were modified because dry-run was requested.
	AuditorMigrateStatusDryRun = "dry_run"
	// AuditorMigrateStatusNotFound indicates neither source nor destination private key exists.
	AuditorMigrateStatusNotFound = "not_found"
)

// MigrateAuditorKeyOptions configures external migration of .zqk/keystore/auditor.priv.
type MigrateAuditorKeyOptions struct {
	ProjectRoot string
	// DestPath overrides the default destination (~/.config/zqk/auditor.priv).
	DestPath string
	DryRun   bool
}

// MigrateAuditorKeyResult describes the outcome of migrating auditor.priv outside the project root.
type MigrateAuditorKeyResult struct {
	Status           string `json:"status" yaml:"status"`
	SourcePath       string `json:"source_path" yaml:"source_path"`
	DestPath         string `json:"dest_path" yaml:"dest_path"`
	ProjectPubPath   string `json:"project_pub_path,omitempty" yaml:"project_pub_path,omitempty"`
	PublicKeyEnsured bool   `json:"public_key_ensured,omitempty" yaml:"public_key_ensured,omitempty"`
	SourceRemoved    bool   `json:"source_removed,omitempty" yaml:"source_removed,omitempty"`
	Verified         bool   `json:"verified,omitempty" yaml:"verified,omitempty"`
	Detail           string `json:"detail,omitempty" yaml:"detail,omitempty"`
}

// MigrateAuditorPrivKey safely moves <projectRoot>/.zqk/keystore/auditor.priv to an external
// path (default ~/.config/zqk/auditor.priv) with 0600 permissions using an atomic write and
// byte-for-byte verification before removing the project-root source file.
func MigrateAuditorPrivKey(opts MigrateAuditorKeyOptions) (MigrateAuditorKeyResult, error) {
	projectRoot := strings.TrimSpace(opts.ProjectRoot)
	if projectRoot == "" {
		return MigrateAuditorKeyResult{}, fmt.Errorf("project root is required")
	}

	srcPath := DefaultAuditorPrivKeyPath(projectRoot)
	projectPubPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.pub")

	destPath, err := resolveMigrationDestPath(opts.DestPath)
	if err != nil {
		return MigrateAuditorKeyResult{}, err
	}

	if err := ensureOutsideProjectRoot(projectRoot, destPath); err != nil {
		return MigrateAuditorKeyResult{}, err
	}

	res := MigrateAuditorKeyResult{
		SourcePath:     srcPath,
		DestPath:       destPath,
		ProjectPubPath: projectPubPath,
	}

	srcExists := fileutil.IsRegularFile(srcPath)
	destExists := fileutil.IsRegularFile(destPath)
	if !srcExists {
		return handleMissingSourceKey(opts, res, destExists)
	}

	srcBytes, err := readSourceAuditorKey(srcPath)
	if err != nil {
		return res, err
	}

	res, dryRunDone, err := stageDestinationKey(opts, res, srcBytes, destExists)
	if err != nil || dryRunDone {
		return res, err
	}

	// Verify destination contents and permissions BEFORE removing source.
	if err := verifyMigratedKey(destPath, srcBytes); err != nil {
		return res, err
	}
	res.Verified = true

	// Ensure .zqk/keystore/auditor.pub remains available in-project for signature verification.
	res.PublicKeyEnsured = ensureProjectAuditorPubKey(destPath, projectPubPath)

	if err := fileutil.Remove(srcPath); err != nil {
		return res, fmt.Errorf("remove project-root source key %s after verified copy to %s: %w", srcPath, destPath, err)
	}
	res.SourceRemoved = true
	res.Status = AuditorMigrateStatusMigrated
	res.Detail = fmt.Sprintf("migrated auditor.priv from %s to %s (0600, verified)", srcPath, destPath)
	return res, nil
}

func handleMissingSourceKey(opts MigrateAuditorKeyOptions, res MigrateAuditorKeyResult, destExists bool) (MigrateAuditorKeyResult, error) {
	if destExists {
		if !opts.DryRun {
			if chmodErr := enforceSecureKeyPerm(res.DestPath); chmodErr != nil {
				return res, chmodErr
			}
			res.PublicKeyEnsured = ensureProjectAuditorPubKey(res.DestPath, res.ProjectPubPath)
		}
		res.Status = AuditorMigrateStatusAlreadyMigrated
		res.Verified = true
		res.Detail = fmt.Sprintf("auditor.priv is already migrated to %s", res.DestPath)
		return res, nil
	}
	res.Status = AuditorMigrateStatusNotFound
	res.Detail = fmt.Sprintf("no auditor.priv found at %s or %s", res.SourcePath, res.DestPath)
	return res, nil
}

func readSourceAuditorKey(srcPath string) ([]byte, error) {
	srcBytes, err := fileutil.ReadFile(srcPath)
	if err != nil {
		return nil, fmt.Errorf("read source auditor private key %s: %w", srcPath, err)
	}
	if len(srcBytes) == 0 {
		return nil, fmt.Errorf("source auditor private key %s is empty", srcPath)
	}
	return srcBytes, nil
}

func stageDestinationKey(opts MigrateAuditorKeyOptions, res MigrateAuditorKeyResult, srcBytes []byte, destExists bool) (MigrateAuditorKeyResult, bool, error) {
	if destExists {
		destBytes, rerr := fileutil.ReadFile(res.DestPath)
		if rerr != nil {
			return res, false, fmt.Errorf("read existing destination key %s: %w", res.DestPath, rerr)
		}
		if !bytes.Equal(srcBytes, destBytes) {
			return res, false, fmt.Errorf("refusing to overwrite existing different key at %s", res.DestPath)
		}
		if opts.DryRun {
			res.Status = AuditorMigrateStatusDryRun
			res.Verified = true
			res.Detail = fmt.Sprintf("destination %s already matches source; would verify 0600 and remove %s", res.DestPath, res.SourcePath)
			return res, true, nil
		}
		if err := enforceSecureKeyPerm(res.DestPath); err != nil {
			return res, false, err
		}
		return res, false, nil
	}

	if opts.DryRun {
		res.Status = AuditorMigrateStatusDryRun
		res.Detail = fmt.Sprintf("would atomically copy %s to %s (0600), verify byte equality, and remove source", res.SourcePath, res.DestPath)
		return res, true, nil
	}
	if err := atomicWriteSecureKey(res.DestPath, srcBytes); err != nil {
		return res, false, err
	}
	return res, false, nil
}

func verifyMigratedKey(destPath string, srcBytes []byte) error {
	writtenBytes, err := fileutil.ReadFile(destPath)
	if err != nil {
		return fmt.Errorf("verify migrated key %s: %w", destPath, err)
	}
	if !bytes.Equal(srcBytes, writtenBytes) {
		return fmt.Errorf("verification failed: migrated key %s does not match source bytes", destPath)
	}
	return verifySecureKeyPerm(destPath)
}

func resolveMigrationDestPath(raw string) (string, error) {
	dest := strings.TrimSpace(raw)
	if dest == "" {
		return DefaultExternalAuditorPrivKeyPath()
	}
	if strings.HasPrefix(dest, "~/") {
		home, err := fileutil.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", fmt.Errorf("expand destination home directory: %w", err)
		}
		dest = filepath.Join(home, strings.TrimPrefix(dest, "~/"))
	}
	abs, err := filepath.Abs(dest)
	if err != nil {
		return "", fmt.Errorf("resolve destination path %q: %w", dest, err)
	}
	return filepath.Clean(abs), nil
}

func ensureOutsideProjectRoot(projectRoot, destPath string) error {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return fmt.Errorf("resolve project root %q: %w", projectRoot, err)
	}
	absDest, err := filepath.Abs(destPath)
	if err != nil {
		return fmt.Errorf("resolve destination %q: %w", destPath, err)
	}
	absRoot = resolveSymlinksBestEffort(absRoot)
	absDest = resolveSymlinksBestEffort(absDest)
	rel, err := filepath.Rel(absRoot, absDest)
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return fmt.Errorf("destination %s must be outside project root %s", destPath, projectRoot)
	}
	return nil
}

func resolveSymlinksBestEffort(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, tail...)
			return filepath.Join(parts...)
		}
	}
}

func atomicWriteSecureKey(destPath string, data []byte) error {
	destDir := filepath.Dir(destPath)
	if err := fileutil.MkdirAll(destDir, paths.DirPerm700); err != nil {
		return fmt.Errorf("create destination directory %s: %w", destDir, err)
	}
	tmp, err := fileutil.CreateTemp(destDir, ".auditor.priv.tmp-*")
	if err != nil {
		return fmt.Errorf("create temp key file in %s: %w", destDir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			removeTempKeyBestEffort(tmpPath)
		}
	}()

	if err := tmp.Chmod(paths.FilePerm600); err != nil {
		closeTempKeyBestEffort(tmp)
		return fmt.Errorf("set 0600 permissions on temp key file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		closeTempKeyBestEffort(tmp)
		return fmt.Errorf("write temp key file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		closeTempKeyBestEffort(tmp)
		return fmt.Errorf("sync temp key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp key file: %w", err)
	}
	if err := fileutil.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("atomically move temp key file to %s: %w", destPath, err)
	}
	cleanup = false
	return enforceSecureKeyPerm(destPath)
}

func removeTempKeyBestEffort(path string) {
	if err := fileutil.Remove(path); err != nil {
		logging.LogSwallowedError(err)
	}
}

func closeTempKeyBestEffort(closer io.Closer) {
	if err := closer.Close(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func enforceSecureKeyPerm(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	if err := fileutil.Chmod(path, paths.FilePerm600); err != nil {
		return fmt.Errorf("set 0600 permissions on %s: %w", path, err)
	}
	return nil
}

func verifySecureKeyPerm(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := fileutil.Stat(path)
	if err != nil {
		return fmt.Errorf("stat migrated key %s: %w", path, err)
	}
	if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
		return fmt.Errorf("expected 0600 permissions on %s, got %04o", path, perm)
	}
	return nil
}

func ensureProjectAuditorPubKey(privPath, projectPubPath string) bool {
	if fileutil.IsRegularFile(projectPubPath) {
		return true
	}
	pubHex, err := GetAuditorPublicKeyHex(privPath)
	if err != nil || strings.TrimSpace(pubHex) == "" {
		return false
	}
	if mkErr := fileutil.MkdirAll(filepath.Dir(projectPubPath), paths.DirPerm755); mkErr != nil {
		return false
	}
	if wErr := fileutil.WriteFile(projectPubPath, []byte(pubHex+"\n"), paths.FilePerm644); wErr != nil {
		return false
	}
	return true
}
