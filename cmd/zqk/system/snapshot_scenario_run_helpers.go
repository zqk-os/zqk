package system

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
	"gopkg.in/yaml.v3"
)

// SnapshotScenarioFlags holds parsed flags for snapshot scenario command
type SnapshotScenarioFlags struct {
	Target           string
	ObjectIDs        []string
	Kinds            []string
	ChangePolicy     string
	Adaptors         []string
	QueryPreset      string
	Compress         bool
	CompressedOutput string
	DryRun           bool
	Verbose          bool
	IDPrefix         string
	Namespace        string
	FieldOverrides   map[string]string
	ExcludePII       bool
	PreserveState    bool
	IncludeRefs      bool
}

var (
	snapshotStorageFactoryProvider = storage.NewStorageFactory
	snapshotProxyStorageProvider   = storage.NewProxyStorage
	snapshotManagerProvider        = storage.NewSnapshotManager
)

func writeSnapshotOut(out io.Writer, format string, args ...any) {
	if out == nil {
		return
	}
	if _, err := fmt.Fprintf(out, format, args...); err != nil {
		logging.LogSwallowedError(err)
	}
}

func readSnapshotStringFlag(f *clipkg.FlagBag, cmd *cobra.Command, name string) string {
	if cmd.Flags().Lookup(name) == nil {
		return emptyValue
	}
	return f.String(cmd, name)
}

func readSnapshotStringSliceFlag(f *clipkg.FlagBag, cmd *cobra.Command, name string) []string {
	if cmd.Flags().Lookup(name) == nil {
		return nil
	}
	return f.StringSlice(cmd, name)
}

func readSnapshotBoolFlag(f *clipkg.FlagBag, cmd *cobra.Command, name string) bool {
	if cmd.Flags().Lookup(name) == nil {
		return false
	}
	return f.Bool(cmd, name)
}

func readSnapshotStringToStringFlag(f *clipkg.FlagBag, cmd *cobra.Command, name string) map[string]string {
	if cmd.Flags().Lookup(name) == nil {
		return nil
	}
	return f.StringToString(cmd, name)
}

// parseSnapshotScenarioFlags parses flags from command
func parseSnapshotScenarioFlags(cmd *cobra.Command) *SnapshotScenarioFlags {
	if cmd == nil {
		return &SnapshotScenarioFlags{}
	}

	var f clipkg.FlagBag
	flags := &SnapshotScenarioFlags{
		Target:           readSnapshotStringFlag(&f, cmd, "target"),
		ObjectIDs:        readSnapshotStringSliceFlag(&f, cmd, "object-ids"),
		Kinds:            readSnapshotStringSliceFlag(&f, cmd, "kinds"),
		ChangePolicy:     readSnapshotStringFlag(&f, cmd, "change-policy"),
		Adaptors:         readSnapshotStringSliceFlag(&f, cmd, "adaptors"),
		QueryPreset:      readSnapshotStringFlag(&f, cmd, "query-preset"),
		Compress:         readSnapshotBoolFlag(&f, cmd, "compress"),
		CompressedOutput: readSnapshotStringFlag(&f, cmd, "compressed-output"),
		DryRun:           readSnapshotBoolFlag(&f, cmd, "dry-run"),
		Verbose:          readSnapshotBoolFlag(&f, cmd, "verbose"),
		IDPrefix:         readSnapshotStringFlag(&f, cmd, "id-prefix"),
		Namespace:        readSnapshotStringFlag(&f, cmd, objects.KindNamespace),
		FieldOverrides:   readSnapshotStringToStringFlag(&f, cmd, "field-override"),
		ExcludePII:       readSnapshotBoolFlag(&f, cmd, "exclude-pii"),
		PreserveState:    readSnapshotBoolFlag(&f, cmd, "preserve-state"),
		IncludeRefs:      readSnapshotBoolFlag(&f, cmd, "include-refs"),
	}
	if err := f.Err(); err != nil {
		logging.LogSwallowedError(err)
	}
	return flags
}

// getProjectRootForSnapshot gets project root for snapshot command
func getProjectRootForSnapshot(cliCtx *cli.Context) (string, error) {
	return resolveContextProjectRoot(cliCtx)
}

// validateSnapshotInputs validates input flags
func validateSnapshotInputs(flags *SnapshotScenarioFlags) error {
	if len(flags.ObjectIDs) == 0 && len(flags.Kinds) == 0 {
		return errfmt.Errorf("must specify --object-ids or --kinds")
	}

	validPolicies := map[string]bool{
		"reject":      true,
		"include":     true,
		"reconstruct": true,
	}
	if !validPolicies[flags.ChangePolicy] {
		return errfmt.Errorf("invalid change-policy: %s (must be: reject, include, reconstruct)", flags.ChangePolicy)
	}

	return nil
}

