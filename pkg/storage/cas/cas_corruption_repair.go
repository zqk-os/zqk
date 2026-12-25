package cas

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type CASCorruptionRepairOptions struct {
	DryRun        bool
	QuarantineDir string
	Logger        logging.Logger
}

type CASCorruptionRepairResult struct {
	ObjectID        string
	Kind            string
	OldFilePath     string
	NewFilePath     string
	OldFilenameHash string
	ContentHash     string
	QuarantinedTo   string
	Fixed           bool
	Message         string
}

// RepairCASHFilenameMismatch repairs a CAS file whose filename-hash does not match its content hash.
//
// Repair strategy:
// - Write the content to a correctly-named hash file in the same directory as the corrupt file.
// - Update the CAS index mapping ID -> content-hash synchronously (cross-process locked).
// - Move the corrupt file to a quarantine directory for forensic inspection.
//
// This targets the Tier-1 "CAS file corruption detected" class of issues.
func RepairCASHFilenameMismatch(
	_ context.Context,
	projectRoot string,
	kind string,
	objectID string,
	corruptFilePath string,
	options *CASCorruptionRepairOptions,
) (*CASCorruptionRepairResult, error) {
	if options == nil {
		options = &CASCorruptionRepairOptions{}
	}

	res := &CASCorruptionRepairResult{
		ObjectID:    objectID,
		Kind:        kind,
		OldFilePath: corruptFilePath,
		Fixed:       false,
	}

	if err := validateRepairMismatchInputs(projectRoot, kind, objectID, corruptFilePath); err != nil {
		return res, err
	}

	data, contentHash, oldNameHash, ext, err := readCorruptCASFileAndHash(corruptFilePath, res)
	if err != nil {
		return res, err
	}

	// If the file is already correctly addressed (content hash == filename stem), there is nothing to repair.
	// Without this guard, write+rename would "quarantine" the only copy when newFilePath equals corruptFilePath
	// (e.g. repair invoked after content was fixed but before a mistaken second pass).
	if contentHash == oldNameHash {
		res.Fixed = false
		res.NewFilePath = corruptFilePath
		res.Message = "filename already matches content hash, no repair needed"
		return res, nil
	}

	// Keep bucket placement stable: write corrected file into the same directory as the corrupt file.
	newFilePath := filepath.Join(filepath.Dir(corruptFilePath), contentHash+ext)
	res.NewFilePath = newFilePath

	kindQuarantine, quarantinePath, err := resolveCorruptionQuarantinePath(projectRoot, kind, objectID, oldNameHash, ext, options)
	if err != nil {
		return res, err
	}
	res.QuarantinedTo = quarantinePath

	// Dry-run should be cheap: do NOT load CAS index files or perform any writes.
	if options.DryRun {
		res.Message = "[DRY RUN] would write correct hash file, update index, and quarantine corrupt file"
		return res, nil
	}

	if err := applyCASMismatchRepair(projectRoot, kind, objectID, corruptFilePath, newFilePath, kindQuarantine, quarantinePath, data, contentHash, options); err != nil {
		return res, err
	}

	res.QuarantinedTo = quarantinePath
	res.Fixed = true
	res.Message = "repaired CAS filename/content hash mismatch"
	if options.Logger != nil {
		options.Logger.Info("cas_corruption_repaired")
	}

	return res, nil
}

func validateRepairMismatchInputs(projectRoot, kind, objectID, corruptFilePath string) error {
	switch {
	case projectRoot == "":
		return errfmt.Errorf("project root is required")
	case kind == "":
		return errfmt.Errorf("kind is required")
	case objectID == "":
		return errfmt.Errorf("object id is required")
	case corruptFilePath == "":
		return errfmt.Errorf("corrupt file path is required")
	default:
		return nil
	}
}

func readCorruptCASFileAndHash(corruptFilePath string, res *CASCorruptionRepairResult) (data []byte, contentHash, oldNameHash, ext string, err error) {
	data, err = fileutil.ReadFile(corruptFilePath)
	if err != nil {
		return nil, "", "", "", errfmt.Newf("failed to read file").Wrap(err)
	}

	contentHash = calculateSHA256Hash(data)
	res.ContentHash = contentHash

	base := filepath.Base(corruptFilePath)
	ext = strings.ToLower(filepath.Ext(base))
	if ext != ".yaml" && ext != ".yml" {
		return nil, "", "", "", errfmt.Errorf("expected .yaml or .yml file, got %q", base)
	}
	oldNameHash = strings.TrimSuffix(base, ext)
	res.OldFilenameHash = oldNameHash
	return data, contentHash, oldNameHash, ext, nil
}

