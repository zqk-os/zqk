// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package workflowpack

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	_ "github.com/zqk-os/zqk/packs/workflow/bldr_instance_v1"
	_ "github.com/zqk-os/zqk/packs/workflow/bldr_lifecycle_v1"
	_ "github.com/zqk-os/zqk/packs/workflow/bldr_v2"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// Name is the pack id the composition root links.
	Name = "workflow"
	// SpecDir is the object spec directory this pack owns.
	SpecDir = "packs/workflow/specs"
	// LifecycleDir is the lifecycle directory this pack owns.
	LifecycleDir = "packs/workflow/lifecycles"
	// OmitBuildTag drops this pack from the zqk composition root.
	OmitBuildTag = "zqk_omit_workflowpack"
)

// ErrUnknownKind is returned when an unsupported kind is queried.
var ErrUnknownKind = errors.New("unknown kind for workflow pack")

// getwd allows mocking fileutil.Getwd in tests for error path verification.
var getwd = fileutil.Getwd

// absPath allows mocking filepath.Abs in tests for error path verification.
var absPath = filepath.Abs

// PackInfo provides structured metadata about the workflow pack.
type PackInfo struct {
	Name         string   `json:"name"`
	SpecDir      string   `json:"spec_dir"`
	LifecycleDir string   `json:"lifecycle_dir"`
	OmitBuildTag string   `json:"omit_build_tag"`
	Kinds        []string `json:"kinds"`
}

// Kinds are the object kinds this pack owns.
func Kinds() []string {
	return []string{
		"workflow",
	}
}

// HasKind reports whether the given object kind belongs to this pack.
func HasKind(kind string) bool {
	for _, k := range Kinds() {
		if k == kind {
			return true
		}
	}
	return false
}

// ValidateKind checks if kind is supported by this pack, returning ErrUnknownKind or nil.
func ValidateKind(kind string) error {
	if !HasKind(kind) {
		return fmt.Errorf("%w: %q", ErrUnknownKind, kind)
	}
	return nil
}

// Info returns the PackInfo descriptor for the workflow pack.
func Info() PackInfo {
	return PackInfo{
		Name:         Name,
		SpecDir:      SpecDir,
		LifecycleDir: LifecycleDir,
		OmitBuildTag: OmitBuildTag,
		Kinds:        Kinds(),
	}
}

func resolveKindPath(baseDir, dir, file string) string {
	rel := filepath.Join(dir, file)
	if baseDir == "" {
		return rel
	}
	return filepath.Join(baseDir, rel)
}

// SpecPath returns the relative or resolved path to the spec file for a kind.
// If baseDir is non-empty, the returned path is joined with baseDir.
func SpecPath(baseDir, kind string) (string, error) {
	if err := ValidateKind(kind); err != nil {
		return "", err
	}
	return resolveKindPath(baseDir, SpecDir, kind+".yaml"), nil
}

// LifecyclePath returns the relative or resolved path to the lifecycle file for a kind.
// If baseDir is non-empty, the returned path is joined with baseDir.
func LifecyclePath(baseDir, kind string) (string, error) {
	if err := ValidateKind(kind); err != nil {
		return "", err
	}
	return resolveKindPath(baseDir, LifecycleDir, kind+"_lifecycle.yaml"), nil
}

// VerifyKindFiles validates that spec and lifecycle files for the specified kinds
// exist under baseDir and are readable.
func VerifyKindFiles(baseDir string, kinds []string) error {
	for _, kind := range kinds {
		if err := ValidateKind(kind); err != nil {
			return fmt.Errorf("workflow pack kind error: %w", err)
		}
		specPath := resolveKindPath(baseDir, SpecDir, kind+".yaml")
		specInfo, err := fileutil.Stat(specPath)
		if err != nil {
			return fmt.Errorf("workflow pack spec for %q missing or unreadable: %w", kind, err)
		}
		if specInfo.IsDir() {
			return fmt.Errorf("workflow pack spec for %q is a directory: %s", kind, specPath)
		}
		lifecyclePath := resolveKindPath(baseDir, LifecycleDir, kind+"_lifecycle.yaml")
		lcInfo, err := fileutil.Stat(lifecyclePath)
		if err != nil {
			return fmt.Errorf("workflow pack lifecycle for %q missing or unreadable: %w", kind, err)
		}
		if lcInfo.IsDir() {
			return fmt.Errorf("workflow pack lifecycle for %q is a directory: %s", kind, lifecyclePath)
		}
	}
	return nil
}

// VerifyFiles validates that all spec and lifecycle files owned by this pack
// exist under baseDir and are readable.
func VerifyFiles(baseDir string) error {
	return VerifyKindFiles(baseDir, Kinds())
}

// ResolveModuleRoot searches up from startDir (or current working directory if empty)
// to find the root of the repository containing go.mod with the zqk module declaration.
func ResolveModuleRoot(startDir string) (string, error) {
	dir := strings.TrimSpace(startDir)
	if dir == "" {
		cwd, err := getwd()
		if err != nil {
			return "", fmt.Errorf("resolve module root getwd: %w", err)
		}
		dir = cwd
	} else if !filepath.IsAbs(dir) {
		abs, err := absPath(dir)
		if err != nil {
			return "", fmt.Errorf("resolve module root abs %q: %w", startDir, err)
		}
		dir = abs
	}
	for dir = filepath.Clean(dir); ; dir = filepath.Dir(dir) {
		if isZQKModuleDir(dir) {
			return dir, nil
		}
		if filepath.Dir(dir) == dir {
			return "", fmt.Errorf("module root containing github.com/zqk-os/zqk not found starting from %s", startDir)
		}
	}
}

func isZQKModuleDir(dir string) bool {
	data, err := fileutil.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return false
	}
	firstLine := strings.SplitN(string(data), "\n", 2)[0]
	return strings.TrimSpace(firstLine) == "module github.com/zqk-os/zqk"
}

// VerifyPackInRepo locates the module root starting from startDir and verifies all pack files.
func VerifyPackInRepo(startDir string) error {
	root, err := ResolveModuleRoot(startDir)
	if err != nil {
		return err
	}
	return VerifyFiles(root)
}
