package search

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPolyglotASTSearch_CCppJavaVueReact(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	cSrc := `
#include <stdint.h>

typedef struct {
    int fd;
    size_t capacity;
} RingBuffer;

enum RingStatus {
    RING_OK = 0,
    RING_FULL = 1
};

static inline int ring_push(RingBuffer *rb, uint8_t byte) {
    if (rb == 0) {
        return RING_FULL;
    }
    return RING_OK;
}
`
	cppSrc := `
#pragma once
#include <string>

namespace kernel {

class DispatchEngine {
public:
    DispatchEngine() {}
    bool scheduleJob(const std::string& id) {
        if (id.empty()) {
            return false;
        }
        return true;
    }
};

struct MetricSnapshot {
    int count;
};

bool DispatchEngine::drainQueue(int limit) {
    return limit > 0;
}

int computePriority(int base) {
    return base * 2;
}

} // namespace kernel
`
	javaSrc := `
package dev.zqk.kernel;

import java.util.List;

public interface PolicyGate {
    boolean evaluate(String policyId);
}

public record GateReceipt(String id, String sha256) {}

public class VerificationEngine {
    public VerificationEngine() {}

    public boolean verifyChain(List<String> ids) {
        if (ids.isEmpty()) {
            return false;
        }
        return true;
    }
}
`
	vueSrc := `<template>
  <section class="panel">{{ title }}</section>
</template>

<script setup lang="ts">
export interface PanelProps {
  title: string;
}

export function formatPanelTitle(raw: string): string {
  return raw.trim();
}

const handleRefresh = (force: boolean) => {
  return force;
};
</script>

<script lang="ts">
export default {
  name: 'TelemetryPanel',
}
</script>
`
	reactSrc := `
import React, { memo, forwardRef } from 'react';

export interface CardProps {
  title: string;
  count: number;
}

export const MetricCard: React.FC<CardProps> = ({
  title,
  count,
}) => {
  return <div>{title}: {count}</div>;
};

export const MemoizedBadge = memo(({ label }: { label: string }) => {
  return <span>{label}</span>;
});

export const FocusInput = forwardRef<HTMLInputElement, { id: string }>((props, ref) => {
  return <input ref={ref} id={props.id} />;
});

export function useKernelStream(endpoint: string) {
  return endpoint;
}
`

	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "ring.c"), []byte(cSrc), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "dispatch.cpp"), []byte(cppSrc), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "VerificationEngine.java"), []byte(javaSrc), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "TelemetryPanel.vue"), []byte(vueSrc), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "MetricCard.tsx"), []byte(reactSrc), paths.FilePerm644))

	engine := NewEngine(root)
	ctx := context.Background()

	// 1. Functions & methods across C, C++, Java, Vue.js, and React
	resFuncs, err := engine.Search(ctx, SearchOptions{
		Mode:    ModeAST,
		ASTKind: "func",
	})
	require.NoError(t, err)
	funcRecv := make(map[string]string)
	funcLine := make(map[string]int)
	for _, m := range resFuncs.Matches {
		funcRecv[m.SymbolName] = m.Receiver
		funcLine[m.SymbolName] = m.Line
	}

	assert.Contains(t, funcRecv, "ring_push")
	assert.Contains(t, funcRecv, "scheduleJob")
	assert.Equal(t, "DispatchEngine", funcRecv["scheduleJob"])
	assert.Contains(t, funcRecv, "drainQueue")
	assert.Equal(t, "DispatchEngine", funcRecv["drainQueue"])
	assert.Contains(t, funcRecv, "computePriority")
	assert.Contains(t, funcRecv, "verifyChain")
	assert.Equal(t, "VerificationEngine", funcRecv["verifyChain"])
	assert.Contains(t, funcRecv, "formatPanelTitle")
	assert.Greater(t, funcLine["formatPanelTitle"], 5, "Vue SFC line numbers must reflect original .vue file offsets")
	assert.Contains(t, funcRecv, "handleRefresh")
	assert.Contains(t, funcRecv, "MetricCard")
	assert.Contains(t, funcRecv, "MemoizedBadge")
	assert.Contains(t, funcRecv, "FocusInput")
	assert.Contains(t, funcRecv, "useKernelStream")

	// 2. C++ receiver-scoped lookup (both in-class & out-of-line methods)
	resCppRecv, err := engine.Search(ctx, SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "DispatchEngine",
	})
	require.NoError(t, err)
	cppMethods := make(map[string]bool)
	for _, m := range resCppRecv.Matches {
		cppMethods[m.SymbolName] = true
	}
	assert.True(t, cppMethods["scheduleJob"])
	assert.True(t, cppMethods["drainQueue"])

	// 3. Java receiver-scoped lookup
	resJavaRecv, err := engine.Search(ctx, SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "VerificationEngine",
	})
	require.NoError(t, err)
	javaMethods := make(map[string]bool)
	for _, m := range resJavaRecv.Matches {
		javaMethods[m.SymbolName] = true
	}
	assert.True(t, javaMethods["verifyChain"])

	// 4. Types (struct, class, interface, enum, record, Vue component)
	resTypes, err := engine.Search(ctx, SearchOptions{
		Mode:    ModeAST,
		ASTKind: "type",
	})
	require.NoError(t, err)
	typeKinds := make(map[string]string)
	for _, m := range resTypes.Matches {
		typeKinds[m.SymbolName] = m.SymbolKind
	}
	assert.Equal(t, "struct", typeKinds["RingBuffer"])
	assert.Equal(t, "enum", typeKinds["RingStatus"])
	assert.Equal(t, "class", typeKinds["DispatchEngine"])
	assert.Equal(t, "struct", typeKinds["MetricSnapshot"])
	assert.Equal(t, "interface", typeKinds["PolicyGate"])
	assert.Equal(t, "record", typeKinds["GateReceipt"])
	assert.Equal(t, "class", typeKinds["VerificationEngine"])
	assert.Equal(t, "interface", typeKinds["PanelProps"])
	assert.Equal(t, "class", typeKinds["TelemetryPanel"])
	assert.Equal(t, "interface", typeKinds["CardProps"])
}

