// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package teleology

import "testing"

func TestEvaluateTeleologicalAlignment_SkipsBlankDomainEntries(t *testing.T) {
	t.Parallel()

	// Blank/whitespace entry in Prohibited must NOT refuse unrelated valid objects via strings.Contains(x, "").
	taxProh := &TaxonomyConfig{
		Enabled:    true,
		Prohibited: []string{"   ", "crypto_mining"},
		InScope:    []string{"kernel"},
		MissionRef: "MIS-001",
	}
	obj := map[string]any{
		"category": "kernel",
		"title":    "Kernel storage improvement",
	}
	receipt := EvaluateTeleologicalAlignment(obj, taxProh)
	if receipt.Status != "TELEOLOGICAL_ALIGNED" {
		t.Fatalf("expected TELEOLOGICAL_ALIGNED despite blank Prohibited entry, got %+v", receipt)
	}

	// Blank/whitespace entry in InScope must NOT match out-of-scope objects via strings.Contains(x, "").
	taxInScope := &TaxonomyConfig{
		Enabled:           true,
		InScope:           []string{"", "  ", "kernel"},
		StrictEnforcement: true,
		MissionRef:        "MIS-001",
	}
	outOfScope := map[string]any{
		"category": "social_media",
		"title":    "Unrelated social feature",
	}
	receipt2 := EvaluateTeleologicalAlignment(outOfScope, taxInScope)
	if receipt2.Status != "TELEOLOGICAL_DRIFT_REFUSED" {
		t.Fatalf("expected TELEOLOGICAL_DRIFT_REFUSED despite blank InScope entry, got %+v", receipt2)
	}
}
