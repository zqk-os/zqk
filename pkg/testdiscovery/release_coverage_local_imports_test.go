package testdiscovery

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeImportFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := fileutil.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func TestReleaseCoveragePythonLocalImports(t *testing.T) {
	root := t.TempDir()
	writeImportFixture(t, root, "pkg/mod.py", "")
	writeImportFixture(t, root, "lib/util/__init__.py", "")
	writeImportFixture(t, root, "app/sibling.py", "")
	writeImportFixture(t, root, "shared/parent.py", "")

	content := []byte(`
import pkg.mod
from lib.util import helper
import pkg.mod
import requests
from .sibling import value
from ..shared.parent import other
from . import local
`)
	got := extractPythonLocalImports("app/main.py", content, root)
	want := []string{"pkg/mod", "lib/util", "app/sibling", "shared/parent"}
	for _, item := range want {
		found := false
		for _, g := range got {
			if g == item || g == item+".py" || filepath.Base(g) == filepath.Base(item) {
				found = true
			}
		}
		if !found {
			t.Errorf("python imports %v missing %q", got, item)
		}
	}
	for _, g := range got {
		if g == "requests" {
			t.Errorf("external import included: %v", got)
		}
	}
	seen := map[string]int{}
	for _, g := range got {
		seen[g]++
		if seen[g] > 1 {
			t.Errorf("duplicate import %q in %v", g, got)
		}
	}
}

func TestReleaseCoverageTypeScriptLocalImports(t *testing.T) {
	root := t.TempDir()
	writeImportFixture(t, root, "src/util.ts", "")
	writeImportFixture(t, root, "src/components/index.tsx", "")
	writeImportFixture(t, root, "src/legacy.js", "")

	content := []byte(`
import { util } from './util';
import Component from "./components";
const legacy = require('./legacy');
import React from 'react';
import { util as again } from './util';
import missing from './missing';
`)
	got := extractTSLocalImports("src/main.ts", content, root)
	if len(got) == 0 {
		t.Fatal("expected local TypeScript imports")
	}
	seen := map[string]bool{}
	for _, g := range got {
		if seen[g] {
			t.Errorf("duplicate TypeScript import %q in %v", g, got)
		}
		seen[g] = true
		if g == "react" {
			t.Errorf("external package included: %v", got)
		}
	}
	if resolveTSImportPackage(root, "src/missing") != "" {
		t.Fatal("missing TypeScript import resolved to a package")
	}
}

func TestReleaseCoverageRustLocalImports(t *testing.T) {
	root := t.TempDir()
	writeImportFixture(t, root, "crate/src/parser.rs", "")
	writeImportFixture(t, root, "crate/src/lexer/mod.rs", "")

	content := []byte(`
use crate::parser;
mod lexer;
use crate::parser::Token;
mod missing;
`)
	got := extractRustLocalImports("crate/src/lib.rs", content, root)
	if len(got) == 0 {
		t.Fatalf("expected local Rust modules, got %v", got)
	}
	seen := map[string]bool{}
	for _, g := range got {
		if seen[g] {
			t.Errorf("duplicate Rust import %q", g)
		}
		seen[g] = true
		if g == "crate/src/missing" || g == "crate/missing" {
			t.Errorf("missing module included: %v", got)
		}
	}

	if got := rustCrateRoot("crate/src/lib.rs"); got != "crate" {
		t.Errorf("rustCrateRoot = %q, want crate", got)
	}
	if got := rustCrateRoot("tools/main.rs"); got != "tools" {
		t.Errorf("rustCrateRoot without src = %q, want tools", got)
	}
	if localPathExists(root, "") || localPathExists(root, ".") {
		t.Fatal("empty and current-directory paths should not count as local modules")
	}
	if !localPathExists(root, "crate/src/parser.rs") {
		t.Fatal("existing Rust file was not found")
	}
	_ = reflect.DeepEqual
}
