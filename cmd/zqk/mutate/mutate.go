package mutate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/kernelcas/compose"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

// NewMutateCmd creates the top-level 'zqk mutate' command for declarative ZQL transactions.
func NewMutateCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewMutateCommandBuilder(), &cobra.Command{
		RunE: runMutate,
	})
	cmd.Flags().Bool("break-glass", false, "Elevated break-glass execution for emergency overrides")
	cmd.Flags().String("break-glass-reason", "", "Mandatory justification reason when --break-glass is armed (min 10 characters)")
	// Issue #1916: require storage and session so root middleware initializes Storage + SecurityContext
	// (.zqk/credentials) and enforces the exact same RBAC permission checks as 'zqk object update/create/delete'.
	cli.RequireStorage(cmd, true)
	cli.RequireSession(cmd, true)
	cli.BindAsyncProgress(cmd, runMutate)
	return cmd
}

type mutateFlags struct {
	filePath         string
	dryRun           bool
	format           string
	breakGlass       bool
	breakGlassReason string
}

func parseMutateFlags(cmd *cobra.Command) (mutateFlags, error) {
	var fb clipkg.FlagBag
	f := mutateFlags{
		filePath:         fb.String(cmd, "file"),
		dryRun:           fb.Bool(cmd, "dry-run"),
		format:           fb.String(cmd, "format"),
		breakGlass:       fb.Bool(cmd, "break-glass"),
		breakGlassReason: fb.String(cmd, "break-glass-reason"),
	}
	if err := fb.Err(); err != nil {
		return f, err
	}
	return f, nil
}

func readMutateScriptFromStdin(cmd *cobra.Command) (string, error) {
	b, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return "", fmt.Errorf("failed to read mutation script from stdin: %w", err)
	}
	return string(b), nil
}

func readMutateScript(cmd *cobra.Command, filePath string, args []string) (string, error) {
	switch {
	case filePath == "-":
		return readMutateScriptFromStdin(cmd)
	case filePath != "":
		data, err := fileutil.ReadFile(filePath)
		if err != nil {
			return "", fmt.Errorf("failed to read mutation script file: %w", err)
		}
		return string(data), nil
	case len(args) > 0 && args[0] == "-":
		return readMutateScriptFromStdin(cmd)
	case len(args) > 0:
		return args[0], nil
	default:
		return "", fmt.Errorf("mutation script required as argument or via --file")
	}
}

func renderMutateReceipt(cmd *cobra.Command, format string, dryRun bool, receipt *mutation.ZQLExecutionReceipt) error {
	out := cmd.OutOrStdout()
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(receipt)
	case "yaml":
		data, err := yaml.Marshal(receipt)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	}

	fmt.Fprintf(out, "Transaction %s [%s]\n", receipt.TransactionID, receiptDisposition(dryRun, receipt))
	fmt.Fprintf(out, "Isolation: %s | Total Mutations: %d\n", receipt.IsolationLevel, len(receipt.Receipts))
	fmt.Fprintln(out, strings.Repeat("-", 60))

	for _, r := range receipt.Receipts {
		errPart := ""
		if r.Error != "" {
			errPart = fmt.Sprintf(" (error: %s)", r.Error)
		}
		fmt.Fprintf(out, "[%d] %s %s [%s] -> %s%s\n",
			r.Index, r.Action, r.TargetKind, r.TargetID, r.Status, errPart)
	}

	if len(receipt.StagedDrafts) > 0 {
		fmt.Fprintf(out, "%d object(s) staged on the draft plane: readable with 'object get', but not shown by object list, count or query until promoted:\n", len(receipt.StagedDrafts))
		for _, d := range receipt.StagedDrafts {
			fmt.Fprintf(out, "  %s\n", d.PromoteCommand)
		}
	}
	return nil
}

