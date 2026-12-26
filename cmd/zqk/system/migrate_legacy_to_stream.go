// migrate_legacy_to_stream.go: migrate legacy YAML objects in .zqk/process/<dir>
// into stream-backed storage so they are not abandoned. Run for each stream-backed
// kind that still has legacy files; optionally remove legacy files after migration.
package system

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/appledouble"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewMigrateLegacyToStreamCmd creates the migrate-legacy-to-stream command.
// Command structure and flags are from .zqk/cli/specs/system/migrate_legacy_to_stream_command.yaml.
func NewMigrateLegacyToStreamCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(clipkg.NewCommandBuilder("migrate").WithShort("Migrate legacy YAML objects into stream-backed storage").Build(), &cobra.Command{Use: "migrate"})
	cli.EnsureCmdAnnotations(cmd)
	cmd.Annotations[cli.AnnotationKeySystemKindValidate] = cli.KindValidateFlagKind
	logging.LogSwallowedError(cmd.MarkFlagRequired("kind"))
	cmd.RunE = runMigrateLegacyToStream
	return cmd
}

type migrateLegacyToStreamResult struct {
	Kind            string   `json:"kind" yaml:"kind"`
	DryRun          bool     `json:"dry_run" yaml:"dry_run"`
	Migrated        int      `json:"migrated" yaml:"migrated"`
	AlreadyInStream int      `json:"already_in_stream" yaml:"already_in_stream"`
	Errors          int      `json:"errors" yaml:"errors"`
	FilesRemoved    int      `json:"files_removed,omitempty" yaml:"files_removed,omitempty"`
	ErrorMessages   []string `json:"error_messages,omitempty" yaml:"error_messages,omitempty"`
}

func runMigrateLegacyToStream(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		rawKind := flagutil.String(cmd, "kind")
		dryRun := flagutil.Bool(cmd, "dry-run")
		removeLegacy := flagutil.Bool(cmd, "remove-legacy")

		projectRoot, err := resolveRequiredProjectRoot(cmd)
		if err != nil {
			return err
		}
		if abs, err := filepath.Abs(projectRoot); err == nil {
			projectRoot = abs
		}

		kind, dirName, err := resolveMigrateLegacyKind(cmd, projectRoot, rawKind)
		if err != nil {
			return err
		}

		_, logger := resolveCommandLogger(cmd, systemProfileHuman)

		kindDir := datacell.CellCASPrimaryDir(projectRoot, dirName)
		if _, err := fileutil.Stat(kindDir); err != nil {
			if fileutil.IsNotExist(err) {
				logging.Fluent(logger).Info("Kind directory does not exist; nothing to migrate").
					Kind(kind).
					String("dir", kindDir).
					Log()
				return outputMigrateLegacyResult(cmd, migrateLegacyToStreamResult{Kind: kind, DryRun: dryRun})
			}
			return errfmt.Newf("kind dir").Wrap(err)
		}

		storage.BuildPathAliasCacheForProject(projectRoot)
		provider := proc.Storage()
		if provider == nil {
			return errfmt.Errorf("storage provider is nil")
		}
		secCtx := proc.SecurityContext()
		if secCtx == nil {
			secCtx = pkgctx.NewSystemSecurityContext()
		}
		ctx := storage.WithSyncCreateForKind(pkgctx.NewSystemContext(), kind)

		result, err := walkMigrateLegacyDir(ctx, secCtx, provider, kind, kindDir, dryRun, removeLegacy, logger)
		if err != nil {
			return errfmt.Newf("walk").Wrap(err)
		}

		logging.Fluent(logger).Info("Migrate legacy to stream complete").
			Kind(kind).
			Bool("dry_run", dryRun).
			Int("migrated", result.Migrated).
			Int("already_in_stream", result.AlreadyInStream).
			Int("errors", result.Errors).
			Int("files_removed", result.FilesRemoved).
			Log()
		return outputMigrateLegacyResult(cmd, result)
	})(cmd, nil)
}