// resolveTargetDirectory resolves target directory path
func resolveTargetDirectory(target string) string {
	if target == emptyValue {
		timestamp := zqktime.NowLayoutUTC(zqktime.LayoutLogRotateStamp)
		target = fmt.Sprintf("test-scenarios/snapshot-%s", timestamp)
	}
	return target
}

// outputSnapshotConfiguration outputs snapshot configuration to the command stream.
func outputSnapshotConfiguration(flags *SnapshotScenarioFlags, out io.Writer) {
	writeSnapshotOut(out, "Snapshot Configuration:\n")
	writeSnapshotOut(out, "  Target: %s\n", flags.Target)
	writeSnapshotOut(out, "  Object IDs: %v\n", flags.ObjectIDs)
	writeSnapshotOut(out, "  Kinds: %v\n", flags.Kinds)
	writeSnapshotOut(out, "  Change Policy: %s\n", flags.ChangePolicy)
	writeSnapshotOut(out, "  Adaptors: %v\n", flags.Adaptors)
	writeSnapshotOut(out, "  Dry Run: %v\n", flags.DryRun)
}

// handleDryRun handles dry run mode; output goes to the command stream.
func handleDryRun(flags *SnapshotScenarioFlags, out io.Writer) {
	writeSnapshotOut(out, "\nDry run: Would capture snapshot:\n")
	writeSnapshotOut(out, "  - Target: %s\n", flags.Target)
	if len(flags.ObjectIDs) > 0 {
		writeSnapshotOut(out, "  - Objects: %d specified\n", len(flags.ObjectIDs))
	}
	if len(flags.Kinds) > 0 {
		writeSnapshotOut(out, "  - Kinds: %v\n", flags.Kinds)
	}
	writeSnapshotOut(out, "  - Change Policy: %s\n", flags.ChangePolicy)
	if len(flags.Adaptors) > 0 {
		writeSnapshotOut(out, "  - Adaptors: %v\n", flags.Adaptors)
	}
}

// setupSnapshotStorage sets up storage for snapshot
func setupSnapshotStorage(ctx context.Context, projectRoot string) (storage.ObjectStorageProvider, *storage.SnapshotManager, error) {
	storageFactory, err := snapshotStorageFactoryProvider(ctx, projectRoot)
	if err != nil {
		return nil, nil, errfmt.Newf("failed to create storage factory").Wrap(err)
	}

	underlyingStorage := storageFactory.GetStorage()

	// Create proxy/queue for snapshot
	queue := storage.NewSnapshotOperationQueue(10000)
	proxyStorage := snapshotProxyStorageProvider(underlyingStorage, queue)
	snapshotManager := snapshotManagerProvider(proxyStorage, queue, underlyingStorage, projectRoot)

	return underlyingStorage, snapshotManager, nil
}

// outputMetadataDetails outputs detailed metadata information to the command stream.
func outputMetadataDetails(metadata *storage.SnapshotMetadata, verbose bool, out io.Writer) {
	if !verbose {
		return
	}

	writeSnapshotOut(out, "Captured metadata for %d objects\n", len(metadata.ObjectIDs))
	writeSnapshotOut(out, "  - Hashes: %d\n", len(metadata.Hashes))
	writeSnapshotOut(out, "  - Modification times: %d\n", len(metadata.ModificationTimes))
	writeSnapshotOut(out, "\nObjects captured:\n")

	for i, objectID := range metadata.ObjectIDs {
		hash := metadata.Hashes[objectID]
		hashSource := metadata.HashSources[objectID]
		mtime := metadata.ModificationTimes[objectID]

		hashPreview := ""
		if hash != emptyValue {
			if len(hash) > 12 {
				hashPreview = hash[:12] + "..."
			} else {
				hashPreview = hash
			}
		}

		mtimeStr := ""
		if !mtime.IsZero() {
			mtimeStr = mtime.Format("2006-01-02T15:04:05Z")
		}

		writeSnapshotOut(out, "  %d. %s\n", i+1, objectID)
		if hashPreview != emptyValue {
			sourceLabel := " (calculated)"
			if hashSource == "registry" {
				sourceLabel = " (from registry)"
			}
			writeSnapshotOut(out, "     Hash: %s%s\n", hashPreview, sourceLabel)
		}
		if mtimeStr != emptyValue {
			writeSnapshotOut(out, "     Modified: %s\n", mtimeStr)
		}
	}

	// Summary
	registryCount, calculatedCount := metadata.CountHashSources()
	if registryCount > 0 || calculatedCount > 0 {
		writeSnapshotOut(out, "\nHash sources:\n")
		writeSnapshotOut(out, "  - From registry: %d\n", registryCount)
		writeSnapshotOut(out, "  - Calculated: %d\n", calculatedCount)
	}
}