// receiptDisposition never reports COMMITTED for a transaction that left objects on the draft plane.
func receiptDisposition(dryRun bool, receipt *mutation.ZQLExecutionReceipt) string {
	switch {
	case dryRun:
		return "DRY-RUN VALIDATED (NOT COMMITTED)"
	case !receipt.Committed:
		return "ROLLED BACK"
	case len(receipt.StagedDrafts) == 0:
		return "COMMITTED"
	case len(receipt.StagedDrafts) == countNodeWrites(receipt):
		return "STAGED AS DRAFTS"
	default:
		return "PARTIALLY STAGED AS DRAFTS"
	}
}

func countNodeWrites(receipt *mutation.ZQLExecutionReceipt) int {
	n := 0
	for _, r := range receipt.Receipts {
		if r.Action == mutation.ActionCreateNode || r.Action == mutation.ActionUpdateNode {
			n++
		}
	}
	return n
}

// requestsDraftPlane is true when a create names a lifecycle-preliminary status (e.g. conceptual),
// which keeps the object on the draft plane.
func requestsDraftPlane(kind string, fields map[string]any) bool {
	status := objects.GetString(fields, objects.FieldKeyStatus)
	return status != "" && objects.GetGlobalStatusChecker().IsPreliminary(kind, status)
}

// mintQualityGate applies the `zqk new` mint checks to every ZQL create_node: universal
// quality on all creates, plus the hierarchical-parent rule on backlog items crossing CAS.
func mintQualityGate(ctx context.Context, kind string, fields map[string]any) error {
	obj := maps.Clone(fields)
	if obj == nil {
		obj = map[string]any{}
	}
	obj[objects.FieldKeyKind] = kind
	objects.CoerceMutationFields(kind, obj)
	if err := unknownFieldError(kind, obj); err != nil {
		return err
	}
	crossesCAS := !requestsDraftPlane(kind, obj)
	if err := validation.ValidateMintQuality(ctx, kind, obj, crossesCAS); err != nil {
		return err
	}
	if crossesCAS && kind == objects.KindBacklogItem &&
		len(objects.AppendRefList(obj[objects.FieldKeyRequirementRefs], obj[objects.FieldKeyGoalRefs])) == 0 {
		return errors.New("backlog_item crossing CAS requires a hierarchical parent: set requirement_refs or goal_refs (GH#963)")
	}
	return nil
}

// unknownFieldError applies the promote-time refuse_unknown_fields rule before anything is written.
func unknownFieldError(kind string, obj map[string]any) error {
	violations := compose.UnknownFieldErrors(kind, obj)
	if len(violations) == 0 {
		return nil
	}
	fields := make([]string, 0, len(violations))
	for _, v := range violations {
		fields = append(fields, v.Field)
	}
	slices.Sort(fields)
	return &mutation.UnknownFieldError{Kind: kind, Fields: fields}
}

// createContext crosses the CAS membrane like `zqk new --cas` (advance past a preliminary origin,
// enforce schema required fields) unless the create explicitly asked for a preliminary status.
func createContext(ctx context.Context, kind string, data map[string]any) context.Context {
	if requestsDraftPlane(kind, data) {
		return ctx
	}
	return pkgctx.WithStrictCASRequiredFields(pkgctx.WithPromoteOnCreate(ctx))
}

func receiptKind(r mutation.DiagnosticReceipt, data map[string]any) string {
	if r.TargetKind != "" {
		return r.TargetKind
	}
	return objects.GetString(data, objects.FieldKeyKind)
}

func engineReceiptKind(ctx context.Context, engine *mutation.TransactionEngine, r mutation.DiagnosticReceipt) string {
	if r.TargetKind != "" {
		return r.TargetKind
	}
	data, found := engine.Get(ctx, r.TargetID)
	if !found {
		return ""
	}
	return receiptKind(r, data)
}

