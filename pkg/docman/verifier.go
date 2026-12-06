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
	"github.com/zqk-os/zqk/pkg/safepath"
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
	if v == nil || v.storageProvider == nil {
		return nil, errfmt.Errorf("storage provider unavailable")
	}
	logger := logging.GetLoggerFromProfile(profile)
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.NewStorageContext()

	var docObjects []map[string]any

	if len(opts.IDs) > 0 {
		for _, id := range opts.IDs {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			obj, err := v.storageProvider.Read(ctx, secCtx, id)
			if err != nil {
				return nil, errfmt.Errorf("failed to read doc_entry %s: %w", id, err)
			}
			docObjects = append(docObjects, obj)
		}
	} else {
		filter := storage.ListFilter{
			Kind: objects.KindDocEntry,
		}
		res, err := v.storageProvider.List(ctx, secCtx, storageCtx, filter)
		if err != nil {
			return nil, errfmt.Errorf("failed to list doc_entries: %w", err)
		}
		if res != nil {
			docObjects = res.Objects
		}
	}

	// Filter by subtrees or shippedOnly if configured
	subtrees := opts.Subtrees
	if opts.ShippedOnly && len(subtrees) == 0 {
		subtrees = ShippedInitDocSubtrees
	}
	targetPaths := normalizeTargetPaths(opts.Paths)

	result := &VerificationResult{}

	for _, docObj := range docObjects {
		id, _ := docObj[objects.FieldKeyID].(string)
		rawPath, _ := docObj[objects.FieldKeyPath].(string)
		normRel := paths.NormalizeDocEntryPathForKey(rawPath)

		if len(targetPaths) > 0 {
			if _, ok := targetPaths[normRel]; !ok {
				continue
			}
		}

		if len(subtrees) > 0 {
			if !matchesDocSubtree(normRel, subtrees) {
				continue
			}
		}

		status, _ := docObj[objects.FieldKeyStatus].(string)
		isAlreadyArchived := strings.EqualFold(strings.TrimSpace(status), objects.ObjectStatusArchived)
		if !opts.IncludeArchived && isAlreadyArchived {
			result.SkippedArchived++
			continue
		}

		result.TotalChecked++

		violations := storage.ValidateDocEntryIntegrity(v.projectRoot, docObj)
		if len(violations) == 0 {
			result.Passed++
			continue
		}

		hasDrift := false
		hasUnsealed := false
		hasMissing := false
		hasTargetMissing := false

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

		if hasMissing {
			result.Missing++
		} else if hasDrift {
			result.Drifted++
		} else if hasUnsealed {
			result.Unsealed++
		}

		// Opt-in remediation: archive doc_entry objects whose target file does not exist on disk
		if opts.ArchiveMissing && hasTargetMissing && !isAlreadyArchived {
			if opts.DryRun {
				result.DryRunArchiveIDs = append(result.DryRunArchiveIDs, id)
				logging.Fluent(logger).Info("Dry-run: would archive doc_entry with missing target file").
					ObjectID(id).
					String("path", rawPath).
					Log()
			} else {
				updates := map[string]any{
					objects.FieldKeyStatus: objects.ObjectStatusArchived,
				}
				if updateErr := v.storageProvider.Update(ctx, secCtx, id, updates); updateErr == nil {
					result.ArchivedMissing++
					result.ArchivedMissingIDs = append(result.ArchivedMissingIDs, id)
					logging.Fluent(logger).Info("Archived doc_entry with missing target file").
						ObjectID(id).
						String("path", rawPath).
						Log()
					// Clear violations since the missing-target entry has been archived
					violations = nil
				} else {
					logging.Fluent(logger).Warn("Archive-missing update failed").ObjectID(id).WithError(updateErr).Log()
				}
			}
		}

		// Check if auto-sealing is enabled and target is readable
		if opts.AutoSeal && !hasMissing && !opts.DryRun {
			resolvedPath, err := paths.ResolveDocEntryPath(v.projectRoot, rawPath)
			if err != nil || resolvedPath == "" {
				resolvedPath, err = safepath.JoinUnderRoot(v.projectRoot, normRel)
			}
			if err == nil && resolvedPath != "" {
				newHash, newSize, err := storage.ComputeFileIntegrity(resolvedPath)
				if err == nil {
					_, readErr := v.storageProvider.Read(ctx, secCtx, id)
					if readErr != nil {
						logging.Fluent(logger).Warn("Auto-seal read failed").ObjectID(id).WithError(readErr).Log()
					} else {
						updates := map[string]any{
							"content_hash": newHash,
							"content_size": newSize,
						}
						if updateErr := v.storageProvider.Update(ctx, secCtx, id, updates); updateErr == nil {
							result.AutoSealed++
							logging.Fluent(logger).Info("Auto-sealed doc_entry cryptographic integrity").
								ObjectID(id).
								String("content_hash", newHash).
								Int("content_size", int(newSize)).
								Log()
							// Clear violations since it was auto-sealed
							violations = nil
							result.Passed++
						} else {
							logging.Fluent(logger).Warn("Auto-seal update failed").ObjectID(id).WithError(updateErr).Log()
						}
					}
				}
			}
		}

		if len(violations) > 0 {
			result.Violations = append(result.Violations, violations...)
		}
	}

	return result, nil
}

func matchesDocSubtree(normRel string, subtrees []string) bool {
	normRel = strings.TrimPrefix(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(normRel)), "./"), "/")
	if normRel == "" {
		return false
	}
	for _, sub := range subtrees {
		subClean := strings.Trim(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(sub)), "./"), "/")
		if subClean == "" {
			continue
		}
		if normRel == subClean || strings.HasPrefix(normRel, subClean+"/") {
			return true
		}
	}
	return false
}
