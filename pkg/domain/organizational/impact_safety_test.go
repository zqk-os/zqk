// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package organizational

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

type safetyRepo struct {
	readObj    map[string]any
	listByKind map[string][]map[string]any
	updatedObj map[string]any
}

func (r *safetyRepo) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	return r.readObj, nil
}

func (r *safetyRepo) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return nil
}

func (r *safetyRepo) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, obj map[string]any) error {
	r.updatedObj = obj
	return nil
}

func (r *safetyRepo) ListByKind(_ context.Context, _ *pkgctx.SecurityContext, kind string) ([]map[string]any, error) {
	return r.listByKind[kind], nil
}

func TestImpactAnalyzer_NilGuardsAndStringSliceRefs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var nilAnalyzer *ImpactAnalyzer
	if _, err := nilAnalyzer.AnalyzeChange(ctx, "OCH-1"); err == nil {
		t.Fatalf("expected error on nil analyzer")
	}

	nilRepoAnalyzer := NewImpactAnalyzer(nil, nil, nil)
	if _, err := nilRepoAnalyzer.AnalyzeChange(ctx, "OCH-1"); err == nil {
		t.Fatalf("expected error on nil storage repository")
	}

	nilReadAnalyzer := NewImpactAnalyzer(&safetyRepo{readObj: nil}, nil, nil)
	if _, err := nilReadAnalyzer.AnalyzeChange(ctx, "OCH-1"); err == nil {
		t.Fatalf("expected error when Read returns nil object")
	}

	// Verify []string affected_objects, []string object refs, and preserving existing []string impact_analysis_refs.
	repo := &safetyRepo{
		readObj: map[string]any{
			objects.FieldKeyID:         "OCH-STR-001",
			objects.FieldKeyKind:       objects.KindOrganizationalChange,
			objects.FieldKeyChangeType: "reorg",
			objects.FieldKeyAffectedObjects: map[string]any{
				"divisions": []string{"DIV-100"},
			},
			objects.FieldKeyImpactAnalysisRefs: []string{"IMP-EXISTING-001"},
		},
		listByKind: map[string][]map[string]any{
			objects.KindWorkstream: {
				{
					objects.FieldKeyID:          "WKS-001",
					objects.FieldKeyDivisionRef: []string{"domain:organizational:division:DIV-100"},
				},
			},
		},
	}

	ia := NewImpactAnalyzer(repo, nil, nil)
	impactID, err := ia.AnalyzeChange(ctx, "OCH-STR-001")
	if err != nil {
		t.Fatalf("AnalyzeChange failed: %v", err)
	}
	if impactID == "" {
		t.Fatalf("expected non-empty impactID")
	}
	refs, ok := repo.updatedObj[objects.FieldKeyImpactAnalysisRefs].([]any)
	if !ok || len(refs) != 2 || refs[0] != "IMP-EXISTING-001" || refs[1] != impactID {
		t.Fatalf("expected existing impact_analysis_refs preserved, got %#v", repo.updatedObj[objects.FieldKeyImpactAnalysisRefs])
	}
}
