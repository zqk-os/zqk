package packagereadme

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGenerateIndex_InternalSubpackagesGoModAndBoundaries(t *testing.T) {
	t.Parallel()

	// Unknown target fails closed.
	if _, err := GenerateIndex(t.TempDir(), "cmd"); err == nil || !strings.Contains(err.Error(), "unknown package README catalog target") {
		t.Fatalf("expected unknown target error, got %v", err)
	}

	// Missing base directory returns empty content without error.
	emptyRoot := t.TempDir()
	content, err := GenerateIndex(emptyRoot, TargetInternal)
	if err != nil || content != "" {
		t.Fatalf("missing target dir: content=%q err=%v", content, err)
	}

	// Non-directory base target returns an error.
	fileTargetRoot := t.TempDir()
	pkgAsFile := filepath.Join(fileTargetRoot, TargetPkg)
	if err := fileutil.WriteFile(pkgAsFile, []byte("not a dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write pkg file: %v", err)
	}
	if _, err := GenerateIndex(fileTargetRoot, TargetPkg); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("expected not-a-directory error, got %v", err)
	}

	// Repo root pointing to a regular file triggers non-NotExist Stat error (ENOTDIR).
	notDirRoot := filepath.Join(t.TempDir(), "repo-file")
	if err := fileutil.WriteFile(notDirRoot, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write repo-file: %v", err)
	}
	if _, err := GenerateIndex(notDirRoot, TargetPkg); err == nil {
		t.Fatal("expected stat error when repoRoot is a regular file")
	}

	// collectCatalogPackageInfos returns error when baseDir is not readable as a directory.
	if _, err := collectCatalogPackageInfos(notDirRoot, "example.com/pkg"); err == nil {
		t.Fatal("expected collectCatalogPackageInfos error on non-directory path")
	}

	// Full internal target with go.mod, README, >3 subpackages, 2 subpackages, fallback description,
	// symlinked subdir (skipped), and long description (>60 runes) for tree hint truncation.
	root := t.TempDir()
	writeCatalogFile(t, filepath.Join(root, "go.mod"), "module example.com/custom-kernel\n\ngo 1.24\n")

	// Package with README, long description (>60 runes), and 4 subpackages (+2 more formatting).
	richPkg := filepath.Join(root, "internal", "rich")
	writeCatalogFile(t, filepath.Join(richPkg, "rich.go"), "package rich\n")
	writeCatalogFile(t, filepath.Join(richPkg, "README.md"), "# Rich\n\nThis package orchestrates deterministic catalog indexing across many modular subpackages and surfaces.\n")
	for _, sub := range []string{"sub1", "sub2", "sub3", "sub4"} {
		writeCatalogFile(t, filepath.Join(richPkg, sub, sub+".go"), "package "+sub+"\n")
	}

	// Package with 2 subpackages (comma-joined without "+N more") and fallback description.
	fbPkg := filepath.Join(root, "internal", "agentfeed")
	writeCatalogFile(t, filepath.Join(fbPkg, "agentfeed.go"), "package agentfeed\n")
	writeCatalogFile(t, filepath.Join(fbPkg, "alpha", "alpha.go"), "package alpha\n")
	writeCatalogFile(t, filepath.Join(fbPkg, "beta", "beta.go"), "package beta\n")

	// Symlinked directory under internal/ must be skipped cleanly.
	outsideDir := filepath.Join(root, "outside-pkg")
	writeCatalogFile(t, filepath.Join(outsideDir, "outside.go"), "package outside\n")
	if err := fileutil.Symlink(outsideDir, filepath.Join(root, "internal", "linkedpkg")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}

	rendered, err := GenerateIndex(root, TargetInternal)
	if err != nil {
		t.Fatalf("GenerateIndex internal: %v", err)
	}
	for _, want := range []string{
		"# Internal Packages Directory",
		"## Internal Packages Index",
		"import \"example.com/custom-kernel/internal/codegen\"",
		"sub1, sub2, +2 more",
		"alpha, beta",
		"✅ [README](./rich/README.md)",
		"Bidirectional agent message feed",
		"│   └── sub4/",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered internal index missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "linkedpkg") {
		t.Errorf("symlinked package directory must be excluded from catalog:\n%s", rendered)
	}

	// go.mod without a module line falls back to defaultModulePath.
	noModRoot := t.TempDir()
	writeCatalogFile(t, filepath.Join(noModRoot, "go.mod"), "// comment only\nmodule   \ngo 1.24\n")
	if got := modulePathFromGoMod(noModRoot); got != defaultModulePath {
		t.Fatalf("modulePathFromGoMod without module = %q, want %q", got, defaultModulePath)
	}
}