func runMutate(cmd *cobra.Command, args []string) error {
	flags, err := parseMutateFlags(cmd)
	if err != nil {
		return err
	}

	ctx := cmd.Context()
	if flags.breakGlass {
		trimmedReason := strings.TrimSpace(flags.breakGlassReason)
		if trimmedReason == "" {
			return fmt.Errorf("--break-glass requires explicit non-empty justification via --break-glass-reason")
		}
		if len(trimmedReason) < 10 {
			return fmt.Errorf("--break-glass justification reason too short (%d chars, min 10 required)", len(trimmedReason))
		}
		ctx = pkgctx.WithLifecycleBreakGlass(ctx, trimmedReason)
	}

	scriptStr, err := readMutateScript(cmd, flags.filePath, args)
	if err != nil {
		return err
	}

	program, err := mutation.ParseZQL(scriptStr)
	if err != nil {
		return fmt.Errorf("ZQL syntax error: %w", err)
	}

	// If dry-run requested, force dry_run isolation
	if flags.dryRun {
		program.ApplyDryRunIsolation()
	}

	executor := mutation.NewZQLExecutor(nil).WithCreateGate(mintQualityGate)
	engine := executor.Engine()

	var proc *cli.Processor
	if p, procErr := cli.NewProcessor(cmd); procErr == nil && p.Storage() != nil {
		proc = p
		executor.WithObjectResolver(func(ctx context.Context, id string) (map[string]any, bool, error) {
			if data, ok := engine.Get(ctx, id); ok {
				return data, true, nil
			}
			obj, err := proc.Storage().Read(ctx, proc.SecurityContext(), id)
			if err == nil && obj != nil {
				return obj, true, nil
			}
			return nil, false, nil
		})
		executor.WithMatchResolver(newStorageMatchResolver(proc, engine))
		executor.WithPromotePlanner(newStoragePromotePlanner(proc))
		if hasInitializedKernelSpecs(proc.ProjectRoot()) {
			executor.WithDryRunGate(newDryRunStorageGate(proc))
		}
	}

	receipt, err := executor.Execute(ctx, program)
	if err != nil {
		return fmt.Errorf("transaction execution failed: %w", err)
	}

	isDryRun := flags.dryRun || receipt.IsolationLevel == mutation.IsolationDryRun

	// If connected to storage and not dry-run, persist committed mutations
	if !isDryRun && receipt.Committed && proc != nil && proc.Storage() != nil {
		if err := persistCommittedMutations(ctx, proc, engine, receipt); err != nil {
			return fmt.Errorf("mutation persistence failed: %w", err)
		}
		markStagedDrafts(ctx, proc, receipt)
	}

	return renderMutateReceipt(cmd, flags.format, isDryRun, receipt)
}

type permissionChecker interface {
	CheckPermission(secCtx *pkgctx.SecurityContext, operation string, kind string) error
}

func resolvePermissionChecker(p storage.ObjectStorageProvider) permissionChecker {
	if p == nil {
		return nil
	}
	if checker, ok := p.(permissionChecker); ok {
		return checker
	}
	if u, ok := p.(storage.UnderlyingObjectStorageProvider); ok {
		if inner := u.UnderlyingObjectStorageProvider(); inner != nil && inner != p {
			if checker := resolvePermissionChecker(inner); checker != nil {
				return checker
			}
		}
	}
	if fs := storage.UnwrapToFileObjectStorage(p); fs != nil {
		return fs
	}
	return nil
}

func hasInitializedKernelSpecs(root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	return fileutil.Exists(filepath.Join(root, paths.ProjectDataDir)) &&
		fileutil.Exists(paths.ObjectSpecsDir(root))
}

func resolveDryRunMutationValidator(p storage.ObjectStorageProvider) storage.DryRunMutationValidator {
	if p == nil {
		return nil
	}
	if v, ok := p.(storage.DryRunMutationValidator); ok {
		return v
	}
	if u, ok := p.(storage.UnderlyingObjectStorageProvider); ok {
		if inner := u.UnderlyingObjectStorageProvider(); inner != nil && inner != p {
			if v := resolveDryRunMutationValidator(inner); v != nil {
				return v
			}
		}
	}
	if fs := storage.UnwrapToFileObjectStorage(p); fs != nil {
		return fs
	}
	return nil
}

