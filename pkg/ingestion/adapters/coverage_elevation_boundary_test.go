// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package adapters

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type cancelAfterCallsContext struct {
	context.Context
	calls  int
	failAt int
}

func (c *cancelAfterCallsContext) Err() error {
	c.calls++
	if c.calls >= c.failAt {
		return context.Canceled
	}
	return nil
}

func TestGeminiAdapter_Ingest_NilContextAndStatError(t *testing.T) {
	t.Parallel()

	adapter := NewGeminiAdapter(logging.GetLoggerFromProfile("test"))

	// Nil context defaults to context.Background() and succeeds cleanly.
	dir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(dir, "rule.json"), []byte(`{"rules":["r1"]}`), paths.FilePerm644); err != nil {
		t.Fatalf("write rule.json: %v", err)
	}
	var nilCtx context.Context
	if err := adapter.Ingest(nilCtx, dir); err != nil {
		t.Fatalf("expected Ingest with nil context to succeed, got %v", err)
	}

	// Non-IsNotExist Stat error: traversing through a regular file yields ENOTDIR.
	blockerFile := filepath.Join(t.TempDir(), "not_a_dir")
	if err := fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	invalidChildPath := filepath.Join(blockerFile, "child")
	if err := adapter.Ingest(context.Background(), invalidChildPath); err == nil {
		t.Fatal("expected non-IsNotExist stat error when parent path is a regular file")
	}
}

func TestGeminiAdapter_Ingest_MidWalkCancelAndUnreadableTarget(t *testing.T) {
	t.Parallel()

	adapter := NewGeminiAdapter(logging.GetLoggerFromProfile("test"))

	// 1. Mid-walk context cancellation fails closed inside WalkDir callback.
	walkDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(walkDir, "skill.yaml"), []byte("name: test\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write skill.yaml: %v", err)
	}
	cancelCtx := &cancelAfterCallsContext{
		Context: context.Background(),
		failAt:  2, // Pass initial ctx.Err() check, fail inside WalkDir callback.
	}
	if err := adapter.Ingest(cancelCtx, walkDir); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during WalkDir, got %v", err)
	}

	// 2. Dangling symlink with .json extension triggers fileutil.ReadFile error deterministically
	// across macOS and Linux (including root containers) without chmod.
	symlinkDir := t.TempDir()
	missingTarget := filepath.Join(symlinkDir, "does-not-exist.json")
	brokenLink := filepath.Join(symlinkDir, "broken.json")
	if err := fileutil.Symlink(missingTarget, brokenLink); err != nil {
		t.Fatalf("create dangling symlink: %v", err)
	}
	if err := adapter.Ingest(context.Background(), symlinkDir); err == nil {
		t.Fatal("expected read error for dangling .json symlink during Ingest")
	}
}
