// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package processing

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func nilContextForBoundaryTest() context.Context {
	return nil
}

type boundaryStorageStub struct {
	storage.NoopObjectStorage
	createErr  error
	readErr    error
	readObj    map[string]any
	updateErr  error
	deleteErr  error
	bulkResult *storage.BulkResult
	bulkErr    error
}

func (b *boundaryStorageStub) Create(context.Context, *pkgctx.SecurityContext, map[string]any) error {
	return b.createErr
}

func (b *boundaryStorageStub) Read(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
	if b.readErr != nil {
		return nil, b.readErr
	}
	return b.readObj, nil
}

func (b *boundaryStorageStub) Update(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
	return b.updateErr
}

func (b *boundaryStorageStub) Delete(context.Context, *pkgctx.SecurityContext, string, bool) error {
	return b.deleteErr
}

func (b *boundaryStorageStub) BulkCreate(context.Context, *pkgctx.SecurityContext, []map[string]any) (*storage.BulkResult, error) {
	if b.bulkErr != nil {
		return nil, b.bulkErr
	}
	return b.bulkResult, nil
}

func TestProcessor_NilContextAndOperationErrorBranches(t *testing.T) {
	t.Parallel()

	// 1. Nil context defaults to context.Background() cleanly.
	pDry := NewProcessor(storage.NoopObjectStorage{}, "test")
	dryRes, err := pDry.ProcessReferenceFile(nilContextForBoundaryTest(), &ReferenceFile{
		Format: formatData,
		Data:   []map[string]any{{"id": "ITEM-1"}},
	}, true)
	if err != nil {
		t.Fatalf("expected nil context to fall back to Background, got %v", err)
	}
	if dryRes.SuccessCount != 1 {
		t.Fatalf("expected SuccessCount=1, got %d", dryRes.SuccessCount)
	}

	ctx := context.Background()

	// 2. Create succeeds without an "id" string key -> empty ObjectID.
	createNoIDStub := &boundaryStorageStub{}
	resNoID, err := NewProcessor(createNoIDStub, "test").ProcessReferenceFile(ctx, &ReferenceFile{
		Format: formatOperations,
		Operations: []Operation{
			{Type: opTypeCreate, Object: map[string]any{"title": "no-id-object"}},
		},
	}, false)
	if err != nil {
		t.Fatalf("create without id failed: %v", err)
	}
	if resNoID.SuccessCount != 1 || resNoID.Operations[0].ObjectID != "" {
		t.Fatalf("expected empty ObjectID on create without id, got %+v", resNoID)
	}

	// 3. Create storage error branch.
	errCreate := errors.New("create storage failure")
	_, err = NewProcessor(&boundaryStorageStub{createErr: errCreate}, "test").ProcessReferenceFile(ctx, &ReferenceFile{
		Format:     formatOperations,
		Operations: []Operation{{Type: opTypeCreate, Object: map[string]any{"id": "C-1"}}},
	}, false)
	if !errors.Is(err, errCreate) {
		t.Fatalf("expected create storage error, got %v", err)
	}

	// 4. Update storage Read error branch.
	errRead := errors.New("read before update failure")
	_, err = NewProcessor(&boundaryStorageStub{readErr: errRead}, "test").ProcessReferenceFile(ctx, &ReferenceFile{
		Format:     formatOperations,
		Operations: []Operation{{Type: opTypeUpdate, ID: "U-1", Updates: map[string]any{"a": 1}}},
	}, false)
	if !errors.Is(err, errRead) {
		t.Fatalf("expected read error during update, got %v", err)
	}

	// 5. Update storage Update error branch (Read succeeds, Update fails).
	errUpdate := errors.New("update write failure")
	_, err = NewProcessor(&boundaryStorageStub{
		readObj:   map[string]any{"id": "U-2", "a": 1},
		updateErr: errUpdate,
	}, "test").ProcessReferenceFile(ctx, &ReferenceFile{
		Format:     formatOperations,
		Operations: []Operation{{Type: opTypeUpdate, ID: "U-2", Updates: map[string]any{"a": 2}}},
	}, false)
	if !errors.Is(err, errUpdate) {
		t.Fatalf("expected update write error, got %v", err)
	}

	// 6. Delete storage error branch.
	errDelete := errors.New("delete storage failure")
	_, err = NewProcessor(&boundaryStorageStub{deleteErr: errDelete}, "test").ProcessReferenceFile(ctx, &ReferenceFile{
		Format:     formatOperations,
		Operations: []Operation{{Type: opTypeDelete, ID: "D-1"}},
	}, false)
	if !errors.Is(err, errDelete) {
		t.Fatalf("expected delete storage error, got %v", err)
	}

	// 7. Get storage Read error branch.
	errGetRead := errors.New("get read failure")
	_, err = NewProcessor(&boundaryStorageStub{readErr: errGetRead}, "test").ProcessReferenceFile(ctx, &ReferenceFile{
		Format:     formatOperations,
		Operations: []Operation{{Type: opTypeGet, ID: "G-1"}},
	}, false)
	if !errors.Is(err, errGetRead) {
		t.Fatalf("expected get read error, got %v", err)
	}
}

