package mcp

import (
	"context"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/mutation"
)

// HandleQueryZPARQL handles declarative ZPARQL query tool execution.
func HandleQueryZPARQL(ctx context.Context, s *Server, args map[string]any) (any, error) {
	return executeZPARQLQueryTool(ctx, s, args, false)
}

// HandleMutateZQL handles declarative ZQL mutation tool execution.
func HandleMutateZQL(ctx context.Context, s *Server, args map[string]any) (any, error) {
	scriptStr, ok := args["script"].(string)
	if !ok || scriptStr == "" {
		return nil, NewElicitationError(
			"Missing required parameter: script",
			[]ElicitationParam{
				ElicitParamWithExample(
					"script",
					"The ZQL mutation script to execute (e.g., BEGIN; LET $p = UPSERT priority_plan { title: 'New Plan', priority_tier: 'P1', status: 'in_progress' }; COMMIT;)",
					"string",
					true,
					"BEGIN; LET $p = UPSERT priority_plan { title: 'New Plan', priority_tier: 'P1', status: 'in_progress' }; COMMIT;",
				),
			},
		)
	}

	dryRun := false
	if dr, ok := args["dry_run"].(bool); ok {
		dryRun = dr
	}

	program, err := mutation.ParseZQL(scriptStr)
	if err != nil {
		return map[string]any{
			"error":  err.Error(),
			"script": scriptStr,
		}, err
	}

	if dryRun {
		program.ApplyDryRunIsolation()
	}

	if secCtx := s.effectiveSecurityContext(ctx); secCtx != nil {
		if !hasAnyWritePermission(secCtx) {
			return nil, NewPermissionDeniedError("mutate_zql", "write operation requires write permissions (write:* or write:<kind>)")
		}
		ctx = pkgctx.WithSecurityContext(ctx, secCtx)
	}

	executor := mutation.NewZQLExecutor(nil)

	receipt, err := executor.Execute(ctx, program)
	if err != nil {
		return map[string]any{
			"error":   err.Error(),
			"receipt": receipt,
		}, err
	}

	return receipt, nil
}