func TestPolyglotAST_ShellAndRuby(t *testing.T) {
	root := t.TempDir()

	shellSrc := `#!/usr/bin/env bash
# commented_fn() { echo ignored; }

function deploy_portal() {
  echo "deploying"
}

function verify_release {
  echo "verifying"
}

run_smoke_check() {
  echo "smoke"
}
`
	rubySrc := `# class IgnoredClass
=begin
def ignored_block_method
end
=end

module ReleaseTools
  class FormulaUpdater < BaseFormula
    def update_checksums(version)
      version
    end

    def self.verify!
      true
    end
  end
end

def standalone_helper
  :ok
end
`

	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "deploy.sh"), []byte(shellSrc), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "formula.rb"), []byte(rubySrc), paths.FilePerm644))

	engine := NewEngine(root)
	ctx := context.Background()

	resFuncs, err := engine.Search(ctx, SearchOptions{
		Mode:    ModeAST,
		ASTKind: "func",
	})
	require.NoError(t, err)

	got := make(map[string]Match, len(resFuncs.Matches))
	for _, m := range resFuncs.Matches {
		got[m.SymbolName] = m
	}

	assert.Contains(t, got, "deploy_portal")
	assert.Contains(t, got, "verify_release")
	assert.Contains(t, got, "run_smoke_check")
	assert.NotContains(t, got, "commented_fn")

	assert.Contains(t, got, "update_checksums")
	assert.Equal(t, "FormulaUpdater", got["update_checksums"].Receiver)
	assert.Equal(t, "method", got["update_checksums"].SymbolKind)

	assert.Contains(t, got, "verify!")
	assert.Equal(t, "FormulaUpdater", got["verify!"].Receiver)

	assert.Contains(t, got, "standalone_helper")
	assert.Equal(t, "", got["standalone_helper"].Receiver)
	assert.Equal(t, "func", got["standalone_helper"].SymbolKind)
	assert.NotContains(t, got, "ignored_block_method")

	resRubyRecv, err := engine.Search(ctx, SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "FormulaUpdater",
	})
	require.NoError(t, err)
	assert.Len(t, resRubyRecv.Matches, 2)

	resAll, err := engine.Search(ctx, SearchOptions{
		Mode: ModeAST,
	})
	require.NoError(t, err)
	kinds := make(map[string]string, len(resAll.Matches))
	for _, m := range resAll.Matches {
		kinds[m.SymbolName] = m.SymbolKind
	}
	assert.Equal(t, "module", kinds["ReleaseTools"])
	assert.Equal(t, "class", kinds["FormulaUpdater"])
	assert.NotContains(t, kinds, "IgnoredClass")
}

