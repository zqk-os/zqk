package system

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
)

type snapshotWorkflowManager interface {
	BeginSnapshot() (time.Time, error)
	CaptureMetadata(ctx context.Context, objectIDs []string) (*storage.SnapshotMetadata, error)
	EndSnapshot(ctx context.Context) error
}

func writeSnapshotNotice(out io.Writer, logger logging.Logger, format string, args ...any) {
	if out == nil {
		return
	}
	if _, err := fmt.Fprintf(out, format, args...); err != nil && logger != nil {
		logging.Fluent(logger).Debug("Failed to write snapshot workflow notice").WithError(err).Log()
	}
}

func endSnapshotBestEffort(ctx context.Context, snapshotManager snapshotWorkflowManager, logger logging.Logger) {
	if err := snapshotManager.EndSnapshot(ctx); err != nil && logger != nil {
		logging.Fluent(logger).Debug("Failed to end snapshot during error cleanup").WithError(err).Log()
	}
}

// executeSnapshotWorkflow executes the main snapshot workflow
func executeSnapshotWorkflow(ctx context.Context, underlyingStorage storage.ObjectStorageProvider, snapshotManager snapshotWorkflowManager, flags *SnapshotScenarioFlags, logger logging.Logger, out io.Writer) error {
	objectsToCapture, err := discoverObjects(ctx, underlyingStorage, flags.ObjectIDs, flags.Kinds, flags.QueryPreset, logger)
	if err != nil {
		return errfmt.Newf("failed to discover objects").Wrap(err)
	}

	if len(objectsToCapture) == 0 {
		return errfmt.Errorf("no objects found to capture")
	}

	initialCount := len(objectsToCapture)
	objectsToCapture, missingRefs := expandObjectIDsWithReferences(ctx, underlyingStorage, objectsToCapture, flags.IncludeRefs)
	if flags.IncludeRefs && len(objectsToCapture) > initialCount {
		writeSnapshotNotice(out, logger, "Included %d transitively referenced object(s) (total: %d)\n", len(objectsToCapture)-initialCount, len(objectsToCapture))
	}
	if len(missingRefs) > 0 {
		if flags.IncludeRefs {
			writeSnapshotNotice(out, logger, strutil.GlyphWarning+"  Warning: %d referenced object(s) not found in live storage: %s\n", len(missingRefs), formatBoundedIDList(missingRefs, 10))
		} else {
			writeSnapshotNotice(out, logger, strutil.GlyphWarning+"  Warning: %d referenced object(s) not included in partial snapshot: %s (pass --include-refs to include reference closure)\n", len(missingRefs), formatBoundedIDList(missingRefs, 10))
		}
	}

	if flags.Verbose {
		logging.Fluent(logger).Info("Discovered objects to capture").Count(len(objectsToCapture)).Log()
	}

	snapshotTimestamp, err := beginSnapshot(snapshotManager, flags.Verbose, logger)
	if err != nil {
		return err
	}

	metadata, err := captureSnapshotMetadata(ctx, snapshotManager, objectsToCapture, flags.Verbose, out)
	if err != nil {
		endSnapshotBestEffort(ctx, snapshotManager, logger)
		return err
	}

	extractedObjects, err := extractObjectsForSnapshot(ctx, underlyingStorage, metadata, flags, logger)
	if err != nil {
		endSnapshotBestEffort(ctx, snapshotManager, logger)
		return err
	}

	if err := applyAdaptorsIfNeeded(ctx, extractedObjects, flags, logger, out); err != nil {
		endSnapshotBestEffort(ctx, snapshotManager, logger)
		return err
	}

	if err := snapshotManager.EndSnapshot(ctx); err != nil {
		return errfmt.Newf("failed to end snapshot").Wrap(err)
	}

	if flags.Verbose {
		logging.Fluent(logger).Info("Snapshot completed, operations replayed").Log()
	}

	compressedSnapshotPath, err := createCompressedSnapshot(extractedObjects, snapshotTimestamp, flags, logger, out)
	if err != nil {
		return err
	}

	scenarioObj, err := createScenarioObject(
		ctx,
		underlyingStorage,
		flags.Target,
		metadata,
		extractedObjects,
		flags.ChangePolicy,
		flags.Adaptors,
		nil, // adaptorConfig will be set if needed
		logger,
	)
	if err != nil {
		return errfmt.Newf("failed to create scenario object").Wrap(err)
	}

	if compressedSnapshotPath != emptyValue {
		scenarioObj["compressed_snapshot_path"] = compressedSnapshotPath
	}

	outputSnapshotSuccess(scenarioObj, flags.Target, extractedObjects, snapshotTimestamp, compressedSnapshotPath, out)

	return nil
}