func readForDryRun(ctx context.Context, proc *cli.Processor, secCtx *pkgctx.SecurityContext, overlay *storage.DryRunOverlay, id string) (map[string]any, error) {
	if overlay != nil {
		if overlay.Deleted[id] {
			return nil, storage.ErrObjectNotFound
		}
		if obj, ok := overlay.Objects[id]; ok {
			return obj, nil
		}
	}
	return proc.Storage().Read(ctx, secCtx, id)
}

func newDryRunStorageGate(proc *cli.Processor) mutation.DryRunGate {
	overlay := storage.NewDryRunOverlay()
	validator := resolveDryRunMutationValidator(proc.Storage())
	checker := resolvePermissionChecker(proc.Storage())

	return func(ctx context.Context, mut *mutation.Mutation) error {
		if mut == nil {
			return nil
		}
		secCtx := proc.SecurityContext()
		if secCtx == nil {
			return fmt.Errorf("permission denied: missing security context for mutation validation")
		}
		dryCtx := storage.WithDryRunOverlay(ctx, overlay)

		switch mut.Action {
		case mutation.ActionCreateNode, mutation.ActionUpdateNode:
			if checker != nil {
				if err := checker.CheckPermission(secCtx, "write", mut.TargetKind); err != nil {
					return fmt.Errorf("permission denied for write on %s (%s): %w", mut.TargetKind, mut.TargetID, err)
				}
			}
			if validator == nil {
				return nil
			}
			data := maps.Clone(mut.Fields)
			if data == nil {
				data = map[string]any{}
			}
			if mut.TargetKind != "" {
				data[objects.FieldKeyKind] = mut.TargetKind
			}
			if mut.TargetID != "" {
				data[objects.FieldKeyID] = mut.TargetID
			}
			normalizeTimestampFieldsForPersistence(data)
			kind := objects.GetString(data, objects.FieldKeyKind)

			if mut.TargetID != "" {
				if existing, readErr := readForDryRun(dryCtx, proc, secCtx, overlay, mut.TargetID); readErr == nil && existing != nil {
					for k, v := range mut.AppendFields {
						data[k] = mutation.MergeAppendRefs(existing[k], v)
					}
					for k, v := range mut.RemoveFields {
						data[k] = mutation.MergeRemoveRefs(existing[k], v)
					}
					for _, cf := range mut.ClearFields {
						delete(data, cf)
					}
					if !pkgctx.IsLifecycleBreakGlass(dryCtx) {
						for _, field := range []string{"created_at", "created_by", "updated_at", "updated_by", "cas_address", "hash"} {
							delete(data, field)
						}
					}
					if err := validator.DryRunValidateUpdate(dryCtx, secCtx, mut.TargetID, data); err != nil {
						return fmt.Errorf("failed to update node %s: %w", mut.TargetID, err)
					}
					updated := maps.Clone(existing)
					for k, v := range data {
						updated[k] = v
					}
					for _, cf := range mut.ClearFields {
						delete(updated, cf)
					}
					overlay.Objects[mut.TargetID] = updated
					return nil
				}
			}
			if err := validator.DryRunValidateCreate(createContext(dryCtx, kind, data), secCtx, data); err != nil {
				return fmt.Errorf("failed to create node %s: %w", mut.TargetID, err)
			}
			if mut.TargetID != "" {
				overlay.Objects[mut.TargetID] = maps.Clone(data)
			}
			return nil

		case mutation.ActionRemoveEdge:
			if checker != nil {
				if err := checker.CheckPermission(secCtx, "delete", mut.TargetKind); err != nil {
					return fmt.Errorf("permission denied for delete on %s (%s): %w", mut.TargetKind, mut.TargetID, err)
				}
			}
			if validator == nil {
				return nil
			}
			delCtx := storage.WithDryRunOverlay(proc.WithCLIOperation(), overlay)
			if err := validator.DryRunValidateDelete(delCtx, secCtx, mut.TargetID, false); err != nil {
				return fmt.Errorf("failed to delete node %s: %w", mut.TargetID, err)
			}
			return nil
		}
		return nil
	}
}

func normalizeTimestampFieldsForPersistence(data map[string]any) {
	for k, v := range data {
		switch tv := v.(type) {
		case time.Time:
			data[k] = tv.UTC().Format(time.RFC3339)
		case *time.Time:
			if tv != nil {
				data[k] = tv.UTC().Format(time.RFC3339)
			}
		}
	}
}