func resolveMigrateLegacyKind(cmd *cobra.Command, projectRoot, rawKind string) (string, string, error) {
	kind := strings.TrimSpace(rawKind)
	if k, ok := cli.KindCanonicalFromPRERun(cli.KindAnnotKeysSystem, cmd); ok {
		kind = k
	} else {
		var err error
		kind, err = objects.ResolveAndValidateKindForProject(projectRoot, kind)
		if err != nil {
			return "", "", err
		}
	}

	if !storage.StreamStorageEnabledForKind(kind) {
		return "", "", errfmt.Errorf("kind %q is not stream-backed; migration only applies to stream-backed kinds", kind)
	}
	dirName := objects.GetDirectoryFromKind(kind)
	if dirName == emptyValue {
		return "", "", errfmt.Errorf("unknown kind: %s", kind)
	}
	return kind, dirName, nil
}

func walkMigrateLegacyDir(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	provider storage.ObjectStorageProvider,
	kind, kindDir string,
	dryRun, removeLegacy bool,
	logger logging.Logger,
) (migrateLegacyToStreamResult, error) {
	result := migrateLegacyToStreamResult{
		Kind:   kind,
		DryRun: dryRun,
	}

	err := filepath.WalkDir(kindDir, func(path string, d fileutil.DirEntry, walkErr error) error {
		if walkErr != nil {
			result.ErrorMessages = append(result.ErrorMessages, path+": "+walkErr.Error())
			result.Errors++
			return nil //nolint:nilerr // error recorded in errorMessages and errCount
		}
		if d.IsDir() || appledouble.SkipPathInTreeWalk(path) || !strings.HasSuffix(strings.ToLower(d.Name()), ".yaml") {
			return nil
		}
		migrateSingleLegacyYAMLFile(ctx, secCtx, provider, kind, path, dryRun, removeLegacy, logger, &result)
		return nil
	})
	return result, err
}

func migrateSingleLegacyYAMLFile(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	provider storage.ObjectStorageProvider,
	kind, path string,
	dryRun, removeLegacy bool,
	logger logging.Logger,
	result *migrateLegacyToStreamResult,
) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		result.ErrorMessages = append(result.ErrorMessages, path+": "+err.Error())
		result.Errors++
		return
	}
	var obj map[string]any
	if err := yaml.Unmarshal(data, &obj); err != nil {
		result.ErrorMessages = append(result.ErrorMessages, path+": unmarshal: "+err.Error())
		result.Errors++
		return
	}
	id := objects.GetString(obj, objects.FieldKeyID)
	if id == emptyValue {
		result.ErrorMessages = append(result.ErrorMessages, path+": missing or invalid id")
		result.Errors++
		return
	}
	obj[objects.FieldKeyKind] = kind

	if dryRun {
		result.Migrated++
		logging.Fluent(logger).Info("Would migrate").
			ObjectID(id).
			Path(path).
			Log()
		return
	}

	createErr := provider.Create(ctx, secCtx, obj)
	if createErr != nil {
		if errors.Is(createErr, storage.ErrObjectExists) || strings.Contains(createErr.Error(), "already exists") {
			result.AlreadyInStream++
			removeLegacyFileIfRequested(path, removeLegacy, result)
			return
		}
		result.ErrorMessages = append(result.ErrorMessages, id+": "+createErr.Error())
		result.Errors++
		return
	}
	result.Migrated++
	removeLegacyFileIfRequested(path, removeLegacy, result)
}

func removeLegacyFileIfRequested(path string, removeLegacy bool, result *migrateLegacyToStreamResult) {
	if !removeLegacy {
		return
	}
	if rmErr := fileutil.Remove(path); rmErr == nil {
		result.FilesRemoved++
	}
}

func outputMigrateLegacyResult(cmd *cobra.Command, r migrateLegacyToStreamResult) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, r)
	default:
		var buf strings.Builder
		fmt.Fprintf(&buf, "kind: %s\n", r.Kind)
		fmt.Fprintf(&buf, "dry_run: %v\n", r.DryRun)
		fmt.Fprintf(&buf, "migrated: %d\n", r.Migrated)
		fmt.Fprintf(&buf, "already_in_stream: %d\n", r.AlreadyInStream)
		fmt.Fprintf(&buf, "errors: %d\n", r.Errors)
		if r.FilesRemoved > 0 {
			fmt.Fprintf(&buf, "files_removed: %d\n", r.FilesRemoved)
		}
		for _, msg := range r.ErrorMessages {
			buf.WriteString("  - " + msg + "\n")
		}
		return cli.WriteOutput(cmd, []byte(buf.String()))
	}
}