// beginSnapshot begins a snapshot and returns the timestamp
func beginSnapshot(snapshotManager snapshotWorkflowManager, verbose bool, logger logging.Logger) (time.Time, error) {
	snapshotTimestamp, err := snapshotManager.BeginSnapshot()
	if err != nil {
		return time.Time{}, errfmt.Newf("failed to begin snapshot").Wrap(err)
	}

	if verbose && logger != nil {
		logging.Fluent(logger).Info("Snapshot initiated").TimestampRFC3339Nano(snapshotTimestamp.Format(time.RFC3339Nano)).Log()
	}

	return snapshotTimestamp, nil
}

// captureSnapshotMetadata captures metadata for the snapshot
func captureSnapshotMetadata(ctx context.Context, snapshotManager snapshotWorkflowManager, objectsToCapture []string, verbose bool, out io.Writer) (*storage.SnapshotMetadata, error) {
	metadata, err := snapshotManager.CaptureMetadata(ctx, objectsToCapture)
	if err != nil {
		return nil, errfmt.Newf("failed to capture metadata").Wrap(err)
	}

	outputMetadataDetails(metadata, verbose, out)
	return metadata, nil
}

// extractObjectsForSnapshot extracts objects for the snapshot
func extractObjectsForSnapshot(ctx context.Context, underlyingStorage storage.ObjectStorageProvider, metadata *storage.SnapshotMetadata, flags *SnapshotScenarioFlags, logger logging.Logger) ([]map[string]any, error) {
	extractedObjects, err := extractObjectsWithHandlers(ctx, underlyingStorage, metadata, flags.ChangePolicy, logger)
	if err != nil {
		return nil, errfmt.Newf("failed to extract objects").Wrap(err)
	}

	if flags.Verbose {
		logging.Fluent(logger).Info("Extracted objects").Count(len(extractedObjects)).Log()
	}

	return extractedObjects, nil
}

// applyAdaptorsIfNeeded applies adaptors to objects if needed
func applyAdaptorsIfNeeded(ctx context.Context, extractedObjects []map[string]any, flags *SnapshotScenarioFlags, logger logging.Logger, out io.Writer) error {
	if len(flags.Adaptors) == 0 {
		return nil
	}

	adaptorConfig := buildAdaptorConfig(flags)
	return applyAdaptorsToObjects(ctx, extractedObjects, flags.Adaptors, adaptorConfig, logger, flags.Verbose, out)
}

// expandObjectIDsWithReferences walks outgoing object references from seedIDs.
// When includeRefs is true, transitively referenced live objects are added to the
// returned ID list (reference closure), and missingRefs lists referenced IDs that
// could not be read from live storage.
// When includeRefs is false, seedIDs is returned unchanged and missingRefs lists
// referenced IDs not present in seedIDs.
func expandObjectIDsWithReferences(
	ctx context.Context,
	storageProvider storage.ObjectStorageProvider,
	seedIDs []string,
	includeRefs bool,
) (expandedIDs []string, missingRefs []string) {
	if storageProvider == nil || len(seedIDs) == 0 {
		return seedIDs, nil
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	includedSet := make(map[string]bool, len(seedIDs))
	expandedIDs = make([]string, 0, len(seedIDs))
	queue := make([]string, 0, len(seedIDs))
	for _, id := range seedIDs {
		if id == "" || includedSet[id] {
			continue
		}
		includedSet[id] = true
		expandedIDs = append(expandedIDs, id)
		queue = append(queue, id)
	}

	missingSet := make(map[string]bool)
	visited := make(map[string]bool, len(seedIDs))

	for len(queue) > 0 {
		currID := queue[0]
		queue = queue[1:]
		if visited[currID] {
			continue
		}
		visited[currID] = true

		obj, err := storageProvider.Read(ctx, secCtx, currID)
		if err != nil || obj == nil {
			continue
		}

		for _, refID := range storage.GetReferencedObjectIDs(obj) {
			if refID == "" || includedSet[refID] {
				continue
			}
			if !includeRefs {
				missingSet[refID] = true
				continue
			}
			// Attempt to resolve the referenced object in live storage.
			refObj, readErr := storageProvider.Read(ctx, secCtx, refID)
			if readErr != nil || refObj == nil {
				missingSet[refID] = true
				continue
			}
			includedSet[refID] = true
			expandedIDs = append(expandedIDs, refID)
			queue = append(queue, refID)
		}
	}

	if len(missingSet) > 0 {
		missingRefs = make([]string, 0, len(missingSet))
		for id := range missingSet {
			missingRefs = append(missingRefs, id)
		}
		sort.Strings(missingRefs)
	}
	return expandedIDs, missingRefs
}

func formatBoundedIDList(ids []string, limit int) string {
	if len(ids) == 0 {
		return ""
	}
	if limit <= 0 || len(ids) <= limit {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s ... (+%d more)", strings.Join(ids[:limit], ", "), len(ids)-limit)
}
