//go:build unix

// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"fmt"
	"math"
	"syscall"
)

func statVolumeBytes(path string) (uint64, uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, fmt.Errorf("statfs %q: %w", path, err)
	}
	if stat.Bsize <= 0 {
		return 0, 0, fmt.Errorf("invalid filesystem block size %d for %q", stat.Bsize, path)
	}
	blockSize := uint64(stat.Bsize)
	totalBytes := saturatingMulUint64(stat.Blocks, blockSize)
	availBytes := saturatingMulUint64(stat.Bavail, blockSize)
	return totalBytes, availBytes, nil
}

func saturatingMulUint64(a, b uint64) uint64 {
	if a == 0 || b == 0 {
		return 0
	}
	if a > math.MaxUint64/b {
		return math.MaxUint64
	}
	return a * b
}
