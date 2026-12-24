package docman

import (
	"context"
	"path/filepath"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

// VerificationResult summarizes the results of doc_entry cryptographic verification
type VerificationResult struct {
	TotalChecked       int                             `json:"total_checked"`
	Passed             int                             `json:"passed"`
	Drifted            int                             `json:"drifted"`
	Unsealed           int                             `json:"unsealed"`
	Missing            int                             `json:"missing"`
	AutoSealed         int                             `json:"auto_sealed"`
	SkippedArchived    int                             `json:"skipped_archived,omitempty"`
	ArchivedMissing    int                             `json:"archived_missing,omitempty"`
	ArchivedMissingIDs []string                        `json:"archived_missing_ids,omitempty"`
	DryRunArchiveIDs   []string                        `json:"dry_run_archive_ids,omitempty"`
	Violations         []storage.DocIntegrityViolation `json:"violations,omitempty"`
}

// VerifyOptions configures the verification parameters
type VerifyOptions struct {
	IDs             []string
	Paths           []string
	Subtrees        []string
	ShippedOnly     bool
	AutoSeal        bool
	Strict          bool
	IncludeArchived bool
	ArchiveMissing  bool
	DryRun          bool
}

func normalizeTargetPaths(rawPaths []string) map[string]struct{} {
	if len(rawPaths) == 0 {
		return nil
	}
	normalized := make(map[string]struct{}, len(rawPaths))
	for _, entry := range rawPaths {
		for _, part := range strings.Split(entry, ",") {
			cleaned := strings.TrimSpace(part)
			if cleaned == "" {
				continue
			}
			key := paths.NormalizeDocEntryPathForKey(filepath.ToSlash(cleaned))
			if key != "" {
				normalized[key] = struct{}{}
			}
		}
	}
	if len(normalized) == 0 {
		return nil
	}
	return normalized
}

// Verifier executes cryptographic verification and drift detection for doc_entries
type Verifier struct {
	storageProvider storage.ObjectStorageProvider
	projectRoot     string
}

// NewVerifier creates a new Verifier
func NewVerifier(storageProvider storage.ObjectStorageProvider, projectRoot string) *Verifier {
	return &Verifier{
		storageProvider: storageProvider,
		projectRoot:     projectRoot,
	}
}

// Verify runs cryptographic verification across matched doc_entry objects
func (v *Verifier) Verify(ctx context.Context, profile string, opts VerifyOptions) (*VerificationResult, error) {
	logger := logging.GetLoggerFromProfile(profile)
	secCtx := pkgctx.NewSystemSecurityContext()

	docObjects, err := v.loadDocEntries(ctx, secCtx, opts)
	if err != nil {
		return nil, err
	}

	subtrees := opts.Subtrees
	if opts.ShippedOnly && len(subtrees) == 0 {
		subtrees = ShippedInitDocSubtrees
	}
	targetPaths := normalizeTargetPaths(opts.Paths)

	result := &VerificationResult{}
	for _, docObj := range docObjects {
		v.verifyDocEntry(ctx, secCtx, logger, docObj, targetPaths, subtrees, opts, result)
	}

	return result, nil
}

func (v *Verifier) loadDocEntries(ctx context.Context, secCtx *pkgctx.SecurityContext, opts VerifyOptions) ([]map[string]any, error) {
	if len(opts.IDs) == 0 {
		res, err := v.storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{
			Kind: objects.KindDocEntry,
		})
		if err != nil {
			return nil, errfmt.Errorf("failed to list doc_entries: %w", err)
		}
		return res.Objects, nil
	}

	docObjects := make([]map[string]any, 0, len(opts.IDs))
	for _, rawID := range opts.IDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		obj, err := v.storageProvider.Read(ctx, secCtx, id)
		if err != nil {
			return nil, errfmt.Errorf("failed to read doc_entry %s: %w", id, err)
		}
		docObjects = append(docObjects, obj)
	}
	return docObjects, nil
}

func matchesVerifyFilters(normRel string, targetPaths map[string]struct{}, subtrees []string) bool {
	if len(targetPaths) > 0 {
		if _, ok := targetPaths[normRel]; !ok {
			return false
		}
	}
	if len(subtrees) == 0 {
		return true
	}
	for _, sub := range subtrees {
		subClean := strings.TrimPrefix(strings.TrimPrefix(sub, "./"), "/")
		if strings.HasPrefix(normRel, subClean) {
			return true
		}
	}
	return false
}

