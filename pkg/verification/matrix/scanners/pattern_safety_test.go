// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package scanners

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

func TestPatternScanner_DetectsSecretAfterLargeLineAndGuardsNil(t *testing.T) {
	var nilScanner *PatternScanner
	if _, err := nilScanner.Run(context.Background(), t.TempDir(), &matrix.FileEntry{Path: "a.go"}); err == nil {
		t.Fatal("expected error from nil PatternScanner")
	}

	scanner := NewPatternScanner("sec-check", DefaultPatternRules()...)
	if _, err := scanner.Run(context.Background(), t.TempDir(), nil); err == nil {
		t.Fatal("expected error from nil FileEntry")
	}

	// Build a file whose first line exceeds bufio.Scanner's default 64 KiB limit,
	// followed by a second line containing a hardcoded secret pattern.
	root := t.TempDir()
	longLine := "const blob = \"" + strings.Repeat("x", 80*1024) + "\"\n"
	secretLine := "const token = \"ghp_1234567890abcdefghij123456\"\n"
	if err := fileutil.WriteFile(filepath.Join(root, "big.go"), []byte(longLine+secretLine), paths.FilePerm600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	res, err := scanner.Run(context.Background(), root, &matrix.FileEntry{
		Path:  "big.go",
		Class: matrix.ClassSource,
	})
	if err != nil {
		t.Fatalf("unexpected scan error: %v", err)
	}
	if res.Status != matrix.CheckStatusFailed || len(res.Findings) == 0 {
		t.Fatalf("expected secret after >64KiB line to be detected, got status=%s findings=%d", res.Status, len(res.Findings))
	}

	// Cancelled context must fail closed.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanner.Run(cctx, root, &matrix.FileEntry{Path: "big.go", Class: matrix.ClassSource}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}