func isObjectExistsErr(err error) bool {
	return errors.Is(err, storage.ErrObjectExists) || (err != nil && strings.Contains(err.Error(), "already exists"))
}

// markStagedDrafts relabels committed node writes that storage kept on the draft plane.
func markStagedDrafts(ctx context.Context, proc *cli.Processor, receipt *mutation.ZQLExecutionReceipt) {
	root := proc.ProjectRoot()
	for i := range receipt.Receipts {
		r := &receipt.Receipts[i]
		if r.Status != mutation.ReceiptStatusCommitted || r.TargetID == "" ||
			(r.Action != mutation.ActionCreateNode && r.Action != mutation.ActionUpdateNode) {
			continue
		}
		obj, readErr := proc.Storage().Read(ctx, proc.SecurityContext(), r.TargetID)
		if readErr != nil {
			logging.LogSwallowedError(readErr)
		}
		kind := receiptKind(*r, obj)
		if !storage.IsDraftPlaneOnly(root, kind, r.TargetID) {
			continue
		}
		r.Status = mutation.ReceiptStatusStagedDraft
		receipt.StagedDrafts = append(receipt.StagedDrafts, mutation.StagedDraft{
			ID:             r.TargetID,
			Kind:           kind,
			Status:         objects.GetString(obj, objects.FieldKeyStatus),
			PromoteCommand: paths.CLIUsage("object", "promote", r.TargetID),
		})
	}
}

func persistCommittedMutations(ctx context.Context, proc *cli.Processor, engine *mutation.TransactionEngine, receipt *mutation.ZQLExecutionReceipt) error {
	secCtx := proc.SecurityContext()
	if secCtx == nil {
		return fmt.Errorf("permission denied: missing security context for mutation persistence")
	}

	// Preflight RBAC check across every committed mutation before writing any object,
	// preventing partial persistence if a later statement in the transaction is unauthorized.
	if checker := resolvePermissionChecker(proc.Storage()); checker != nil {
		for _, r := range receipt.Receipts {
			if r.Status != mutation.ReceiptStatusCommitted {
				continue
			}
			kind := engineReceiptKind(ctx, engine, r)
			var op string
			switch r.Action {
			case mutation.ActionCreateNode, mutation.ActionUpdateNode:
				op = "write"
			case mutation.ActionRemoveEdge:
				op = "delete"
			default:
				continue
			}
			if err := checker.CheckPermission(secCtx, op, kind); err != nil {
				return fmt.Errorf("permission denied for %s on %s (%s): %w", op, kind, r.TargetID, err)
			}
		}
	}

	var persisted []string
	for _, r := range receipt.Receipts {
		if r.Status != mutation.ReceiptStatusCommitted {
			continue
		}
		var data map[string]any
		if r.StatusTransition != "" && len(r.AppliedFields) > 0 {
			data = maps.Clone(r.AppliedFields)
			for _, cf := range r.ClearFields {
				data[cf] = nil
			}
		} else {
			var ok bool
			data, ok = engine.Get(ctx, r.TargetID)
			if !ok {
				continue
			}
		}
		if err := persistReceipt(ctx, proc, secCtx, r, data); err != nil {
			if len(persisted) > 0 {
				return fmt.Errorf("%w (already persisted before the failure, not rolled back: %s)", err, strings.Join(persisted, ", "))
			}
			return err
		}
		persisted = append(persisted, r.TargetID)
	}
	return nil
}

