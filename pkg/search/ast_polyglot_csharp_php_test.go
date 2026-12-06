package search

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPolyglotAST_CSharpSymbols(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	csPath := filepath.Join(dir, "KernelService.cs")
	src := `using System;
using System.Threading.Tasks;

namespace Zqk.Runtime
{
    // Interface declaration
    public interface IKernelRunner
    {
        Task<bool> ExecuteAsync(string id);
    }

    /*
     * Block comment ignored:
     * public class CommentedOut {}
     */
    [Serializable]
    public sealed class KernelService : IKernelRunner
    {
        public async Task<bool> ExecuteAsync(string id)
        {
            if (string.IsNullOrEmpty(id))
            {
                return false;
            }
            return true;
        }

        private static int ComputeScore<T>(T input)
        {
            return 42;
        }
    }

    public readonly record struct MetricPoint(string Name, double Value);

    public record PlanSnapshot(string Id);

    public enum LifecycleState
    {
        Draft,
        Active
    }
}
`
	require.NoError(t, fileutil.WriteFile(csPath, []byte(src), 0o600))

	eng := NewEngine(dir)
	res, err := eng.Search(t.Context(), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byName := make(map[string]Match)
	for _, m := range res.Matches {
		byName[m.SymbolName] = m
	}

	assert.Equal(t, "interface", byName["IKernelRunner"].SymbolKind)
	assert.Equal(t, "class", byName["KernelService"].SymbolKind)
	assert.Equal(t, "method", byName["ExecuteAsync"].SymbolKind)
	assert.Equal(t, "KernelService", byName["ExecuteAsync"].Receiver)
	assert.Equal(t, "method", byName["ComputeScore"].SymbolKind)
	assert.Equal(t, "KernelService", byName["ComputeScore"].Receiver)
	assert.Equal(t, "struct", byName["MetricPoint"].SymbolKind)
	assert.Equal(t, "class", byName["PlanSnapshot"].SymbolKind)
	assert.Equal(t, "enum", byName["LifecycleState"].SymbolKind)
	assert.NotContains(t, byName, "CommentedOut")

	// Verify receiver filter works for C# methods
	recvRes, err := eng.Search(t.Context(), SearchOptions{Mode: ModeAST, ASTKind: "method", ASTReceiver: "KernelService"})
	require.NoError(t, err)
	assert.Len(t, recvRes.Matches, 2)
}

func TestPolyglotAST_PHPSymbols(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	phpPath := filepath.Join(dir, "KernelAdapter.php")
	src := `<?php

declare(strict_types=1);

# Single-line hash comment: class IgnoredHash {}
/*
 * Multi-line block comment:
 * function ignoredBlock() {}
 */

interface Evaluatable
{
    public function evaluate(array $ctx): bool;
}

trait Auditable
{
    protected function recordAudit(string $event): void
    {
    }
}

enum Status: string
{
    case Open = 'open';
}

final class KernelAdapter implements Evaluatable
{
    public function evaluate(array $ctx): bool
    {
        return true;
    }

    public static function &sharedInstance(): self
    {
        return new self();
    }
}

function bootstrapKernel(string $root): void
{
}
`
	require.NoError(t, fileutil.WriteFile(phpPath, []byte(src), 0o600))

	eng := NewEngine(dir)
	res, err := eng.Search(t.Context(), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byName := make(map[string]Match)
	for _, m := range res.Matches {
		byName[m.SymbolName] = m
	}

	assert.Equal(t, "interface", byName["Evaluatable"].SymbolKind)
	assert.Equal(t, "interface", byName["Auditable"].SymbolKind)
	assert.Equal(t, "method", byName["recordAudit"].SymbolKind)
	assert.Equal(t, "Auditable", byName["recordAudit"].Receiver)
	assert.Equal(t, "enum", byName["Status"].SymbolKind)
	assert.Equal(t, "class", byName["KernelAdapter"].SymbolKind)
	assert.Equal(t, "method", byName["evaluate"].SymbolKind)
	assert.Equal(t, "KernelAdapter", byName["evaluate"].Receiver)
	assert.Equal(t, "method", byName["sharedInstance"].SymbolKind)
	assert.Equal(t, "KernelAdapter", byName["sharedInstance"].Receiver)
	assert.Equal(t, "func", byName["bootstrapKernel"].SymbolKind)
	assert.Empty(t, byName["bootstrapKernel"].Receiver)
	assert.NotContains(t, byName, "IgnoredHash")
	assert.NotContains(t, byName, "ignoredBlock")
}

func TestSupportedASTExtensions_IncludesCSharpAndPHP(t *testing.T) {
	t.Parallel()
	exts := SupportedASTExtensions()
	assert.Contains(t, exts, ".cs")
	assert.Contains(t, exts, ".php")
	assert.True(t, isPolyglotASTExt(".cs"))
	assert.True(t, isPolyglotASTExt(".php"))
}
