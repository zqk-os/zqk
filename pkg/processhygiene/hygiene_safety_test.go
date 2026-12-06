// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package processhygiene

import (
	"context"
	"testing"
	"unicode/utf8"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type nilQueryResultStorage struct {
	storage.NoopObjectStorage
}

func (nilQueryResultStorage) List(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
	return nil, nil
}

func TestLoadRulesFromStorage_NilQueryResult(t *testing.T) {
	t.Parallel()
	rules, err := loadRulesFromStorage(context.Background(), nilQueryResultStorage{}, pkgctx.NewSystemSecurityContext())
	if err != nil || rules != nil {
		t.Fatalf("expected nil, nil for nil QueryResult; got %v, %v", rules, err)
	}
}

func TestScanObjects_NilRuleAndNilObjectAndUTF8Preview(t *testing.T) {
	t.Parallel()
	r, err := CompileRuleConfig(RuleConfig{
		ID:    "R1",
		Match: Match{Field: "title", Prefix: "日本語"},
	})
	if err != nil {
		t.Fatal(err)
	}

	objs := []map[string]any{
		nil,
		{objects.FieldKeyID: "OBJ-1", objects.FieldKeyKind: "goal", "title": "日本語テスト"},
	}
	findings := ScanObjects(objs, []Rule{nil, r})
	if len(findings) != 1 || findings[0].ID != "OBJ-1" {
		t.Fatalf("unexpected findings: %+v", findings)
	}

	// Verify trimPreview never splits a multi-byte UTF-8 rune.
	trimmed := trimPreview("日本語テスト", 3)
	if !utf8.ValidString(trimmed) || trimmed != "日本語..." {
		t.Fatalf("expected valid UTF-8 '日本語...', got %q", trimmed)
	}
}

func TestScanObjectsForDupIDs_DeterministicOrder(t *testing.T) {
	t.Parallel()
	objs := []map[string]any{
		{objects.FieldKeyID: "Z-DUP", objects.FieldKeyKind: "goal"},
		{objects.FieldKeyID: "Z-DUP", objects.FieldKeyKind: "goal"},
		{objects.FieldKeyID: "A-DUP", objects.FieldKeyKind: "goal"},
		{objects.FieldKeyID: "A-DUP", objects.FieldKeyKind: "goal"},
		{objects.FieldKeyID: "M-DUP", objects.FieldKeyKind: "goal"},
		{objects.FieldKeyID: "M-DUP", objects.FieldKeyKind: "goal"},
	}
	for i := 0; i < 10; i++ {
		findings := ScanObjectsForDupIDs(objs)
		if len(findings) != 3 || findings[0].ID != "A-DUP" || findings[1].ID != "M-DUP" || findings[2].ID != "Z-DUP" {
			t.Fatalf("expected sorted duplicate IDs [A-DUP M-DUP Z-DUP], got %+v", findings)
		}
	}
}