func persistReceipt(ctx context.Context, proc *cli.Processor, secCtx *pkgctx.SecurityContext, r mutation.DiagnosticReceipt, data map[string]any) error {
	kind := receiptKind(r, data)
	if kind != "" {
		data[objects.FieldKeyKind] = kind
	}
	if r.TargetID != "" {
		data[objects.FieldKeyID] = r.TargetID
	}
	normalizeTimestampFieldsForPersistence(data)

	switch r.Action {
	case mutation.ActionCreateNode, mutation.ActionUpdateNode:
		existing, readErr := proc.Storage().Read(ctx, secCtx, r.TargetID)
		if readErr == nil && existing != nil {
			// For updates to existing objects, updates map should only contain the updated domain fields.
			// System provenance fields (created_at, created_by, updated_at, updated_by, cas_address, hash)
			// are system-computed by Storage().Update() and must NOT be injected manually unless
			// break-glass is explicitly armed with custom fields.
			if !pkgctx.IsLifecycleBreakGlass(ctx) {
				for _, field := range []string{"created_at", "created_by", "updated_at", "updated_by", "cas_address", "hash"} {
					delete(data, field)
				}
			}
			if err := proc.Storage().Update(ctx, secCtx, r.TargetID, data); err != nil {
				return fmt.Errorf("failed to update node %s: %w", r.TargetID, err)
			}
			return nil
		}
		err := proc.Storage().Create(createContext(ctx, kind, data), secCtx, data)
		if err == nil {
			return nil
		}
		if !isObjectExistsErr(err) {
			return fmt.Errorf("failed to create node %s: %w", r.TargetID, err)
		}
		if updateErr := proc.Storage().Update(ctx, secCtx, r.TargetID, data); updateErr != nil {
			return fmt.Errorf("failed to persist node %s: %w (create error: %v)", r.TargetID, updateErr, err)
		}
	case mutation.ActionRemoveEdge:
		delCtx := proc.WithCLIOperation()
		if err := proc.Storage().Delete(delCtx, secCtx, r.TargetID, false); err != nil {
			return fmt.Errorf("failed to delete node %s: %w", r.TargetID, err)
		}
	}
	return nil
}

func newStorageMatchResolver(proc *cli.Processor, engine *mutation.TransactionEngine) mutation.MatchResolver {
	return func(ctx context.Context, matchWhere, targetVar string) ([]mutation.MatchTarget, error) {
		ast, targetKinds, err := mutation.PrepareMatchQuery(matchWhere, targetVar)
		if err != nil {
			return nil, err
		}

		allKinds := targetKinds
		if len(allKinds) == 0 {
			reg := objects.GetGlobalFieldRegistry()
			if loadErr := reg.LoadFields(); loadErr != nil {
				logging.LogSwallowedError(loadErr)
			}
			if kinds, kErr := reg.GetAllKinds(); kErr == nil {
				allKinds = kinds
			}
		}

		idx := traversal.LoadPersistedQueryIndex(traversal.PersistedQueryIndexRequest{
			ProjectRoot: proc.ResolvedProjectRoot(),
			Source:      proc.Storage(),
			Context:     proc.OperationContext(),
			Security:    proc.SecurityContext(),
			Storage:     proc.StorageContext(),
			AllKinds:    allKinds,
			Kinds:       targetKinds,
		})
		for _, obj := range engine.Snapshot(ctx) {
			id := objects.GetString(obj, objects.FieldKeyID)
			kind := objects.GetString(obj, objects.FieldKeyKind)
			if id != "" {
				traversal.AddQueryObject(idx, kind, obj)
				traversal.AddQueryObjectEdges(idx, id, obj)
			}
		}

		targets, err := mutation.ExecuteMatchQuery(ctx, idx, ast)
		if err != nil {
			return nil, err
		}
		for i := range targets {
			if targets[i].Kind == "" {
				targets[i].Kind = storage.InferKindFromID(targets[i].ID)
			}
		}
		return targets, nil
	}
}

func newStoragePromotePlanner(proc *cli.Processor) mutation.PromotePlanner {
	return func(ctx context.Context, kind, id, currentStatus, targetStatus string, _ map[string]any) ([]mutation.PromoteHop, error) {
		if existing, err := proc.Storage().Read(ctx, proc.SecurityContext(), id); err == nil && existing != nil {
			return object.PlanPromoteHopsForZQL(ctx, proc, id, targetStatus)
		}
		return mutation.DefaultPlanPromoteHops(kind, id, currentStatus, targetStatus)
	}
}
