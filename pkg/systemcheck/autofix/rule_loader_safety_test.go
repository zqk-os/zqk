// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package autofix

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/storage"
)

type stubAutofixStorage struct {
	storage.ObjectStorageProvider
}

func TestAutoFixRuleLoader_NilReceiverAndDefensiveSliceCopy(t *testing.T) {
	var nilLoader *AutoFixRuleLoader
	if rules, err := nilLoader.GetRules("/tmp", nil); err != nil || rules != nil {
		t.Fatalf("expected (nil, nil) from nil loader, got (%v, %v)", rules, err)
	}
	nilLoader.InvalidateCache("/tmp")

	// Pre-populate cache and verify GetRules returns an isolated copy.
	loader := NewAutoFixRuleLoader()
	loader.cache["/proj"] = []RuleEntry{
		{AppliesToKind: "goal", FixCommandTemplate: "cmd-a", Enabled: true},
	}
	got, err := loader.GetRules("/proj", &stubAutofixStorage{})
	if err != nil || len(got) != 1 {
		t.Fatalf("expected 1 cached rule, got len=%d err=%v", len(got), err)
	}
	got[0].FixCommandTemplate = "mutated-by-caller"

	gotAgain, err := loader.GetRules("/proj", &stubAutofixStorage{})
	if err != nil || len(gotAgain) != 1 {
		t.Fatalf("expected 1 cached rule on second call, got len=%d err=%v", len(gotAgain), err)
	}
	if gotAgain[0].FixCommandTemplate != "cmd-a" {
		t.Fatalf("caller mutation corrupted cached rule slice: got %q", gotAgain[0].FixCommandTemplate)
	}
}

func TestSubstituteFixCommandPlaceholders_SinglePassNoDoubleExpansion(t *testing.T) {
	// If message contains literal "{object_id}", single-pass replacement must NOT expand it.
	for i := 0; i < 30; i++ {
		got := SubstituteFixCommandPlaceholders(
			"echo {message} --id {object_id}",
			"goal", "cat", 1, "rule-1", "literal {object_id} token", "GOAL-99", "title",
		)
		want := "echo literal {object_id} token --id GOAL-99"
		if got != want {
			t.Fatalf("double-substitution detected on iter %d: got %q, want %q", i, got, want)
		}
	}
}
