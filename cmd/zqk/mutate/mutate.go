package mutate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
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

	// Table / human output
	statusStr := "COMMITTED"
	switch {
	case dryRun:
		statusStr = "DRY-RUN VALIDATED (NOT COMMITTED)"
	case !receipt.Committed:
		statusStr = "ROLLED BACK"
	}

	fmt.Fprintf(out, "Transaction %s [%s]\n", receipt.TransactionID, statusStr)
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

	return nil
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

	executor := mutation.NewZQLExecutor(nil)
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
	}

	receipt, err := executor.Execute(ctx, program)
	if err != nil {
		return fmt.Errorf("transaction execution failed: %w", err)
	}

	// If connected to storage and not dry-run, persist committed mutations
	if !flags.dryRun && receipt.Committed && proc != nil && proc.Storage() != nil {
		if err := persistCommittedMutations(ctx, proc, engine, receipt); err != nil {
			return fmt.Errorf("mutation persistence failed: %w", err)
		}
	}

	return renderMutateReceipt(cmd, flags.format, flags.dryRun, receipt)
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

func isPermissionDeniedErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "permission denied")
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
			kind := r.TargetKind
			if kind == "" {
				if data, found := engine.Get(ctx, r.TargetID); found {
					if k, ok := data[objects.FieldKeyKind].(string); ok {
						kind = k
					}
				}
			}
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

	for _, r := range receipt.Receipts {
		if r.Status != mutation.ReceiptStatusCommitted {
			continue
		}
		data, ok := engine.Get(ctx, r.TargetID)
		if !ok {
			continue
		}
		kind := r.TargetKind
		if kind == "" {
			if k, ok := data[objects.FieldKeyKind].(string); ok {
				kind = k
			}
		}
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
					delete(data, "created_at")
					delete(data, "created_by")
					delete(data, "updated_at")
					delete(data, "updated_by")
					delete(data, "cas_address")
					delete(data, "hash")
				}

				if err := proc.Storage().Update(ctx, secCtx, r.TargetID, data); err != nil {
					return fmt.Errorf("failed to update node %s: %w", r.TargetID, err)
				}
			} else {
				if err := proc.Storage().Create(ctx, secCtx, data); err != nil {
					if isPermissionDeniedErr(err) {
						return fmt.Errorf("failed to create node %s: %w", r.TargetID, err)
					}
					if updateErr := proc.Storage().Update(ctx, secCtx, r.TargetID, data); updateErr != nil {
						return fmt.Errorf("failed to persist node %s: %w (create error: %v)", r.TargetID, updateErr, err)
					}
				}
			}
		case mutation.ActionRemoveEdge:
			delCtx := proc.WithCLIOperation()
			if err := proc.Storage().Delete(delCtx, secCtx, r.TargetID, false); err != nil {
				return fmt.Errorf("failed to delete node %s: %w", r.TargetID, err)
			}
		}
	}
	return nil
}
