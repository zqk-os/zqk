// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestVendorPurgeCmd_RegisteredAndHelp(t *testing.T) {
	t.Parallel()
	// Acceptance: CRIT static floor — vendor-purge dry-run entrypoint registered (G15 tag in tests only).

	sys := NewSystemCmd()
	found, _, err := sys.Find([]string{"vendor-purge"})
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.Equal(t, "vendor-purge", found.Name())
	assert.True(t, found.Hidden, "vendor-purge is maintenance-only and should be hidden from default system help")

	cmd := NewVendorPurgeCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})
	require.NoError(t, cmd.Execute())
	out := buf.String()
	assert.Contains(t, out, "dry-run")
	assert.Contains(t, out, "vendor")
	assert.Contains(t, out, "never-unlink")
}

func TestVendorPurgeCmd_DryRunListsPreservedAndCandidates(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(home, ".cursor", "chats"), 0o700))

	cmd := NewVendorPurgeCmd()
	out := bytes.NewBuffer(nil)
	// WriteOutput uses logging.GetCommandOutputWriter(ctx), not SetOut alone.
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), out))
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs([]string{
		"--dry-run",
		"--vendor", "cursor",
		"--os", "darwin",
		"--home", home,
		"-f", "json",
	})
	require.NoError(t, cmd.Execute())

	var payload map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
	assert.Equal(t, "ok", payload["status"])
	assert.Equal(t, true, payload["dry_run"])
	assert.Equal(t, "dry_run", payload["mode"])

	preserved, ok := payload["preserved"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, preserved)
	candidates, ok := payload["candidates"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, candidates)

	// Seeded disposable tree must still exist (no mutation).
	assert.DirExists(t, filepath.Join(home, ".cursor", "chats"))
}

func TestVendorPurgeCmd_UnknownVendorFailClosed(t *testing.T) {
	t.Parallel()

	cmd := NewVendorPurgeCmd()
	cmd.SetArgs([]string{
		"--dry-run",
		"--vendor", "not-a-real-vendor",
		"--home", t.TempDir(),
		"-f", "json",
	})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown vendor")
}

func TestVendorPurgeCmd_LivePurgeFailClosed(t *testing.T) {
	t.Parallel()

	cmd := NewVendorPurgeCmd()
	cmd.SetArgs([]string{
		"--dry-run=false",
		"--home", t.TempDir(),
	})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "dry-run")
}