func TestDetectDriftAndSync_MissingUnchangedAndInvalidTargets(t *testing.T) {
	t.Parallel()

	// Invalid targets rejected by both DetectDrift and Sync.
	if _, err := DetectDrift(t.TempDir(), []string{"invalid"}); err == nil {
		t.Fatal("expected DetectDrift invalid target error")
	}
	if _, err := Sync(t.TempDir(), SyncOptions{Targets: []string{"invalid"}}); err == nil {
		t.Fatal("expected Sync invalid target error")
	}

	// Missing README produces a missing-catalog finding; missing internal dir is skipped cleanly.
	root := t.TempDir()
	writeSamplePkg(t, root, TargetPkg, "alpha", "provides deterministic alpha helpers for drift tests.")

	findings, err := DetectDrift(root, []string{TargetPkg, TargetInternal})
	if err != nil {
		t.Fatalf("DetectDrift missing readme: %v", err)
	}
	if len(findings) != 1 || !strings.Contains(findings[0].Message, "missing pkg/README.md") {
		t.Fatalf("expected missing pkg/README.md finding, got %#v", findings)
	}

	// First Sync creates pkg/README.md and skips absent internal/.
	res1, err := Sync(root, SyncOptions{Targets: []string{TargetPkg, TargetInternal}})
	if err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	if len(res1.Updated) != 1 || res1.Updated[0] != "pkg/README.md" {
		t.Fatalf("expected pkg/README.md updated, got %#v", res1)
	}

	// Second Sync reports unchanged.
	res2, err := Sync(root, SyncOptions{Targets: []string{TargetPkg, TargetInternal}})
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if len(res2.Unchanged) != 1 || res2.Unchanged[0] != "pkg/README.md" || len(res2.Updated) != 0 {
		t.Fatalf("expected unchanged sync result, got %#v", res2)
	}
}

func TestDetectDriftAndSync_DirectoryAndPermissionErrors(t *testing.T) {
	t.Parallel()

	// Non-directory base target propagates GenerateIndex errors through DetectDrift and Sync.
	badTargetRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badTargetRoot, TargetPkg), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatalf("write pkg file: %v", err)
	}
	if _, err := DetectDrift(badTargetRoot, []string{TargetPkg}); err == nil {
		t.Fatal("expected DetectDrift error when pkg is a file")
	}
	if _, err := Sync(badTargetRoot, SyncOptions{Targets: []string{TargetPkg}}); err == nil {
		t.Fatal("expected Sync error when pkg is a file")
	}

	// README.md as a directory causes a non-NotExist ReadFile error in both DetectDrift and Sync.
	dirReadmeRoot := t.TempDir()
	writeSamplePkg(t, dirReadmeRoot, TargetPkg, "alpha", "provides alpha helpers for directory readme test.")
	if err := fileutil.MkdirAll(filepath.Join(dirReadmeRoot, TargetPkg, "README.md"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir README.md: %v", err)
	}
	if _, err := DetectDrift(dirReadmeRoot, []string{TargetPkg}); err == nil {
		t.Fatal("expected DetectDrift error when README.md is a directory")
	}
	if _, err := Sync(dirReadmeRoot, SyncOptions{Targets: []string{TargetPkg}}); err == nil {
		t.Fatal("expected Sync error when README.md is a directory")
	}

	// Permission-denied paths (non-root environments): Sync write failure, unreadable pkg dir, unreadable subpkg dir.
	if os.Geteuid() != 0 {
		roRoot := t.TempDir()
		writeSamplePkg(t, roRoot, TargetPkg, "alpha", "provides alpha helpers for readonly sync test.")
		pkgDir := filepath.Join(roRoot, TargetPkg)
		if err := fileutil.Chmod(pkgDir, 0o555); err != nil {
			t.Fatalf("chmod pkg readonly: %v", err)
		}
		t.Cleanup(func() {
			if err := fileutil.Chmod(pkgDir, paths.DirPerm755); err != nil {
				t.Errorf("restore pkg dir permissions: %v", err)
			}
		})
		if _, err := Sync(roRoot, SyncOptions{Targets: []string{TargetPkg}}); err == nil {
			t.Fatal("expected Sync write error in read-only target directory")
		}

		unreadableRoot := t.TempDir()
		unreadablePkg := filepath.Join(unreadableRoot, TargetPkg, "locked")
		writeSamplePkg(t, unreadableRoot, TargetPkg, "locked", "provides locked helpers.")
		if err := fileutil.Chmod(unreadablePkg, 0o000); err != nil {
			t.Fatalf("chmod unreadable pkg: %v", err)
		}
		t.Cleanup(func() {
			if err := fileutil.Chmod(unreadablePkg, paths.DirPerm755); err != nil {
				t.Errorf("restore unreadable pkg permissions: %v", err)
			}
		})
		if _, err := GenerateIndex(unreadableRoot, TargetPkg); err == nil {
			t.Fatal("expected GenerateIndex error for unreadable package directory")
		}

		unreadableSubRoot := t.TempDir()
		subDir := filepath.Join(unreadableSubRoot, TargetPkg, "parent", "lockedsub")
		writeCatalogFile(t, filepath.Join(unreadableSubRoot, TargetPkg, "parent", "parent.go"), "package parent\n")
		writeCatalogFile(t, filepath.Join(subDir, "sub.go"), "package lockedsub\n")
		if err := fileutil.Chmod(subDir, 0o000); err != nil {
			t.Fatalf("chmod unreadable subpkg: %v", err)
		}
		t.Cleanup(func() {
			if err := fileutil.Chmod(subDir, paths.DirPerm755); err != nil {
				t.Errorf("restore unreadable subpkg permissions: %v", err)
			}
		})
		if _, err := inspectPackage(filepath.Join(unreadableSubRoot, TargetPkg), "parent", "example.com/pkg"); err == nil {
			t.Fatal("expected inspectPackage error for unreadable subpackage directory")
		}
	}
}

