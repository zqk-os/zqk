// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package adapters

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAgentTranslator_NullJSONAndEmptyYAMLDoNotPanic(t *testing.T) {
	var nilTranslator *AgentTranslator
	if _, err := nilTranslator.Translate(context.Background(), []byte("{}"), "json", "a.json"); err == nil {
		t.Fatal("expected error from nil AgentTranslator")
	}

	tr := NewAgentTranslator()

	// JSON null previously panicked with assignment to entry in nil map.
	gotJSON, err := tr.Translate(context.Background(), []byte("null"), "json", "empty.json")
	if err != nil {
		t.Fatalf("Translate(null json) failed: %v", err)
	}
	if gotJSON[objects.FieldKeyKind] != "tool_spec" || gotJSON[objects.FieldKeyID] != "ext-empty" {
		t.Fatalf("unexpected translated null json: %+v", gotJSON)
	}

	// Empty YAML previously panicked with assignment to entry in nil map.
	gotYAML, err := tr.Translate(context.Background(), []byte(""), "yaml", "empty.yaml")
	if err != nil {
		t.Fatalf("Translate(empty yaml) failed: %v", err)
	}
	if gotYAML[objects.FieldKeyKind] != "tool_spec" || gotYAML[objects.FieldKeyID] != "ext-empty" {
		t.Fatalf("unexpected translated empty yaml: %+v", gotYAML)
	}

	// Cancelled context must fail closed.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tr.Translate(cctx, []byte("{}"), "json", "a.json"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}

func TestGeminiAdapter_NonStringKindAndNilGuardsDoNotPanic(t *testing.T) {
	var nilAdapter *GeminiAdapter
	if err := nilAdapter.Ingest(context.Background(), t.TempDir()); err == nil {
		t.Fatal("expected error from nil GeminiAdapter")
	}

	dir := t.TempDir()
	// Non-string "kind" previously caused an unchecked type assertion panic in Ingest.
	if err := fileutil.WriteFile(filepath.Join(dir, "numeric_kind.json"), []byte(`{"kind": 123}`), paths.FilePerm600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	adapter := NewGeminiAdapter(nil)
	if err := adapter.Ingest(context.Background(), dir); err != nil {
		t.Fatalf("expected Ingest to handle non-string kind without panic, got: %v", err)
	}

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := adapter.Ingest(cctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}