func classifyDocViolations(violations []storage.DocIntegrityViolation) (hasMissing, hasTargetMissing, hasDrift, hasUnsealed bool) {
	for _, viol := range violations {
		switch viol.Code {
		case storage.DocIntegrityCodeTargetMissing:
			hasMissing = true
			hasTargetMissing = true
		case storage.DocIntegrityCodeTargetUnreadable:
			hasMissing = true
		case storage.DocIntegrityCodeUnsealedPublished:
			hasUnsealed = true
		case storage.DocIntegrityCodeHashMismatch, storage.DocIntegrityCodeSizeMismatch:
			hasDrift = true
		}
	}
	return hasMissing, hasTargetMissing, hasDrift, hasUnsealed
}

func (v *Verifier) verifyDocEntry(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	logger logging.Logger,
	docObj map[string]any,
	targetPaths map[string]struct{},
	subtrees []string,
	opts VerifyOptions,
	result *VerificationResult,
) {
	id, _ := docObj[objects.FieldKeyID].(string)
	rawPath, _ := docObj[objects.FieldKeyPath].(string)
	normRel := paths.NormalizeDocEntryPathForKey(rawPath)
	if !matchesVerifyFilters(normRel, targetPaths, subtrees) {
		return
	}

	status, _ := docObj[objects.FieldKeyStatus].(string)
	isAlreadyArchived := strings.EqualFold(strings.TrimSpace(status), objects.ObjectStatusArchived)
	if !opts.IncludeArchived && isAlreadyArchived {
		result.SkippedArchived++
		return
	}

	result.TotalChecked++

	violations := storage.ValidateDocEntryIntegrity(v.projectRoot, docObj)
	if len(violations) == 0 {
		result.Passed++
		return
	}

	hasMissing, hasTargetMissing, hasDrift, hasUnsealed := classifyDocViolations(violations)
	switch {
	case hasMissing:
		result.Missing++
	case hasDrift:
		result.Drifted++
	case hasUnsealed:
		result.Unsealed++
	}

	// Opt-in remediation: archive doc_entry objects whose target file does not exist on disk
	if opts.ArchiveMissing && hasTargetMissing && !isAlreadyArchived {
		if v.archiveMissingDocEntry(ctx, secCtx, logger, id, rawPath, opts.DryRun, result) {
			violations = nil
		}
	}

	// Check if auto-sealing is enabled and target is readable
	if opts.AutoSeal && !hasMissing && !opts.DryRun {
		if v.autoSealDocEntry(ctx, secCtx, logger, id, rawPath, result) {
			violations = nil
		}
	}

	if len(violations) > 0 {
		result.Violations = append(result.Violations, violations...)
	}
}

func (v *Verifier) archiveMissingDocEntry(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	logger logging.Logger,
	id, rawPath string,
	dryRun bool,
	result *VerificationResult,
) bool {
	if dryRun {
		result.DryRunArchiveIDs = append(result.DryRunArchiveIDs, id)
		logging.Fluent(logger).Info("Dry-run: would archive doc_entry with missing target file").
			ObjectID(id).
			String("path", rawPath).
			Log()
		return false
	}
	updates := map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusArchived,
	}
	if updateErr := v.storageProvider.Update(ctx, secCtx, id, updates); updateErr != nil {
		logging.Fluent(logger).Warn("Archive-missing update failed").ObjectID(id).WithError(updateErr).Log()
		return false
	}
	result.ArchivedMissing++
	result.ArchivedMissingIDs = append(result.ArchivedMissingIDs, id)
	logging.Fluent(logger).Info("Archived doc_entry with missing target file").
		ObjectID(id).
		String("path", rawPath).
		Log()
	return true
}

func (v *Verifier) autoSealDocEntry(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	logger logging.Logger,
	id, rawPath string,
	result *VerificationResult,
) bool {
	resolvedPath, resolveErr := storage.ResolveContainedDocEntryPath(v.projectRoot, rawPath)
	if resolveErr != nil {
		logging.Fluent(logger).Warn("Auto-seal refused path outside project root").
			ObjectID(id).
			String("path", rawPath).
			Log()
		return false
	}
	newHash, newSize, err := storage.ComputeFileIntegrity(resolvedPath)
	if err != nil {
		return false
	}
	if _, readErr := v.storageProvider.Read(ctx, secCtx, id); readErr != nil {
		logging.Fluent(logger).Warn("Auto-seal read failed").ObjectID(id).WithError(readErr).Log()
		return false
	}
	updates := map[string]any{
		"content_hash": newHash,
		"content_size": newSize,
	}
	if updateErr := v.storageProvider.Update(ctx, secCtx, id, updates); updateErr != nil {
		logging.Fluent(logger).Warn("Auto-seal update failed").ObjectID(id).WithError(updateErr).Log()
		return false
	}
	result.AutoSealed++
	logging.Fluent(logger).Info("Auto-sealed doc_entry cryptographic integrity").
		ObjectID(id).
		String("content_hash", newHash).
		Int("content_size", int(newSize)).
		Log()
	result.Passed++
	return true
}