func TestProcessor_BulkCreatePartialErrorsAndGetStringFallback(t *testing.T) {
	t.Parallel()

	stub := &boundaryStorageStub{
		bulkResult: &storage.BulkResult{
			SuccessCount: 1,
			FailureCount: 1,
			TotalCount:   2,
			Results: []map[string]any{
				{"id": 42}, // Non-string id exercises getString fallback returning "".
			},
			Errors: []storage.BulkOperationError{
				{
					Index:   1,
					ID:      "BAD-ITEM-2",
					Error:   errors.New("validation failed"),
					Message: "validation failed",
				},
			},
		},
	}

	res, err := NewProcessor(stub, "test").ProcessReferenceFile(context.Background(), &ReferenceFile{
		Format: formatData,
		Data: []map[string]any{
			{"title": "ok-without-string-id"},
			{"id": "BAD-ITEM-2"},
		},
	}, false)
	if err != nil {
		t.Fatalf("ProcessReferenceFile bulk partial failed: %v", err)
	}
	if res.SuccessCount != 1 || res.FailureCount != 1 || len(res.Operations) != 2 {
		t.Fatalf("unexpected bulk result counts: %+v", res)
	}
	if res.Operations[0].Status != statusSuccess || res.Operations[0].ObjectID != "" {
		t.Errorf("expected success op with empty ObjectID, got %+v", res.Operations[0])
	}
	errOp := res.Operations[1]
	if errOp.Status != statusError || errOp.ObjectID != "BAD-ITEM-2" || !strings.Contains(errOp.Error, "validation failed") || errOp.Index != 1 {
		t.Errorf("unexpected error op result: %+v", errOp)
	}
}

func TestLoadReferenceFile_InferDataAndTemplateFormats(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	dataPath := filepath.Join(dir, "infer-data.yaml")
	if err := fileutil.WriteFile(dataPath, []byte("data:\n  - id: D-1\n    title: Item One\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write infer-data.yaml: %v", err)
	}
	dataRef, err := LoadReferenceFile(dataPath)
	if err != nil {
		t.Fatalf("LoadReferenceFile(data) failed: %v", err)
	}
	if dataRef.Format != formatData || len(dataRef.Data) != 1 {
		t.Fatalf("expected inferred data format with 1 entry, got %+v", dataRef)
	}

	tplPath := filepath.Join(dir, "infer-template.yaml")
	tplYAML := "template:\n  variables:\n    - name: alpha\n  template:\n    title: ${name}\n"
	if err := fileutil.WriteFile(tplPath, []byte(tplYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write infer-template.yaml: %v", err)
	}
	tplRef, err := LoadReferenceFile(tplPath)
	if err != nil {
		t.Fatalf("LoadReferenceFile(template) failed: %v", err)
	}
	if tplRef.Format != formatTemplate || tplRef.Template == nil {
		t.Fatalf("expected inferred template format, got %+v", tplRef)
	}
}

func TestExpandTemplate_SliceUnresolvedVariableAndNestedMaps(t *testing.T) {
	t.Parallel()

	tpl := &Template{
		Variables: []map[string]any{
			{"env": "prod", "region": "us-east"},
		},
		Template: map[string]any{
			"tags": []any{
				"${env}",
				"${unresolved_var}",
				"static-tag",
				map[string]any{
					"region": "${region}",
					"keep":   "${still_missing}",
				},
			},
		},
	}

	expanded, err := tpl.ExpandTemplate()
	if err != nil {
		t.Fatalf("ExpandTemplate failed: %v", err)
	}
	if len(expanded) != 1 {
		t.Fatalf("expected 1 expanded object, got %d", len(expanded))
	}
	tags, ok := expanded[0]["tags"].([]any)
	if !ok || len(tags) != 4 {
		t.Fatalf("expected 4 tags, got %#v", expanded[0]["tags"])
	}
	if tags[0] != "prod" {
		t.Errorf("tags[0]: got %v, want prod", tags[0])
	}
	if tags[1] != "${unresolved_var}" {
		t.Errorf("tags[1]: got %v, want ${unresolved_var}", tags[1])
	}
	if tags[2] != "static-tag" {
		t.Errorf("tags[2]: got %v, want static-tag", tags[2])
	}
	nested, ok := tags[3].(map[string]any)
	if !ok {
		t.Fatalf("tags[3] expected map[string]any, got %T", tags[3])
	}
	if nested["region"] != "us-east" || nested["keep"] != "${still_missing}" {
		t.Errorf("unexpected nested map values: %+v", nested)
	}
}
