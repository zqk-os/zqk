package system

import (
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// NewCompactStreamStateCmd creates the compact-stream-state command.
// Command structure from spec: .zqk/cli/specs/system/compact_stream_state_command.yaml
// (builder: bldr_cli_cmd_v1.NewSystemCompactStreamStateCommandBuilder).
func NewCompactStreamStateCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(clipkg.NewCommandBuilder("compact-stream-state").WithShort("Compact stream-backed object state segments").Build(), &cobra.Command{Use: "compact-stream-state"})
	cli.EnsureCmdAnnotations(cmd)
	cmd.Annotations[cli.AnnotationKeySystemKindValidate] = cli.KindValidateSystemCompactStream
	cmd.RunE = runCompactStreamState
	return cmd
}

type compactStreamKindResult struct {
	Kind         string `json:"kind"`
	RegistryOK   bool   `json:"registry_compacted"`
	FilesRemoved int    `json:"segment_files_removed"`
	BytesFreed   int64  `json:"bytes_freed,omitempty"`
	GCErrors     int    `json:"gc_errors,omitempty"`
	Error        string `json:"error,omitempty"`
}

func runCompactStreamState(cmd *cobra.Command, args []string) error {
	ctx := cli.GetContext(cmd)
	if ctx == nil {
		return errfmt.Errorf("failed to get context")
	}
	logger := logging.GetLoggerFromProfile(ctx.Profile)

	projectRoot := ProjectRootOrResolve("")
	if projectRoot == emptyValue {
		return errfmt.Errorf("project root not found")
	}

	kinds, err := resolveCompactStreamTargetKinds(cmd, projectRoot, logger)
	if err != nil {
		return err
	}

	results, firstErr := executeCompactStreamStateForKinds(projectRoot, kinds, logger)
	return emitCompactStreamStateResults(cmd, projectRoot, results, logger, firstErr)
}

func resolveCompactStreamTargetKinds(cmd *cobra.Command, projectRoot string, logger logging.Logger) ([]string, error) {
	kind := strings.TrimSpace(wave9OptionalStringFlag(cmd, "kind", logger))
	all := wave9OptionalBoolFlag(cmd, "all", logger)

	if kind == emptyValue && !all {
		return nil, errfmt.Errorf("--kind <kind> or --all is required")
	}
	if kind != emptyValue && all {
		return nil, errfmt.Errorf("--kind and --all are mutually exclusive")
	}
	if all {
		return storagepkg.StreamStorageEnabledKindsList(), nil
	}
	if k, ok := cli.KindCanonicalFromPRERun(cli.KindAnnotKeysSystem, cmd); ok {
		return []string{k}, nil
	}
	resolved, err := objects.ResolveAndValidateKindForProject(projectRoot, kind)
	if err != nil {
		return nil, err
	}
	return []string{resolved}, nil
}

func executeCompactStreamStateForKinds(projectRoot string, kinds []string, logger logging.Logger) ([]compactStreamKindResult, error) {
	results := make([]compactStreamKindResult, 0, len(kinds))
	var firstErr error

	for _, k := range kinds {
		r := compactStreamKindResult{Kind: k}

		if err := storagepkg.CompactStreamRegistryForKind(projectRoot, k); err != nil {
			r.Error = err.Error()
			if firstErr == nil {
				firstErr = errfmt.Newf("compact stream registry for %q", k).Wrap(err)
			}
			results = append(results, r)
			continue
		}
		r.RegistryOK = true

		gc := storagepkg.GCOrphanedStreamSegmentsForKind(projectRoot, k)
		r.FilesRemoved = gc.FilesRemoved
		r.BytesFreed = gc.BytesFreed
		r.GCErrors = gc.Errors

		if gc.FilesRemoved > 0 || gc.Errors > 0 {
			logging.Fluent(logger).Info("Stream segment GC").
				Kind(k).
				Int("files_removed", gc.FilesRemoved).
				Int("bytes_freed", int(gc.BytesFreed)).
				Int("errors", gc.Errors).
				Log()
		}
		results = append(results, r)
	}
	return results, firstErr
}

func emitCompactStreamStateResults(
	cmd *cobra.Command,
	projectRoot string,
	results []compactStreamKindResult,
	logger logging.Logger,
	firstErr error,
) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		output := map[string]any{
			"project_root": projectRoot,
			"results":      results,
		}
		return cli.FormatOutput(cmd, output)
	}

	for _, r := range results {
		if r.Error != emptyValue {
			logging.Fluent(logger).Warn("Stream state compaction failed").
				Kind(r.Kind).
				String("error", r.Error).
				Log()
			continue
		}
		logging.Fluent(logger).Info("Stream state compaction completed").
			Kind(r.Kind).
			Int("segment_files_removed", r.FilesRemoved).
			Int("bytes_freed", int(r.BytesFreed)).
			Log()
	}
	return firstErr
}
