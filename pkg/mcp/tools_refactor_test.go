package mcp

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/refactor"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	refactorTestCalcSrc = "package calc\n\nfunc ComputeValue(n int) int { return n * 2 }\n\nfunc Helper() int { return ComputeValue(3) }\n"
	refactorTestMainSrc = "package main\n\nimport \"example.com/sample/calc\"\n\nfunc main() { _ = calc.ComputeValue(21) }\n"
	refactorTestExtra   = "package calc\n\nfunc Existing() int { return 1 }\n"
)

func seedRefactorRepo(t *testing.T, root string) {
	t.Helper()
	files := map[string]string{
		"go.mod":        "module example.com/sample\n\ngo 1.24\n",
		"calc/calc.go":  refactorTestCalcSrc,
		"calc/extra.go": refactorTestExtra,
		"app/main.go":   refactorTestMainSrc,
	}
	for rel, content := range files {
		full := filepath.Join(root, rel)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	}
}

func readRepoFile(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := fileutil.ReadFile(filepath.Join(root, rel))
	require.NoError(t, err)
	return string(b)
}

func TestRefactorTools_RegisteredInKernelProfileNotMinimal(t *testing.T) {
	s, dir := newInitializedProfileTestServer(t, ToolProfileKernel, nil)
	require.NotEmpty(t, dir)
	for _, suffix := range []string{refactorToolRename, refactorToolMove, refactorToolImpact} {
		name := GetToolName(suffix)
		tool, ok := s.tools[name]
		require.True(t, ok, "expected native tool %s", name)
		require.NotNil(t, tool.Handler, "%s must carry an in-process handler", name)
		assert.False(t, IsToolAllowedInProfile(name, ToolProfileMinimal), "%s must stay out of the lean minimal profile", name)
	}
	for _, suffix := range []string{refactorToolRename, refactorToolMove} {
		schema := s.tools[GetToolName(suffix)].InputSchema.(map[string]any)
		apply := schema["properties"].(map[string]any)[refactorArgApply].(map[string]any)
		assert.Equal(t, false, apply["default"], "%s apply must default to false (dry-run)", suffix)
	}
}

func TestRefactorRename_DryRunDefaultThenApply(t *testing.T) {
	s, root := newInitializedProfileTestServer(t, ToolProfileKernel, nil)
	seedRefactorRepo(t, root)

	res, err := HandleRefactorRename(context.Background(), s, map[string]any{
		refactorArgSymbol: "ComputeValue", refactorArgNewName: "Doubled",
	})
	require.NoError(t, err)
	plan := res.(*refactor.Plan)
	assert.True(t, plan.DryRun)
	assert.False(t, plan.Applied)
	assert.NotEmpty(t, plan.Changes)
	assert.Equal(t, refactorTestMainSrc, readRepoFile(t, root, "app/main.go"), "dry-run must not write")

	// Non-boolean apply values are fail-safe (treated as dry-run).
	_, err = HandleRefactorRename(context.Background(), s, map[string]any{
		refactorArgSymbol: "ComputeValue", refactorArgNewName: "Doubled", refactorArgApply: "true",
	})
	require.NoError(t, err)
	assert.Equal(t, refactorTestMainSrc, readRepoFile(t, root, "app/main.go"))

	res, err = HandleRefactorRename(context.Background(), s, map[string]any{
		refactorArgSymbol: "ComputeValue", refactorArgNewName: "Doubled", refactorArgApply: true,
	})
	require.NoError(t, err)
	assert.True(t, res.(*refactor.Plan).Applied)
	assert.Contains(t, readRepoFile(t, root, "app/main.go"), "calc.Doubled(21)")
}

func TestRefactorMove_DryRunAndApply(t *testing.T) {
	s, root := newInitializedProfileTestServer(t, ToolProfileKernel, nil)
	seedRefactorRepo(t, root)
	args := map[string]any{
		refactorArgSymbol: "Helper", refactorArgFromFile: "calc/calc.go", refactorArgToFile: "calc/extra.go",
	}
	_, err := HandleRefactorMove(context.Background(), s, args)
	require.NoError(t, err)
	assert.Equal(t, refactorTestExtra, readRepoFile(t, root, "calc/extra.go"))

	args[refactorArgApply] = true
	_, err = HandleRefactorMove(context.Background(), s, args)
	require.NoError(t, err)
	assert.Contains(t, readRepoFile(t, root, "calc/extra.go"), "func Helper()")
}

func TestImpact_ReportsBlastRadius(t *testing.T) {
	s, root := newInitializedProfileTestServer(t, ToolProfileKernel, nil)
	seedRefactorRepo(t, root)
	res, err := HandleImpact(context.Background(), s, map[string]any{refactorArgSymbol: "ComputeValue"})
	require.NoError(t, err)
	impact := res.(*refactor.ImpactResult)
	assert.Len(t, impact.Declarations, 1)
	assert.GreaterOrEqual(t, len(impact.References), 2)
}

func TestRefactorTools_AdversarialInputs(t *testing.T) {
	s, root := newInitializedProfileTestServer(t, ToolProfileKernel, nil)
	seedRefactorRepo(t, root)
	ctx := context.Background()

	_, err := HandleRefactorRename(ctx, s, map[string]any{refactorArgNewName: "X"})
	var elicit *ElicitationError
	require.True(t, errors.As(err, &elicit), "missing symbol must elicit, got %v", err)

	_, err = HandleRefactorRename(ctx, s, map[string]any{refactorArgSymbol: "ComputeValue"})
	require.True(t, errors.As(err, &elicit), "missing new_name must elicit, got %v", err)

	_, err = HandleRefactorMove(ctx, s, map[string]any{refactorArgSymbol: "Helper"})
	require.True(t, errors.As(err, &elicit), "missing files must elicit, got %v", err)

	_, err = HandleImpact(ctx, s, map[string]any{refactorArgSymbol: " "})
	require.True(t, errors.As(err, &elicit), "blank symbol must elicit, got %v", err)

	_, err = HandleImpact(ctx, s, map[string]any{refactorArgSymbol: "ComputeValue", refactorArgDir: "../.."})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "escapes project root"), "dir traversal must be rejected: %v", err)

	_, err = HandleRefactorRename(ctx, s, map[string]any{
		refactorArgSymbol: "NoSuchSymbol", refactorArgNewName: "X", refactorArgApply: true,
	})
	var re *refactor.RefactorError
	require.True(t, errors.As(err, &re))
	assert.Equal(t, refactor.CodeRenameNoMatch, re.Code)
	assert.Equal(t, refactorTestCalcSrc, readRepoFile(t, root, "calc/calc.go"))
}

func TestRegisterExecutableCommands_DoesNotClobberNativeTools(t *testing.T) {
	s := NewServer()
	RegisterRefactorTools(s)
	root := &cobra.Command{Use: "zqk"}
	impact := &cobra.Command{Use: "impact", RunE: func(*cobra.Command, []string) error { return nil }}
	root.AddCommand(impact)

	registerExecutableCommands(s, DiscoverCLICommands(root))

	tool, ok := s.tools[GetToolName(refactorToolImpact)]
	require.True(t, ok)
	assert.NotNil(t, tool.Handler, "CLI-derived registration must not overwrite native impact handler")
	assert.Equal(t, refactorDescImpact, tool.Description)
}