func resolveCorruptionQuarantinePath(
	projectRoot, kind, objectID, oldNameHash, ext string,
	options *CASCorruptionRepairOptions,
) (kindQuarantine, quarantinePath string, err error) {
	quarantineDir := options.QuarantineDir
	if quarantineDir == "" {
		quarantineDir = filepath.Join(projectRoot, paths.ProjectDataDir, paths.SystemHealthDir, paths.QuarantineDir)
	}
	if !isSafeCASPathSegment(kind) {
		return "", "", errfmt.Errorf("invalid kind %q: path traversal not allowed", kind)
	}
	if !isSafeCASPathSegment(objectID) {
		return "", "", errfmt.Errorf("invalid object id %q: path traversal not allowed", objectID)
	}
	cleanQuarantineDir := filepath.Clean(quarantineDir)
	kindQuarantine = filepath.Join(cleanQuarantineDir, kind)
	quarantinePath = filepath.Join(kindQuarantine, fmt.Sprintf("%s-%s%s", objectID, oldNameHash, ext))
	relQuarantine, relErr := filepath.Rel(cleanQuarantineDir, quarantinePath)
	if relErr != nil || relQuarantine == ".." || strings.HasPrefix(relQuarantine, ".."+string(fileutil.PathSeparator)) {
		return "", "", errfmt.Errorf("quarantine path %q escapes quarantine directory", quarantinePath)
	}
	return kindQuarantine, quarantinePath, nil
}

func applyCASMismatchRepair(
	projectRoot, kind, objectID, corruptFilePath, newFilePath, kindQuarantine, quarantinePath string,
	data []byte,
	contentHash string,
	options *CASCorruptionRepairOptions,
) error {
	// Determine kind directory for index file.
	dirName := objects.GetDirectoryFromKind(kind)
	if dirName == "" {
		return errfmt.Errorf("unknown kind: %s", kind)
	}
	kindDir := datacell.CellCASPrimaryDir(projectRoot, dirName)
	cas := openCASStore(kindDir, kind)

	// Create the correctly-addressed file (safe create; does not overwrite).
	if err := cas.WriteFileWithSync(newFilePath, data); err != nil {
		return errfmt.Newf("failed to write repaired CAS file").Wrap(err)
	}

	// Update index synchronously so other processes resolve the object to the correct file.
	if err := cas.GetIndex().SetMapping(objectID, contentHash); err != nil {
		return errfmt.Newf("failed to update CAS index mapping").Wrap(err)
	}

	// Quarantine the corrupt original.
	if err := fileutil.MkdirAll(kindQuarantine, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create quarantine directory").Wrap(err)
	}

	if err := fileutil.Rename(corruptFilePath, quarantinePath); err != nil {
		// If rename fails (e.g., cross-device), fall back to atomic copy+remove.
		if writeErr := fileutil.WriteFileAtomic(quarantinePath, data, paths.FilePerm600); writeErr != nil {
			return errfmt.Errorf("failed to quarantine corrupt file: rename failed: %v, copy failed: %w", err, writeErr)
		}
		if removeErr := fileutil.Remove(corruptFilePath); removeErr != nil && options.Logger != nil {
			options.Logger.Error("failed to remove corrupt file", removeErr)
		}
	}
	return nil
}

type CASCorruptionRepairItem struct {
	Kind            string
	ObjectID        string
	CorruptFilePath string
}

func isSafeCASPathSegment(seg string) bool {
	trimmed := strings.TrimSpace(seg)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return false
	}
	if strings.ContainsAny(trimmed, `/\`) || strings.ContainsRune(trimmed, 0) || strings.Contains(trimmed, "..") {
		return false
	}
	return true
}

// BatchRepairCASMismatch performs batch repair of multiple CAS filename/content hash mismatches.
func BatchRepairCASMismatch(
	ctx context.Context,
	projectRoot string,
	items []CASCorruptionRepairItem,
	options *CASCorruptionRepairOptions,
) ([]*CASCorruptionRepairResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	results := make([]*CASCorruptionRepairResult, 0, len(items))
	for _, item := range items {
		select {
		case <-ctx.Done():
			return results, ctx.Err()
		default:
			res, err := RepairCASHFilenameMismatch(ctx, projectRoot, item.Kind, item.ObjectID, item.CorruptFilePath, options)
			if err != nil && res == nil {
				res = &CASCorruptionRepairResult{
					ObjectID: item.ObjectID,
					Kind:     item.Kind,
					Message:  err.Error(),
				}
			}
			results = append(results, res)
		}
	}
	return results, nil
}
