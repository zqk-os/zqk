package object

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objectget"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"github.com/zqk-os/zqk/pkg/objects"
)

// skipObjectGetFieldACL: CLI defaults to system/admin or planner/orchestrator; SpecLoader+SAC on every get
// dominated warm latency (core-backlog). Non-admin/non-orchestrator callers still filter.
func skipObjectGetFieldACL(sec *pkgctx.SecurityContext) bool {
	if sec == nil {
		return false
	}
	if sec.AccountID == pkgctx.SystemAccountID {
		return true
	}
	if slices.Contains(sec.Roles, "admin") {
		return true
	}
	return slices.Contains(sec.Permissions, "access:*")
}

// NewGetCmd creates a new get command
// Generated from command spec - DO NOT EDIT MANUALLY (use spec file as source of truth)
func NewGetCmd() *cobra.Command {
	// Use generated builder from spec
	cmd := bldr_cli_cmd_v1.NewObjectGetCommandBuilder()
	// Add RunE implementation
	cli.BindAsyncProgress(cmd, runGet)
	cmd.Aliases = []string{"show", "view"}
	cmd.Args = cobra.MinimumNArgs(0)
	wave2RegisterFlagCompletion(cmd, "fields", completeGetProjectFields)
	// resolved sidecar (not CAS)
	cmd.Flags().Bool("write-resolved-sidecar", false, "Write hydration overlay to .zqk/resolved/… sidecar (CAS get stays raw when combined with --resolved-sidecar-only)")
	cmd.Flags().Bool("resolved-sidecar-only", false, "After hydrating, write sidecar and emit raw CAS object (no resolved_* in stdout)")
	cmd.Flags().String("kind", "", "Object kind (optional, inferred from ID)")
	return cmd
}

func runGet(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		rawIDs, err := resolveGetTargetIDs(cmd, args, proc)
		if err != nil {
			return err
		}
		if len(rawIDs) > 1 {
			return executeBulkGet(cmd, rawIDs, proc)
		}

		id := rawIDs[0]
		if err := objectget.ValidateLookupID(id); err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}
		viewName, hydration, parseErr := resolveGetViewAndHydration(cmd)
		if parseErr != nil {
			return cli.Guard(cmd).Err(parseErr).Return()
		}

		writeSidecar := wave2OptionalBoolFlag(cmd, "write-resolved-sidecar")
		sidecarOnly := wave2OptionalBoolFlag(cmd, "resolved-sidecar-only")
		if sidecarOnly {
			writeSidecar = true
		}
		// Sidecar write needs an explicit hydrate mode; default lazy when omitted.
		if writeSidecar && hydration == objectget.HydrationUnspecified {
			hydration = objectget.HydrationLazy
		}

		obj, err := readGetObjectWithFallbackAndACL(cmd, proc, id)
		if err != nil {
			return err
		}

		obj, err = applyGetOverlaysAndSidecar(cmd, proc, id, obj, viewName, hydration, writeSidecar, sidecarOnly)
		if err != nil {
			return err
		}

		// Apply view-based field projection to keep the payload focused.
		obj = applyObjectViewProjection(viewName, obj)

		obj, err = applyGetFieldProjection(cmd, obj)
		if err != nil {
			return err
		}

		// Output using format handlers for consistent formatting
		return cli.FormatOutput(cmd, obj)
	})(cmd, args)
}

func resolveGetTargetIDs(cmd *cobra.Command, args []string, proc *cli.Processor) ([]string, error) {
	kindFlag := strings.TrimSpace(wave2OptionalStringFlag(cmd, "kind"))
	if kindFlag != "" {
		if _, err := objects.ResolveAndValidateKindForProject(proc.ProjectRoot(), kindFlag); err != nil {
			return nil, cli.Guard(cmd).Err(err).Return()
		}
	}

	idArgs := stripOptionalGetKindArg(proc.ProjectRoot(), kindFlag, args)
	rawIDs := expandObjectIDArgs(cmd, idArgs)
	// get --file is an ID YAML array
	if cmd.Flags().Changed("file") && !cmd.Flags().Changed("ids") {
		idsFromFlags, err := clipkg.LoadIDsFromFlags(cmd, proc.Logger())
		if err == nil {
			rawIDs = append(rawIDs, clipkg.ExpandCommaSeparatedIDs(idsFromFlags...)...)
		}
	}

	if len(rawIDs) == 0 {
		return nil, cli.Guard(cmd).Require(false, "at least one object ID must be provided").Return()
	}
	return rawIDs, nil
}

