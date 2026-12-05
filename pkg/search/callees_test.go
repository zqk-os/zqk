package search

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupPolyglotCalleesRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	files := map[string]string{
		"go/pipeline.go": `package pipeline

import "fmt"

type OrderProcessor struct {
	name string
}

func transform[T any](v T) T { return v }
func validateOrder(id string) bool { return id != "" }
func recordMetric(name string, count int) {}
func helperOutside() { unrelatedGoCall() }
func unrelatedGoCall() {}

func (p *OrderProcessor) ProcessOrder(raw []byte) error {
	// commentCall("ignored")
	/* blockCommentCall(42) */
	note := "stringLiteralCall(1)"
	rawNote := ` + "`rawLiteralCall(2)`" + `
	_, _ = note, rawNote
	id := string(raw)
	n := int(len(id))
	if validateOrder(id) {
		out := transform[string](id)
		recordMetric(out, n)
		fmt.Println(out)
	}
	return nil
}
`,
		"c/worker.c": `#include <stdio.h>

static void log_event(const char *msg) {}
static int compute_checksum(int n) { return n; }

int execute_batch(int count) {
	// fake_c_comment_call(count);
	/* fake_c_block_call(count); */
	const char *s = "fake_c_string_call(123)";
	int total = 0;
	for (int i = 0; i < count; i++) {
		if (i > 0) {
			total += compute_checksum(i);
		}
	}
	if (sizeof(total) > 0) {
		log_event(s);
	}
	return (total);
}

void other_c_func(void) {
	unrelated_c_call();
}
`,
		"cpp/engine.cpp": `#include <vector>

namespace core {
class TaskEngine {
public:
	void runPipeline(int limit);
};

void TaskEngine::runPipeline(int limit) {
	// fakeCppComment(limit);
	/* fakeCppBlock(limit); */
	const char* label = "fakeCppString(99)";
	if (limit > 0) {
		for (int i = 0; i < limit; ++i) {
			if (sizeof(i) > 0) {
				prepareSlot(i);
				dispatcher->emitEvent(label);
				metrics::recordLatency<int>(i);
			}
		}
	}
	return;
}

void siblingCppFunc() {
	unrelatedCppCall();
}
}
`,
		"rust/worker.rs": `struct JobRunner;

impl JobRunner {
    pub fn run_job(&self, input: &str) -> u32 {
        // fake_rust_comment(input);
        /* fake_rust_block(input); */
        let note = "fake_rust_string(1)";
        let ch = 'a';
        let _ = (note, ch);
        if input.is_empty() {
            return default_code();
        }
        let parsed = parse_value::<u32>(input);
        match parsed {
            0 => handle_empty(),
            n => self.dispatch_item(n),
        }
    }
}

fn other_rust_fn() {
    unrelated_rust_call();
}
`,
		"java/OrderService.java": `package com.example.orders;

public class OrderService {
    public void handleOrder(String orderId) {
        // fakeJavaComment(orderId);
        /* fakeJavaBlock(orderId); */
        String msg = "fakeJavaString(42)";
        synchronized (this) {
            if (orderId != null) {
                for (int i = 0; i < 2; i++) {
                    this.validateOrder(orderId);
                    repository.saveRecord(orderId, msg);
                }
            }
        }
        auditLogger.emitAudit(orderId);
    }

    public void otherJavaMethod() {
        unrelatedJavaCall();
    }
}
`,
		"python/scheduler.py": `class Scheduler:
    def run_cycle(self, batch):
        """fake_docstring_call(batch)"""
        # fake_python_comment(batch)
        label = "fake_python_string(1)"
        if not (batch and len(batch) > 0):
            return handle_empty_batch(label)
        for item in batch:
            self.validate_item(item)
            emit_telemetry(item)
        return finalize_cycle(batch)


def other_python_func():
    unrelated_python_call()
`,
		"ts/orchestrator.ts": `export async function syncWorkspace(id: string): Promise<void> {
  // fakeTsComment(id);
  /* fakeTsBlock(id); */
  const msg = "fakeTsString(1)";
  const tpl = ` + "`fakeTsTemplate(2)`" + `;
  if (typeof (id) === "string") {
    const rec = await fetchRecord<Order>(id);
    if (rec) {
      normalizePayload(rec, msg, tpl);
      notifier.publishUpdate(rec);
    }
  }
}

export function otherTsFunc(): void {
  unrelatedTsCall();
}
`,
		"vue/DashboardPanel.vue": `<template>
  <!-- fakeHtmlComment(1) -->
  <div class="panel">{{ title }}</div>
</template>

<script setup lang="ts">
function loadDashboard(userId: string) {
  // fakeVueComment(userId);
  const label = "fakeVueString(1)";
  const tpl = ` + "`fakeVueTemplate(2)`" + `;
  if (userId) {
    fetchMetrics(userId, label);
    renderChart(tpl);
  }
}

function otherVueHelper() {
  unrelatedVueCall();
}
</script>
`,
		"react/ProfileCard.tsx": `import React, { useState, useEffect } from "react";

export const ProfileCard = React.memo((props: { userId: string }) => {
  // fakeReactComment(props);
  const msg = "fakeReactString(1)";
  const tpl = ` + "`fakeReactTemplate(2)`" + `;
  const [name, setName] = useState("");
  useEffect(() => {
    loadProfile(props.userId, msg);
  }, [props.userId]);
  if (name) {
    return formatDisplayName(name, tpl);
  }
  return renderFallback();
});

export function OtherComponent() {
  unrelatedReactCall();
}
`,
		"react/LegacyWidget.jsx": `export function LegacyWidget(props) {
  // fakeJsxComment(props);
  const text = "fakeJsxString(9)";
  if (props.enabled) {
    hydrateWidget(props.id, text);
  }
  return renderWidget(props.id);
}
`,
	}

	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, fileutil.WriteFile(full, []byte(content), 0o644))
	}

	return dir
}

