package search

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupPolyglotCallersRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	files := map[string]string{
		"go/service.go": `package sample

type Dispatcher struct{}

func (d *Dispatcher) DispatchEvent(payload string) error {
	return nil
}

func HandleRequest(d *Dispatcher) error {
	// DispatchEvent in comment must be ignored
	msg := "DispatchEvent in string literal"
	_ = msg
	return d.DispatchEvent("hello")
}

func RunBatch(d *Dispatcher) {
	_ = d.DispatchEvent("first")
	_ = d.DispatchEvent("second")
}

func DispatchEventExtended() {}
`,
		"py/worker.py": `class TaskRunner:
    def __init__(self, broker):
        self.broker = broker
        self.broker.emit_signal("init")

    def execute(self):
        # emit_signal in comment
        doc = """emit_signal in docstring"""
        return self.broker.emit_signal("run")

def emit_signal(name):
    return name

def boot_worker(runner):
    return emit_signal("boot")
`,
		"ts/client.ts": `export function syncState(id: string): void {
	console.log(id);
}

export class StoreAdapter {
	constructor() {
		syncState("ctor");
	}

	refresh(): void {
		// syncState comment
		const label = "syncState";
		syncState(label);
	}
}

export const quickRefresh = () => syncState("inline");
`,
		"ts/Panel.tsx": `import { syncState } from "./client";

export function StatusPanel() {
	const handleClick = () => {
		syncState("panel");
	};
	return handleClick;
}
`,
		"rs/engine.rs": `pub fn flush_wal(id: u64) -> u64 {
    id
}

pub struct Engine {
    pub id: u64,
}

impl Engine {
    pub fn commit(&self) -> u64 {
        // flush_wal in comment
        let _s = "flush_wal";
        flush_wal(self.id)
    }
}

pub fn shutdown_engine() -> u64 {
    flush_wal(0)
}
`,
		"java/AuditRunner.java": `public class AuditRunner {
    public AuditRunner(AuditService svc) {
        svc.verifyToken("ctor");
    }

    public boolean runCheck(AuditService svc) {
        // verifyToken in comment
        String s = "verifyToken";
        return svc.verifyToken(s);
    }

    public boolean verifyToken(String token) {
        return token != null;
    }
}
`,
		"c/driver.c": `#include <stdio.h>

int reset_bus(int id) {
    return id;
}

int init_driver(int id) {
    /* reset_bus in comment */
    return reset_bus(id);
}
`,
		"cpp/cache.cpp": `class CacheManager {
public:
    void evictEntry(int key) {
        (void)key;
    }

    void purgeAll() {
        evictEntry(0);
    }
};

void CacheManager::resetCache() {
    // evictEntry in comment
    evictEntry(42);
}
`,
		"vue/Dashboard.vue": `<template>
  <div><!-- syncState in HTML comment --></div>
</template>
<script setup lang="ts">
export function loadDashboard() {
  syncState("dashboard");
}
</script>
`,
		"node_modules/ignored.ts": `export function ignoredCaller() {
	syncState("should-be-ignored");
}
`,
		"vendor/ignored.go": `package ignored

func IgnoredCaller() {
	DispatchEvent("should-be-ignored")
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

func TestFindCallers_Go(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotCallersRepo(t)
	engine := NewEngine(dir)

	res, err := engine.FindCallers(SearchOptions{}, "DispatchEvent")
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, "DispatchEvent", res.Symbol)
	assert.Greater(t, res.FilesScanned, 0)
	require.Len(t, res.Callers, 3)
	assert.Equal(t, 3, res.TotalCalls)

	assert.Equal(t, filepath.Join("go", "service.go"), res.Callers[0].File)
	assert.Equal(t, "HandleRequest", res.Callers[0].CallerName)
	assert.Equal(t, "func", res.Callers[0].CallerKind)
	assert.Equal(t, 9, res.Callers[0].CallerLine)
	assert.Equal(t, 13, res.Callers[0].CallLine)
	assert.Equal(t, `return d.DispatchEvent("hello")`, res.Callers[0].CallText)
	assert.Equal(t, "go", res.Callers[0].Language)

	assert.Equal(t, "RunBatch", res.Callers[1].CallerName)
	assert.Equal(t, 16, res.Callers[1].CallerLine)
	assert.Equal(t, 17, res.Callers[1].CallLine)

	assert.Equal(t, "RunBatch", res.Callers[2].CallerName)
	assert.Equal(t, 16, res.Callers[2].CallerLine)
	assert.Equal(t, 18, res.Callers[2].CallLine)
}

func TestFindCallers_PolyglotAllNineLanguages(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotCallersRepo(t)
	engine := NewEngine(dir)

	t.Run("Python", func(t *testing.T) {
		res, err := engine.FindCallers(SearchOptions{}, "emit_signal")
		require.NoError(t, err)
		require.Len(t, res.Callers, 3)

		assert.Equal(t, filepath.Join("py", "worker.py"), res.Callers[0].File)
		assert.Equal(t, "TaskRunner.__init__", res.Callers[0].CallerName)
		assert.Equal(t, "constructor", res.Callers[0].CallerKind)
		assert.Equal(t, "python", res.Callers[0].Language)

		assert.Equal(t, "TaskRunner.execute", res.Callers[1].CallerName)
		assert.Equal(t, "method", res.Callers[1].CallerKind)

		assert.Equal(t, "boot_worker", res.Callers[2].CallerName)
		assert.Equal(t, "func", res.Callers[2].CallerKind)
	})

	t.Run("TypeScript React and Vue", func(t *testing.T) {
		res, err := engine.FindCallers(SearchOptions{}, "syncState")
		require.NoError(t, err)
		require.Len(t, res.Callers, 5)

		// Deterministic order: ts/Panel.tsx < ts/client.ts < vue/Dashboard.vue
		assert.Equal(t, filepath.Join("ts", "Panel.tsx"), res.Callers[0].File)
		assert.Equal(t, "handleClick", res.Callers[0].CallerName)
		assert.Equal(t, "react", res.Callers[0].Language)

		assert.Equal(t, filepath.Join("ts", "client.ts"), res.Callers[1].File)
		assert.Equal(t, "StoreAdapter.constructor", res.Callers[1].CallerName)
		assert.Equal(t, "constructor", res.Callers[1].CallerKind)
		assert.Equal(t, "typescript", res.Callers[1].Language)

		assert.Equal(t, filepath.Join("ts", "client.ts"), res.Callers[2].File)
		assert.Equal(t, "StoreAdapter.refresh", res.Callers[2].CallerName)
		assert.Equal(t, "method", res.Callers[2].CallerKind)

		assert.Equal(t, filepath.Join("ts", "client.ts"), res.Callers[3].File)
		assert.Equal(t, "quickRefresh", res.Callers[3].CallerName)
		assert.Equal(t, "func", res.Callers[3].CallerKind)

		assert.Equal(t, filepath.Join("vue", "Dashboard.vue"), res.Callers[4].File)
		assert.Equal(t, "loadDashboard", res.Callers[4].CallerName)
		assert.Equal(t, "func", res.Callers[4].CallerKind)
		assert.Equal(t, "vue", res.Callers[4].Language)
	})

	t.Run("Rust", func(t *testing.T) {
		res, err := engine.FindCallers(SearchOptions{}, "flush_wal")
		require.NoError(t, err)
		require.Len(t, res.Callers, 2)

		assert.Equal(t, filepath.Join("rs", "engine.rs"), res.Callers[0].File)
		assert.Equal(t, "Engine.commit", res.Callers[0].CallerName)
		assert.Equal(t, "method", res.Callers[0].CallerKind)
		assert.Equal(t, "rust", res.Callers[0].Language)

		assert.Equal(t, "shutdown_engine", res.Callers[1].CallerName)
		assert.Equal(t, "func", res.Callers[1].CallerKind)
	})

	t.Run("Java", func(t *testing.T) {
		res, err := engine.FindCallers(SearchOptions{}, "verifyToken")
		require.NoError(t, err)
		require.Len(t, res.Callers, 2)

		assert.Equal(t, filepath.Join("java", "AuditRunner.java"), res.Callers[0].File)
		assert.Equal(t, "AuditRunner.AuditRunner", res.Callers[0].CallerName)
		assert.Equal(t, "constructor", res.Callers[0].CallerKind)
		assert.Equal(t, "java", res.Callers[0].Language)

		assert.Equal(t, "AuditRunner.runCheck", res.Callers[1].CallerName)
		assert.Equal(t, "method", res.Callers[1].CallerKind)
	})

	t.Run("C", func(t *testing.T) {
		res, err := engine.FindCallers(SearchOptions{}, "reset_bus")
		require.NoError(t, err)
		require.Len(t, res.Callers, 1)

		assert.Equal(t, filepath.Join("c", "driver.c"), res.Callers[0].File)
		assert.Equal(t, "init_driver", res.Callers[0].CallerName)
		assert.Equal(t, "func", res.Callers[0].CallerKind)
		assert.Equal(t, "c", res.Callers[0].Language)
	})

	t.Run("C++", func(t *testing.T) {
		res, err := engine.FindCallers(SearchOptions{}, "evictEntry")
		require.NoError(t, err)
		require.Len(t, res.Callers, 2)

		assert.Equal(t, filepath.Join("cpp", "cache.cpp"), res.Callers[0].File)
		assert.Equal(t, "CacheManager.purgeAll", res.Callers[0].CallerName)
		assert.Equal(t, "method", res.Callers[0].CallerKind)
		assert.Equal(t, "cpp", res.Callers[0].Language)

		assert.Equal(t, "CacheManager.resetCache", res.Callers[1].CallerName)
		assert.Equal(t, "method", res.Callers[1].CallerKind)
	})
}

func TestFindCallers_NegativeBoundariesAndFilters(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotCallersRepo(t)
	engine := NewEngine(dir)

	t.Run("empty symbol fails closed", func(t *testing.T) {
		_, err := engine.FindCallers(SearchOptions{}, "   ")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "symbol name required")
	})

	t.Run("excludes self-definition line", func(t *testing.T) {
		res, err := engine.FindCallers(SearchOptions{}, "DispatchEvent")
		require.NoError(t, err)
		for _, c := range res.Callers {
			assert.NotEqual(t, "Dispatcher.DispatchEvent", c.CallerName)
			assert.NotEqual(t, 5, c.CallLine)
		}
	})

	t.Run("respects Path and FileExtensions filters", func(t *testing.T) {
		res, err := engine.FindCallers(SearchOptions{
			Path:           "ts",
			FileExtensions: []string{".tsx"},
		}, "syncState")
		require.NoError(t, err)
		require.Len(t, res.Callers, 1)
		assert.Equal(t, filepath.Join("ts", "Panel.tsx"), res.Callers[0].File)
	})

	t.Run("deterministic ordering across repeated runs", func(t *testing.T) {
		first, err := engine.FindCallers(SearchOptions{UseIndex: true}, "syncState")
		require.NoError(t, err)
		require.NotEmpty(t, first.Callers)

		for i := 0; i < 5; i++ {
			next, err := engine.FindCallers(SearchOptions{UseIndex: true}, "syncState")
			require.NoError(t, err)
			assert.Equal(t, first.Callers, next.Callers)
		}
	})

	t.Run("nonexistent symbol returns empty result cleanly", func(t *testing.T) {
		res, err := engine.FindCallers(SearchOptions{}, "DoesNotExistXYZ999")
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Empty(t, res.Callers)
		assert.Equal(t, 0, res.TotalCalls)
		assert.Greater(t, res.FilesScanned, 0)
	})
}