func TestDescriptionAndDirHasGoFiles_EdgeBoundaries(t *testing.T) {
	t.Parallel()

	// dirHasGoFiles skips nested dirs, AppleDouble files, and symlinks to .go files.
	dir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(dir, "nested"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	writeCatalogFile(t, filepath.Join(dir, "._ghost.go"), "appledouble")
	outsideGo := filepath.Join(t.TempDir(), "outside.go")
	writeCatalogFile(t, outsideGo, "package outside\n")
	if err := fileutil.Symlink(outsideGo, filepath.Join(dir, "linked.go")); err != nil {
		t.Fatalf("symlink go file: %v", err)
	}
	hasGo, err := dirHasGoFiles(dir)
	if err != nil || hasGo {
		t.Fatalf("dirHasGoFiles with only ignored entries = (%v, %v), want (false, nil)", hasGo, err)
	}

	// extractReadmeDescription returns empty when README only has headings, metadata, and short lines.
	shortReadme := filepath.Join(t.TempDir(), "README.md")
	writeCatalogFile(t, shortReadme, "# Title\n**Status**: Active\nStatus: OK\n---\n```\ncode\n```\n[!badge]\nshort\n")
	if got := extractReadmeDescription(shortReadme); got != "" {
		t.Fatalf("expected empty description for metadata-only README, got %q", got)
	}

	// extractGoDocComment handles star-prefixed block comments, filtered-only comments, and unreadable files.
	docDir := t.TempDir()
	writeCatalogFile(t, filepath.Join(docDir, "a_filtered.go"), "// Copyright 2026 Example\n// SPDX-License-Identifier: Apache-2.0\npackage sample\n")
	writeCatalogFile(t, filepath.Join(docDir, "b_star.go"), "/*\n * Package sample provides star-prefixed block comment documentation.\n */\npackage sample\n")
	got := extractGoDocComment(docDir)
	if !strings.Contains(got, "Star-prefixed block comment documentation.") {
		t.Fatalf("expected star-prefixed block comment extraction, got %q", got)
	}

	if os.Geteuid() != 0 {
		unreadableDir := t.TempDir()
		unreadableFile := filepath.Join(unreadableDir, "doc.go")
		writeCatalogFile(t, unreadableFile, "// Package sample unreadable.\npackage sample\n")
		writeCatalogFile(t, filepath.Join(unreadableDir, "fallback.go"), "// Package sample provides readable fallback documentation.\npackage sample\n")
		if err := fileutil.Chmod(unreadableFile, 0o000); err != nil {
			t.Fatalf("chmod unreadable doc.go: %v", err)
		}
		t.Cleanup(func() {
			if err := fileutil.Chmod(unreadableFile, paths.FilePerm644); err != nil {
				t.Errorf("restore unreadable doc.go permissions: %v", err)
			}
		})
		gotFallback := extractGoDocComment(unreadableDir)
		if !strings.Contains(gotFallback, "Readable fallback documentation.") {
			t.Fatalf("expected fallback after unreadable doc.go, got %q", gotFallback)
		}
	}
}