func collectCalleeNames(entries []CalleeEntry) map[string]bool {
	out := make(map[string]bool, len(entries))
	for _, e := range entries {
		out[e.CalleeName] = true
	}
	return out
}

func TestFindCallees_AllNineLanguages(t *testing.T) {
	root := setupPolyglotCalleesRepo(t)

	tests := []struct {
		name           string
		symbol         string
		lang           string
		wantLang       string
		wantCallees    []string
		forbidCallees  []string
		wantMinDefLine int
	}{
		{
			name:        "Go method with AST CallExpr and generics",
			symbol:      "OrderProcessor.ProcessOrder",
			lang:        "go",
			wantLang:    "go",
			wantCallees: []string{"len", "validateOrder", "transform", "recordMetric", "Println"},
			forbidCallees: []string{
				"ProcessOrder", "commentCall", "blockCommentCall", "stringLiteralCall",
				"rawLiteralCall", "string", "int", "unrelatedGoCall", "if", "return",
			},
			wantMinDefLine: 10,
		},
		{
			name:        "C function body",
			symbol:      "execute_batch",
			lang:        "c",
			wantLang:    "c",
			wantCallees: []string{"compute_checksum", "log_event"},
			forbidCallees: []string{
				"execute_batch", "fake_c_comment_call", "fake_c_block_call", "fake_c_string_call",
				"if", "for", "sizeof", "return", "unrelated_c_call",
			},
			wantMinDefLine: 4,
		},
		{
			name:        "C++ out-of-line method",
			symbol:      "TaskEngine::runPipeline",
			lang:        "cpp",
			wantLang:    "cpp",
			wantCallees: []string{"prepareSlot", "emitEvent", "recordLatency"},
			forbidCallees: []string{
				"runPipeline", "fakeCppComment", "fakeCppBlock", "fakeCppString",
				"if", "for", "sizeof", "return", "unrelatedCppCall",
			},
			wantMinDefLine: 6,
		},
		{
			name:        "Rust impl method with turbofish",
			symbol:      "JobRunner.run_job",
			lang:        "rust",
			wantLang:    "rust",
			wantCallees: []string{"is_empty", "default_code", "parse_value", "handle_empty", "dispatch_item"},
			forbidCallees: []string{
				"run_job", "fake_rust_comment", "fake_rust_block", "fake_rust_string",
				"if", "match", "return", "unrelated_rust_call",
			},
			wantMinDefLine: 3,
		},
		{
			name:        "Java class method",
			symbol:      "OrderService.handleOrder",
			lang:        "java",
			wantLang:    "java",
			wantCallees: []string{"validateOrder", "saveRecord", "emitAudit"},
			forbidCallees: []string{
				"handleOrder", "fakeJavaComment", "fakeJavaBlock", "fakeJavaString",
				"synchronized", "if", "for", "unrelatedJavaCall",
			},
			wantMinDefLine: 3,
		},
		{
			name:        "Python indentation-scoped method",
			symbol:      "Scheduler.run_cycle",
			lang:        "python",
			wantLang:    "python",
			wantCallees: []string{"len", "handle_empty_batch", "validate_item", "emit_telemetry", "finalize_cycle"},
			forbidCallees: []string{
				"run_cycle", "fake_docstring_call", "fake_python_comment", "fake_python_string",
				"if", "not", "for", "return", "unrelated_python_call",
			},
			wantMinDefLine: 2,
		},
		{
			name:        "TypeScript async function with generic call",
			symbol:      "syncWorkspace",
			lang:        "typescript",
			wantLang:    "typescript",
			wantCallees: []string{"fetchRecord", "normalizePayload", "publishUpdate"},
			forbidCallees: []string{
				"syncWorkspace", "fakeTsComment", "fakeTsBlock", "fakeTsString", "fakeTsTemplate",
				"if", "typeof", "await", "unrelatedTsCall",
			},
			wantMinDefLine: 1,
		},
		{
			name:        "Vue.js SFC script function",
			symbol:      "loadDashboard",
			lang:        "vue",
			wantLang:    "vue",
			wantCallees: []string{"fetchMetrics", "renderChart"},
			forbidCallees: []string{
				"loadDashboard", "fakeHtmlComment", "fakeVueComment", "fakeVueString", "fakeVueTemplate",
				"if", "unrelatedVueCall",
			},
			wantMinDefLine: 6,
		},
		{
			name:        "React TSX React.memo component",
			symbol:      "ProfileCard",
			lang:        "react",
			wantLang:    "react",
			wantCallees: []string{"useState", "useEffect", "loadProfile", "formatDisplayName", "renderFallback"},
			forbidCallees: []string{
				"ProfileCard", "memo", "fakeReactComment", "fakeReactString", "fakeReactTemplate",
				"if", "return", "unrelatedReactCall",
			},
			wantMinDefLine: 2,
		},
		{
			name:        "React JSX functional component",
			symbol:      "LegacyWidget",
			lang:        "react",
			wantLang:    "react",
			wantCallees: []string{"hydrateWidget", "renderWidget"},
			forbidCallees: []string{
				"LegacyWidget", "fakeJsxComment", "fakeJsxString", "if", "return",
			},
			wantMinDefLine: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := FindCallees(CalleeOptions{
				Root:   root,
				Symbol: tc.symbol,
				Lang:   tc.lang,
			})
			require.NoError(t, err)
			require.NotNil(t, res)
			assert.Equal(t, tc.symbol, res.Symbol)
			assert.False(t, res.Truncated)
			require.NotEmpty(t, res.CallerLocations, "expected at least one definition for %s", tc.symbol)
			assert.GreaterOrEqual(t, res.CallerLocations[0].Line, tc.wantMinDefLine)
			assert.Equal(t, tc.wantLang, res.CallerLocations[0].Language)

			names := collectCalleeNames(res.Callees)
			for _, want := range tc.wantCallees {
				assert.True(t, names[want], "expected callee %q in %v", want, names)
			}
			for _, forbid := range tc.forbidCallees {
				assert.False(t, names[forbid], "unexpected false-positive callee %q in %v", forbid, names)
			}

			for _, entry := range res.Callees {
				assert.Equal(t, tc.wantLang, entry.Language)
				assert.NotEmpty(t, entry.File)
				assert.Greater(t, entry.Line, 0)
				assert.Greater(t, entry.Column, 0)
				assert.Equal(t, entry.File, entry.CallerFile)
				assert.Equal(t, res.CallerLocations[0].Line, entry.CallerLine)
				assert.NotEmpty(t, entry.Snippet)
			}
		})
	}
}