func TestPolyglotAST_KotlinAndSwift(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	kotlinSrc := `package dev.zqk.mobile

/*
class IgnoredKotlinClass {
    fun ignoredKotlinFun() {}
}
*/

typealias KernelID = String

enum class SyncState {
    IDLE,
    RUNNING
}

interface SyncDriver {
    suspend fun pushDelta(id: KernelID)
}

data class SyncPayload(val id: KernelID)

object SyncRegistry {
    fun register(driver: SyncDriver) {
        println(driver)
    }
}

fun SyncPayload.normalizedID(): String = id.trim()

fun bootstrapSync() {
    println("ready")
}
`

	swiftSrc := `import Foundation

/*
struct IgnoredSwiftStruct {
    func ignoredSwiftFunc() {}
}
*/

public typealias ObjectKey = String

public protocol CacheBackend {
    func fetch(key: ObjectKey) -> Data?
}

public actor SyncCoordinator {
    public func coordinate(key: ObjectKey) async {
        print(key)
    }
}

public struct KernelNode {
    public func validate() -> Bool {
        return true
    }
}

extension KernelNode {
    public func summary() -> String {
        return "ok"
    }
}

public func bootRuntime() {
    print("boot")
}
`

	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "Sync.kt"), []byte(kotlinSrc), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "Runtime.swift"), []byte(swiftSrc), paths.FilePerm644))

	engine := NewEngine(root)
	ctx := context.Background()

	resAll, err := engine.Search(ctx, SearchOptions{
		Mode: ModeAST,
	})
	require.NoError(t, err)

	byName := make(map[string]Match, len(resAll.Matches))
	for _, m := range resAll.Matches {
		byName[m.SymbolName] = m
	}

	// Kotlin assertions
	assert.Equal(t, "type", byName["KernelID"].SymbolKind)
	assert.Equal(t, "enum", byName["SyncState"].SymbolKind)
	assert.Equal(t, "interface", byName["SyncDriver"].SymbolKind)
	assert.Equal(t, "method", byName["pushDelta"].SymbolKind)
	assert.Equal(t, "SyncDriver", byName["pushDelta"].Receiver)
	assert.Equal(t, "class", byName["SyncPayload"].SymbolKind)
	assert.Equal(t, "class", byName["SyncRegistry"].SymbolKind)
	assert.Equal(t, "method", byName["register"].SymbolKind)
	assert.Equal(t, "SyncRegistry", byName["register"].Receiver)
	assert.Equal(t, "method", byName["normalizedID"].SymbolKind)
	assert.Equal(t, "SyncPayload", byName["normalizedID"].Receiver)
	assert.Equal(t, "func", byName["bootstrapSync"].SymbolKind)
	assert.Equal(t, "", byName["bootstrapSync"].Receiver)
	assert.NotContains(t, byName, "IgnoredKotlinClass")
	assert.NotContains(t, byName, "ignoredKotlinFun")

	// Swift assertions
	assert.Equal(t, "type", byName["ObjectKey"].SymbolKind)
	assert.Equal(t, "interface", byName["CacheBackend"].SymbolKind)
	assert.Equal(t, "method", byName["fetch"].SymbolKind)
	assert.Equal(t, "CacheBackend", byName["fetch"].Receiver)
	assert.Equal(t, "class", byName["SyncCoordinator"].SymbolKind)
	assert.Equal(t, "method", byName["coordinate"].SymbolKind)
	assert.Equal(t, "SyncCoordinator", byName["coordinate"].Receiver)
	assert.Equal(t, "struct", byName["KernelNode"].SymbolKind)
	assert.Equal(t, "method", byName["validate"].SymbolKind)
	assert.Equal(t, "KernelNode", byName["validate"].Receiver)
	assert.Equal(t, "method", byName["summary"].SymbolKind)
	assert.Equal(t, "KernelNode", byName["summary"].Receiver)
	assert.Equal(t, "func", byName["bootRuntime"].SymbolKind)
	assert.Equal(t, "", byName["bootRuntime"].Receiver)
	assert.NotContains(t, byName, "IgnoredSwiftStruct")
	assert.NotContains(t, byName, "ignoredSwiftFunc")

	// Receiver query across struct + extension in Swift
	resKernelNode, err := engine.Search(ctx, SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "KernelNode",
	})
	require.NoError(t, err)
	assert.Len(t, resKernelNode.Matches, 2)
}
