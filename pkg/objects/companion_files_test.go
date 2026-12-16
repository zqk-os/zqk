// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package objects

import (
	"strings"
	"testing"
)

func TestValidateCompanionFilePath_Valid(t *testing.T) {
	t.Parallel()
	validPaths := []string{
		"references/api.md",
		"scripts/check.sh",
		"templates/sub/config.yaml",
		"notes.txt",
		"references/SKILL.md", // nested SKILL.md is distinct from root SKILL.md
	}
	for _, p := range validPaths {
		got, err := ValidateCompanionFilePath(p)
		if err != nil {
			t.Errorf("ValidateCompanionFilePath(%q) unexpected error: %v", p, err)
		}
		if got != p {
			t.Errorf("ValidateCompanionFilePath(%q) = %q, want %q", p, got, p)
		}
	}
}

func TestValidateCompanionFilePath_RejectsInvalid(t *testing.T) {
	t.Parallel()
	invalidPaths := []struct {
		name string
		path string
	}{
		{"empty", ""},
		{"whitespace", "   "},
		{"parent_escape", "../secret.txt"},
		{"nested_parent_escape", "references/../../secret.txt"},
		{"dot_segment", "./references/api.md"},
		{"empty_segment", "references//api.md"},
		{"trailing_slash", "references/"},
		{"absolute_posix", "/etc/passwd"},
		{"drive_prefix", "C:/Windows/win.ini"},
		{"backslash", `references\api.md`},
		{"nul_byte", "references/api\x00.md"},
		{"skill_md_exact", "SKILL.md"},
		{"skill_md_case_insensitive", "skill.md"},
	}
	for _, tc := range invalidPaths {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, err := ValidateCompanionFilePath(tc.path); err == nil {
				t.Fatalf("expected error for %q, got %q", tc.path, got)
			}
		})
	}
}

func TestExtractCompanionFiles(t *testing.T) {
	t.Parallel()

	t.Run("nil_and_absent", func(t *testing.T) {
		if got, err := ExtractCompanionFiles(nil); err != nil || got != nil {
			t.Fatalf("nil obj: got (%v, %v), want (nil, nil)", got, err)
		}
		if got, err := ExtractCompanionFiles(map[string]any{"id": "ASK-1"}); err != nil || got != nil {
			t.Fatalf("absent field: got (%v, %v), want (nil, nil)", got, err)
		}
	})

	t.Run("string_map_and_any_map", func(t *testing.T) {
		objStr := map[string]any{
			FieldKeyCompanionFiles: map[string]string{
				"references/guide.md": "# Guide\n",
				"scripts/lint.sh":     "#!/bin/sh\necho ok\n",
			},
		}
		got, err := ExtractCompanionFiles(objStr)
		if err != nil {
			t.Fatalf("ExtractCompanionFiles(map[string]string) err: %v", err)
		}
		if len(got) != 2 || got["references/guide.md"] != "# Guide\n" {
			t.Fatalf("unexpected extracted map: %#v", got)
		}

		objAny := map[string]any{
			FieldKeyCompanionFiles: map[string]any{
				"references/guide.md": "# Guide\n",
			},
		}
		gotAny, err := ExtractCompanionFiles(objAny)
		if err != nil || gotAny["references/guide.md"] != "# Guide\n" {
			t.Fatalf("ExtractCompanionFiles(map[string]any) got (%#v, %v)", gotAny, err)
		}
	})

	t.Run("rejects_traversal_and_bad_types", func(t *testing.T) {
		badTraversal := map[string]any{
			FieldKeyCompanionFiles: map[string]any{
				"../escape.txt": "pwned",
			},
		}
		if _, err := ExtractCompanionFiles(badTraversal); err == nil {
			t.Fatal("expected traversal rejection")
		}

		badVal := map[string]any{
			FieldKeyCompanionFiles: map[string]any{
				"references/num.txt": 12345,
			},
		}
		if _, err := ExtractCompanionFiles(badVal); err == nil || !strings.Contains(err.Error(), "must be a string") {
			t.Fatalf("expected non-string value error, got: %v", err)
		}

		badType := map[string]any{
			FieldKeyCompanionFiles: []string{"references/a.md"},
		}
		if _, err := ExtractCompanionFiles(badType); err == nil {
			t.Fatal("expected non-map companion_files rejection")
		}
	})
}