func TestFindCallees_ErrorAndBoundaryCases(t *testing.T) {
	root := setupPolyglotCalleesRepo(t)

	t.Run("empty symbol fails closed", func(t *testing.T) {
		res, err := FindCallees(CalleeOptions{Root: root, Symbol: ""})
		require.Error(t, err)
		assert.Nil(t, res)
	})

	t.Run("whitespace symbol fails closed", func(t *testing.T) {
		res, err := FindCallees(CalleeOptions{Root: root, Symbol: "   \t  "})
		require.Error(t, err)
		assert.Nil(t, res)
	})

	t.Run("unsupported language fails closed", func(t *testing.T) {
		res, err := FindCallees(CalleeOptions{Root: root, Symbol: "ProcessOrder", Lang: "cobol"})
		require.Error(t, err)
		assert.Nil(t, res)
	})

	t.Run("nonexistent symbol returns empty result without error", func(t *testing.T) {
		res, err := FindCallees(CalleeOptions{Root: root, Symbol: "DoesNotExistAnywhere"})
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Equal(t, "DoesNotExistAnywhere", res.Symbol)
		assert.Empty(t, res.CallerLocations)
		assert.Empty(t, res.Callees)
		assert.False(t, res.Truncated)
	})
}

func TestFindCallees_MaxResultsAndDeterministicOrdering(t *testing.T) {
	dir := t.TempDir()

	fileA := `package demo

func alpha() {}
func beta() {}
func gamma() {}

func Dispatch() {
	gamma(); beta(); alpha()
	beta()
}
`
	fileB := `export function Dispatch(): void {
  zebra();
  apple();
}
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "b_file.ts"), []byte(fileB), 0o644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "a_file.go"), []byte(fileA), 0o644))

	full, err := FindCallees(CalleeOptions{
		Root:   dir,
		Symbol: "Dispatch",
	})
	require.NoError(t, err)
	assert.False(t, full.Truncated)
	require.Len(t, full.CallerLocations, 2)
	assert.Equal(t, "a_file.go", full.CallerLocations[0].File)
	assert.Equal(t, "b_file.ts", full.CallerLocations[1].File)

	// Verify deterministic sorting by File, Line, CalleeName.
	// Line 8 of a_file.go calls gamma, beta, alpha -> sorted alphabetically on line 8: alpha, beta, gamma.
	// Line 9 of a_file.go calls beta.
	// Line 2 of b_file.ts calls zebra; line 3 calls apple.
	wantOrder := []struct {
		file   string
		line   int
		callee string
	}{
		{"a_file.go", 8, "alpha"},
		{"a_file.go", 8, "beta"},
		{"a_file.go", 8, "gamma"},
		{"a_file.go", 9, "beta"},
		{"b_file.ts", 2, "zebra"},
		{"b_file.ts", 3, "apple"},
	}
	require.Len(t, full.Callees, len(wantOrder))
	for i, want := range wantOrder {
		assert.Equal(t, want.file, full.Callees[i].File, "index %d file", i)
		assert.Equal(t, want.line, full.Callees[i].Line, "index %d line", i)
		assert.Equal(t, want.callee, full.Callees[i].CalleeName, "index %d callee", i)
	}

	// Verify MaxResults truncation.
	capped, err := FindCallees(CalleeOptions{
		Root:       dir,
		Symbol:     "Dispatch",
		MaxResults: 3,
	})
	require.NoError(t, err)
	assert.True(t, capped.Truncated)
	require.Len(t, capped.Callees, 3)
	assert.Equal(t, "alpha", capped.Callees[0].CalleeName)
	assert.Equal(t, "beta", capped.Callees[1].CalleeName)
	assert.Equal(t, "gamma", capped.Callees[2].CalleeName)

	// Verify Paths scoping.
	scoped, err := FindCallees(CalleeOptions{
		Root:   dir,
		Symbol: "Dispatch",
		Paths:  []string{"b_file.ts"},
	})
	require.NoError(t, err)
	assert.False(t, scoped.Truncated)
	require.Len(t, scoped.Callees, 2)
	assert.Equal(t, "b_file.ts", scoped.Callees[0].File)
	assert.Equal(t, "zebra", scoped.Callees[0].CalleeName)
	assert.Equal(t, "apple", scoped.Callees[1].CalleeName)
}

func TestFindCallees_DeduplicatesSameLineCalls(t *testing.T) {
	dir := t.TempDir()
	src := `package dedup

func helper(x int) int { return x }

func Run() int {
	return helper(1) + helper(2)
}
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "dedup.go"), []byte(src), 0o644))

	res, err := FindCallees(CalleeOptions{
		Root:   dir,
		Symbol: "Run",
	})
	require.NoError(t, err)
	require.Len(t, res.Callees, 1)
	assert.Equal(t, "helper", res.Callees[0].CalleeName)
	assert.Equal(t, 6, res.Callees[0].Line)
}
