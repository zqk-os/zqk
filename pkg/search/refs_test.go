package search

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupPolyglotRefsRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	files := map[string]string{
		"go/router.go": `package sample

// QuantumRouter dispatches work items.
type QuantumRouter struct {
	Name string
}

// Dispatch routes a payload through QuantumRouter.
func (r *QuantumRouter) Dispatch(payload string) error {
	return nil
}
`,
		"go/caller.go": `package sample

import "fmt"

type Runner struct {
	router *QuantumRouter
}

func (rn *Runner) Execute() error {
	// Comment mentioning QuantumRouter and Dispatch should be ignored.
	msg := "QuantumRouter literal Dispatch"
	_ = msg
	/* Block comment:
	   QuantumRouter.Dispatch()
	*/
	var other MyQuantumRouter
	_ = other
	return rn.router.Dispatch("ping")
}

func bootstrap() {
	r := &QuantumRouter{Name: "primary"}
	fmt.Println(r)
}

type MyQuantumRouter struct{}
`,
		"ts/service.ts": `export class TokenBudgeter {
	allocate(limit: number): number {
		return limit * 4;
	}
}
`,
		"ts/consumer.tsx": `import { TokenBudgeter } from "./service";

export function BudgetWidget() {
	// TokenBudgeter in comment must be ignored
	const label = "TokenBudgeter";
	const budgeter = new TokenBudgeter();
	return budgeter.allocate(100) + label.length;
}
`,
		"py/planner.py": `class PlanOrchestrator:
    def schedule(self, task_id):
        return task_id
`,
		"py/worker.py": `from planner import PlanOrchestrator

def run_cycle():
    # PlanOrchestrator in comment
    doc = """PlanOrchestrator inside docstring"""
    orch = PlanOrchestrator()
    return orch.schedule("BLI-1")
`,
		"rs/engine.rs": `pub struct WalIndex {
    pub count: usize,
}

impl WalIndex {
    pub fn replay(&self) -> usize {
        self.count
    }
}
`,
		"rs/main.rs": `fn boot_wal(idx: &WalIndex) -> usize {
    // WalIndex in comment
    let _tag = "WalIndex";
    idx.replay()
}
`,
		"cpp/cache.hpp": `class CacheStore {
public:
    int lookup(int key) {
        return key;
    }
};
`,
		"cpp/client.cpp": `#include "cache.hpp"

int fetchKey(CacheStore& store) {
    // CacheStore comment
    return store.lookup(42);
}
`,
		"java/AuditService.java": `public class AuditService {
    public boolean verify(String id) {
        return id != null;
    }
}
`,
		"java/AuditRunner.java": `public class AuditRunner {
    public boolean run(AuditService svc) {
        // AuditService comment
        return svc.verify("ok");
    }
}
`,
		"vue/Panel.vue": `<template>
  <div><!-- VuePanel comment --></div>
</template>
<script setup lang="ts">
export function renderPanel() {
  const b = new TokenBudgeter();
  return b;
}
</script>
`,
		"unrelated.go": `package sample

func UnrelatedHelper() int {
	return 7
}
`,
	}

	for rel, content := range files {
		full := filepath.Join(dir, rel)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
		require.NoError(t, fileutil.WriteFile(full, []byte(content), 0o644))
	}
	return dir
}

func TestSearchRefs_GoCrossFileDefinitionsAndReferences(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotRefsRepo(t)
	engine := NewEngine(dir)

	res, err := engine.Search(context.Background(), SearchOptions{
		Mode:       ModeRefs,
		RefsSymbol: "QuantumRouter",
		UseIndex:   true,
	})
	require.NoError(t, err)
	require.NotEmpty(t, res.Matches)

	var defs, refs []Match
	for _, m := range res.Matches {
		switch m.RefRole {
		case RefRoleDefinition:
			defs = append(defs, m)
		case RefRoleReference:
			refs = append(refs, m)
		default:
			t.Fatalf("unexpected RefRole %q on %s:%d", m.RefRole, m.File, m.Line)
		}
	}

	require.Len(t, defs, 1, "expected exactly 1 Go struct definition for QuantumRouter")
	assert.Equal(t, filepath.Join("go", "router.go"), defs[0].File)
	assert.Equal(t, "struct", defs[0].SymbolKind)
	assert.Equal(t, "QuantumRouter", defs[0].SymbolName)

	// Expect references in router.go (method receiver) and caller.go (struct field + bootstrap)
	// Comments, string literals, block comments, and MyQuantumRouter must be excluded.
	require.NotEmpty(t, refs)
	foundBootstrap := false
	for _, r := range refs {
		assert.NotContains(t, r.LineContent, "// Comment")
		assert.NotContains(t, r.LineContent, "literal")
		assert.NotContains(t, r.LineContent, "MyQuantumRouter")
		if r.File == filepath.Join("go", "caller.go") && r.EnclosingSymbol == "bootstrap" {
			foundBootstrap = true
		}
	}
	assert.True(t, foundBootstrap, "expected reference in bootstrap() with EnclosingSymbol == bootstrap")

	// Also verify method refs (Dispatch) with enclosing Runner.Execute
	methodRes, err := engine.Search(context.Background(), SearchOptions{
		Mode:       ModeRefs,
		RefsSymbol: "Dispatch",
		UseIndex:   true,
	})
	require.NoError(t, err)

	foundDef := false
	foundCall := false
	for _, m := range methodRes.Matches {
		if m.RefRole == RefRoleDefinition && m.File == filepath.Join("go", "router.go") {
			foundDef = true
			assert.Equal(t, "method", m.SymbolKind)
			assert.Equal(t, "QuantumRouter", m.Receiver)
		}
		if m.RefRole == RefRoleReference && m.File == filepath.Join("go", "caller.go") {
			foundCall = true
			assert.Equal(t, "Runner.Execute", m.EnclosingSymbol)
		}
	}
	assert.True(t, foundDef, "expected Dispatch method definition")
	assert.True(t, foundCall, "expected Dispatch call site in Runner.Execute")
}