func stripOptionalGetKindArg(projectRoot, kindFlag string, args []string) []string {
	if kindFlag != "" || len(args) < 2 {
		return args
	}
	if !strings.Contains(args[0], ",") && !strings.Contains(args[0], "-") {
		if _, err := objects.ResolveAndValidateKindForProject(projectRoot, args[0]); err == nil {
			return args[1:]
		}
		return args
	}
	if len(args) == 2 && !strings.Contains(args[1], ",") && !strings.Contains(args[1], "-") {
		// Backwards compatibility for single get with ID then kind
		if _, err := objects.ResolveAndValidateKindForProject(projectRoot, args[1]); err == nil {
			return args[:1]
		}
	}
	return args
}

func readGetObjectWithFallbackAndACL(cmd *cobra.Command, proc *cli.Processor, id string) (map[string]any, error) {
	logging.FluentEvent(proc.Logger()).Debug("Reading object").
		ObjectID(id).
		Log()

	obj, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), id)
	if err != nil {
		fallback := readStagedDraftCampaignFallback(proc.ProjectRoot(), id)
		if fallback == nil {
			storage.LogObjectReadFailure(proc.Logger(), err, id)
			return nil, cli.Guard(cmd).Err(err).Wrapf("failed to read object: %w").Return()
		}
		obj = fallback
	}

	// BLI-642: field-level permissions — filter to fields the security context can read
	// (skip SpecLoader+SAC for system/admin CLI path — core-backlog).
	if proc.ProjectRoot() != emptyValue && !skipObjectGetFieldACL(proc.SecurityContext()) {
		specsDir := filepath.Join(proc.ProjectRoot(), paths.ProcessInternalObjectSpecsDir)
		loader := objects.NewSpecLoader(specsDir)
		sac := mcp.NewSpecAccessControlFromObjectsLoader(loader)
		if sac != nil {
			obj = sac.FilterObjectFields(obj, proc.SecurityContext(), "read")
		}
	}

	logging.FluentEvent(proc.Logger()).Debug("Object read successfully").
		ObjectID(id).
		Log()
	return obj, nil
}

func readStagedDraftCampaignFallback(projectRoot, id string) map[string]any {
	if projectRoot == emptyValue {
		return nil
	}
	stagedPath := filepath.Join(projectRoot, paths.ProjectDataDir, "state", "staged_drafts.json")
	b, err := fileutil.ReadFile(stagedPath)
	if err != nil {
		return nil
	}
	var drafts map[string]any
	if err := json.Unmarshal(b, &drafts); err != nil {
		return nil
	}
	campaigns, ok := drafts["campaigns"].(map[string]any)
	if !ok {
		return nil
	}
	cData, _ := campaigns[id].(map[string]any)
	return cData
}

func applyGetOverlaysAndSidecar(
	cmd *cobra.Command,
	proc *cli.Processor,
	id string,
	obj map[string]any,
	viewName string,
	hydration objectget.LinkHydration,
	writeSidecar, sidecarOnly bool,
) (map[string]any, error) {
	var rawClone map[string]any
	if writeSidecar {
		rawClone = make(map[string]any, len(obj))
		for k, v := range obj {
			rawClone[k] = v
		}
	}

	applyObjectGetOverlays(proc, obj, viewName, hydration)

	if !writeSidecar {
		return obj, nil
	}
	hydLabel := hydration.String()
	if hydLabel == "" {
		hydLabel = "view:" + viewName
	}
	path, werr := objectget.WriteResolvedSidecar(proc.ProjectRoot(), obj, hydLabel)
	if werr != nil {
		return nil, cli.Guard(cmd).Err(werr).Return()
	}
	logging.FluentEvent(proc.Logger()).Info("Wrote resolved sidecar").
		ObjectID(id).
		String("path", path).
		Log()
	if sidecarOnly {
		return rawClone, nil
	}
	return obj, nil
}

func applyGetFieldProjection(cmd *cobra.Command, obj map[string]any) (map[string]any, error) {
	projectFields, perr := clipkg.FieldsFromCmd(cmd)
	if perr != nil {
		return nil, cli.Guard(cmd).Err(perr).Return()
	}
	if len(projectFields) == 0 {
		return obj, nil
	}
	if len(projectFields) == 1 && strings.Contains(projectFields[0], ".") {
		return resolveGetDotPathProjection(obj, projectFields[0]), nil
	}
	kind := objects.GetString(obj, objects.FieldKeyKind)
	mask := objects.HybridMaskForList(kind, projectFields, "")
	return objects.ProjectMapHybrid(obj, mask), nil
}

func resolveGetDotPathProjection(obj map[string]any, dotPath string) map[string]any {
	curr := any(obj)
	for _, part := range strings.Split(dotPath, ".") {
		m, ok := curr.(map[string]any)
		if !ok {
			return obj
		}
		val, exists := m[part]
		if !exists {
			return obj
		}
		curr = val
	}
	switch v := curr.(type) {
	case map[string]any:
		return v
	case string:
		return map[string]any{"content": v}
	default:
		return map[string]any{"value": curr}
	}
}