// buildAdaptorConfig builds adaptor configuration from flags
func buildAdaptorConfig(flags *SnapshotScenarioFlags) *storage.AdaptorConfig {
	// Convert field overrides from map[string]string to map[string]any
	fieldOverrides := make(map[string]any)
	for k, v := range flags.FieldOverrides {
		fieldOverrides[k] = v
	}

	return &storage.AdaptorConfig{
		IDPrefix:       flags.IDPrefix,
		Namespace:      flags.Namespace,
		FieldOverrides: fieldOverrides,
		ExcludePII:     flags.ExcludePII,
		PreserveState:  flags.PreserveState,
		IDMapping:      make(map[string]string),
	}
}

// applyAdaptorsToObjects applies adaptors to extracted objects
func applyAdaptorsToObjects(ctx context.Context, extractedObjects []map[string]any, adaptors []string, adaptorConfig *storage.AdaptorConfig, logger logging.Logger, verbose bool, out io.Writer) error {
	if len(adaptors) == 0 {
		return nil
	}

	if verbose {
		writeSnapshotOut(out, "Applying adaptors: %v\n", adaptors)
	}

	// Create adaptor chain
	adaptorChain, err := storage.NewAdaptorChain(adaptors, adaptorConfig)
	if err != nil {
		return errfmt.Newf("failed to create adaptor chain").Wrap(err)
	}

	// Apply adaptors to each extracted object
	for i, obj := range extractedObjects {
		adapted, err := adaptorChain.Apply(obj)
		if err != nil {
			logging.Fluent(logger).Warn("Failed to apply adaptors to object").
				String("object_id", getObjectID(obj)).
				WithError(err).
				Log()
			continue // Skip this object
		}
		extractedObjects[i] = adapted
	}

	if verbose {
		writeSnapshotOut(out, "Applied adaptors to %d objects\n", len(extractedObjects))
		if len(adaptorConfig.IDMapping) > 0 {
			writeSnapshotOut(out, "ID mappings: %d\n", len(adaptorConfig.IDMapping))
		}
	}

	return nil
}

// createCompressedSnapshot creates compressed snapshot if requested
func createCompressedSnapshot(extractedObjects []map[string]any, snapshotTimestamp time.Time, flags *SnapshotScenarioFlags, logger logging.Logger, out io.Writer) (string, error) {
	if !flags.Compress {
		return "", nil
	}

	if flags.Verbose {
		writeSnapshotOut(out, "Creating compressed snapshot...\n")
	}

	// Determine output path
	compressedOutput := flags.CompressedOutput
	if compressedOutput == emptyValue {
		compressedOutput = filepath.Join(flags.Target, "snapshot.csnap")
	}

	// Create compressed snapshot
	cs, err := storage.CreateCompressedSnapshot(extractedObjects, snapshotTimestamp, logger)
	if err != nil {
		return "", errfmt.Newf("failed to create compressed snapshot").Wrap(err)
	}

	// Write compressed snapshot to file
	if err := storage.WriteCompressedSnapshot(cs, compressedOutput); err != nil {
		return "", errfmt.Newf("failed to write compressed snapshot").Wrap(err)
	}

	if flags.Verbose {
		// Calculate compression ratio
		originalSize := int64(0)
		for _, obj := range extractedObjects {
			if data, err := yaml.Marshal(obj); err == nil {
				originalSize += int64(len(data))
			}
		}
		compressedData, marshalErr := yaml.Marshal(cs)
		if marshalErr != nil {
			logging.LogSwallowedError(marshalErr)
		} else if originalSize > 0 {
			compressedSize := int64(len(compressedData))
			ratio := float64(compressedSize) / float64(originalSize) * 100
			writeSnapshotOut(out, "Compression: %d bytes -> %d bytes (%.1f%%)\n", originalSize, compressedSize, ratio)
		}
		writeSnapshotOut(out, "Compressed snapshot saved to: %s\n", compressedOutput)
	}

	return compressedOutput, nil
}

// outputSnapshotSuccess outputs success message to the command stream.
func outputSnapshotSuccess(scenarioObj map[string]any, target string, extractedObjects []map[string]any, snapshotTimestamp time.Time, compressedSnapshotPath string, out io.Writer) {
	writeSnapshotOut(out, "\n"+strutil.GlyphSuccessEmoji+" Snapshot captured successfully!\n")
	writeSnapshotOut(out, "  Scenario ID: %s\n", scenarioObj[objects.FieldKeyID])
	writeSnapshotOut(out, "  Target: %s\n", target)
	writeSnapshotOut(out, "  Objects: %d\n", len(extractedObjects))
	writeSnapshotOut(out, "  Timestamp: %s\n", snapshotTimestamp.Format(time.RFC3339Nano))
	if compressedSnapshotPath != emptyValue {
		writeSnapshotOut(out, "  Compressed: %s\n", compressedSnapshotPath)
	}
}
