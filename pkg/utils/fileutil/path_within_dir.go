// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package fileutil

import (
	"path/filepath"
	"strings"
)

const (
	currentDirRelToken = "."
	parentDirRelToken  = ".."
)

// IsPathWithinDir reports whether target is equal to dir or resides inside dir.
func IsPathWithinDir(target, dir string) bool {
	if target == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel == currentDirRelToken || (rel != parentDirRelToken && !strings.HasPrefix(rel, parentDirRelToken+string(filepath.Separator)))
}