func TestSearchRefs_PolyglotCrossFileLanguages(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotRefsRepo(t)
	engine := NewEngine(dir)

	cases := []struct {
		name              string
		symbol            string
		wantDefFile       string
		wantDefKind       string
		wantRefFile       string
		wantEnclosingName string
	}{
		{
			name:              "TypeScript + React + Vue",
			symbol:            "TokenBudgeter",
			wantDefFile:       filepath.Join("ts", "service.ts"),
			wantDefKind:       "class",
			wantRefFile:       filepath.Join("ts", "consumer.tsx"),
			wantEnclosingName: "BudgetWidget",
		},
		{
			name:              "Python",
			symbol:            "PlanOrchestrator",
			wantDefFile:       filepath.Join("py", "planner.py"),
			wantDefKind:       "class",
			wantRefFile:       filepath.Join("py", "worker.py"),
			wantEnclosingName: "run_cycle",
		},
		{
			name:              "Rust",
			symbol:            "WalIndex",
			wantDefFile:       filepath.Join("rs", "engine.rs"),
			wantDefKind:       "struct",
			wantRefFile:       filepath.Join("rs", "main.rs"),
			wantEnclosingName: "", // signature line of boot_wal itself
		},
		{
			name:              "C++",
			symbol:            "CacheStore",
			wantDefFile:       filepath.Join("cpp", "cache.hpp"),
			wantDefKind:       "class",
			wantRefFile:       filepath.Join("cpp", "client.cpp"),
			wantEnclosingName: "",
		},
		{
			name:              "Java",
			symbol:            "AuditService",
			wantDefFile:       filepath.Join("java", "AuditService.java"),
			wantDefKind:       "class",
			wantRefFile:       filepath.Join("java", "AuditRunner.java"),
			wantEnclosingName: "AuditRunner",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := engine.Search(context.Background(), SearchOptions{
				Mode:       ModeRefs,
				RefsSymbol: tc.symbol,
				UseIndex:   true,
			})
			require.NoError(t, err)
			require.NotEmpty(t, res.Matches)

			foundDef := false
			foundRef := false
			for _, m := range res.Matches {
				if m.RefRole == RefRoleDefinition && m.File == tc.wantDefFile {
					foundDef = true
					assert.Equal(t, tc.wantDefKind, m.SymbolKind)
				}
				if m.RefRole == RefRoleReference && m.File == tc.wantRefFile {
					if tc.wantEnclosingName == "" || m.EnclosingSymbol == tc.wantEnclosingName {
						foundRef = true
					}
				}
			}
			assert.True(t, foundDef, "expected definition in %s", tc.wantDefFile)
			assert.True(t, foundRef, "expected reference in %s (enclosing=%q)", tc.wantRefFile, tc.wantEnclosingName)
		})
	}

	// Verify Vue SFC cross-file reference to TokenBudgeter is also captured
	vueRes, err := engine.Search(context.Background(), SearchOptions{
		Mode:       ModeRefs,
		RefsSymbol: "TokenBudgeter",
		UseIndex:   true,
	})
	require.NoError(t, err)
	foundVueRef := false
	for _, m := range vueRes.Matches {
		if m.RefRole == RefRoleReference && m.File == filepath.Join("vue", "Panel.vue") {
			foundVueRef = true
			assert.Equal(t, "renderPanel", m.EnclosingSymbol)
		}
	}
	assert.True(t, foundVueRef, "expected Vue SFC reference to TokenBudgeter inside renderPanel")
}

func TestSearchRefs_NegativeBoundariesAndCompactFormat(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotRefsRepo(t)
	engine := NewEngine(dir)

	t.Run("empty symbol fails closed", func(t *testing.T) {
		_, err := engine.Search(context.Background(), SearchOptions{
			Mode:       ModeRefs,
			RefsSymbol: "   ",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "symbol name required")
	})

	t.Run("nonexistent symbol returns 0 matches cleanly", func(t *testing.T) {
		res, err := engine.Search(context.Background(), SearchOptions{
			Mode:       ModeRefs,
			RefsSymbol: "NonExistentSymbolXYZ999",
			UseIndex:   true,
		})
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Empty(t, res.Matches)
		assert.Equal(t, 0, res.TotalMatches)
	})

	t.Run("compact format renders definition and reference tags", func(t *testing.T) {
		res, err := engine.Search(context.Background(), SearchOptions{
			Mode:         ModeRefs,
			RefsSymbol:   "Dispatch",
			OutputFormat: "compact",
			MaxTokens:    2000,
			UseIndex:     true,
		})
		require.NoError(t, err)
		compact := FormatCompact(res)
		assert.Contains(t, compact, "[definition method] (QuantumRouter) Dispatch:")
		assert.Contains(t, compact, "[reference] (in Runner.Execute)")
	})
}
