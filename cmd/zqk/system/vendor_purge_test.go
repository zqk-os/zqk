// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cleanup"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// isolatedVendorPurgeProjectRoot returns a temporary project root for vendor-purge
// commands, so storage initialization stays out of the linked main checkout's
// protected .zqk state. Vendor-purge runs through cli.WithProcessor, which
// initializes storage through the global provider cache. That storage starts the
// write-behind worker, whose background WAL activity writes under .zqk/wal.
// Processor.Close only drains the Darwin sync queue and leaves that cached
// storage running, so stop and close it before t.TempDir removes the directory.
func isolatedVendorPurgeProjectRoot(t *testing.T) string {
	t.Helper()
	projectRoot := t.TempDir()
	t.Cleanup(func() {
		cache := storage.GetGlobalStorageProviderCache()
		provider, ok := cache.Get(projectRoot)
		if !ok || provider == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := provider.Shutdown(ctx); err != nil {
			t.Errorf("shutdown cached storage for %s: %v", projectRoot, err)
		}
		cache.Delete(projectRoot)
	})
	return projectRoot
}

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
	assert.Contains(t, out, "execute")
	assert.Contains(t, out, "confirm")
	assert.Contains(t, out, "vendor")
	assert.Contains(t, out, "never-unlink")
}

func seedVendorPurgeCursorHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(home, ".cursor", "chats"), 0o700))
	return home
}

func TestVendorPurgeCmd_DryRunListsPreservedAndCandidates(t *testing.T) {
	t.Parallel()

	home := seedVendorPurgeCursorHome(t)

	cmd := NewVendorPurgeCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(isolatedVendorPurgeProjectRoot(t)))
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
	scrubCandidates, ok := payload["scrub_candidates"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, scrubCandidates)

	assertAuditTelemetryShape(t, payload)
	assert.Equal(t, float64(len(preserved)), payload["preserved_count"])
	assert.Equal(t, float64(len(candidates)), payload["candidates_count"])
	assert.Equal(t, float64(len(scrubCandidates)), payload["scrub_candidates_count"])
	assert.Equal(t, float64(0), payload["purged_count"])
	purged, ok := payload["purged"].([]any)
	require.True(t, ok)
	assert.Empty(t, purged)
	skipped, ok := payload["skipped"].([]any)
	require.True(t, ok)
	assert.Equal(t, len(preserved), len(skipped))
	gates, ok := payload["gate_results"].([]any)
	require.True(t, ok)
	assert.Empty(t, gates)

	// Seeded disposable tree must still exist (no mutation).
	assert.DirExists(t, filepath.Join(home, ".cursor", "chats"))
}

func assertAuditTelemetryShape(t *testing.T, payload map[string]any) {
	t.Helper()
	for _, key := range []string{
		"mode",
		"preserved",
		"candidates",
		"scrub_candidates",
		"purged",
		"skipped",
		"gate_results",
		"preserved_count",
		"candidates_count",
		"scrub_candidates_count",
		"purged_count",
		"skipped_count",
	} {
		_, ok := payload[key]
		assert.Truef(t, ok, "audit telemetry missing field %q", key)
	}
}

func TestVendorPurgeAuditPayload_LiveStubFields(t *testing.T) {
	t.Parallel()

	plan, err := cleanup.DryRunPlan(cleanup.DryRunOptions{
		Home:    t.TempDir(),
		GOOS:    "darwin",
		Vendors: []string{"cursor"},
	})
	require.NoError(t, err)

	live := cleanup.BuildLivePurgeReport(plan, cleanup.LivePurgeOutcomes{
		GateResults: []cleanup.GateResult{
			{Gate: 1, Name: cleanup.GateNameProcessGroup, Passed: true},
			{Gate: 2, Name: cleanup.GateNameOpenAgentFD, Passed: true},
			{Gate: 3, Name: cleanup.GateNameWALStability, Passed: true},
			{Gate: 4, Name: cleanup.GateNameLockProbe, Passed: true},
		},
		Purged:  []string{plan.Candidates[0]},
		Mutated: true,
	})
	payload := vendorPurgeAuditPayload(live.CLIAuditMap())
	assert.Equal(t, "ok", payload["status"])
	assertAuditTelemetryShape(t, payload)
	assert.Equal(t, "live", payload["mode"])
	assert.Equal(t, false, payload["dry_run"])
	assert.Equal(t, true, payload["mutated"])
	assert.Equal(t, true, payload["gates_passed"])
	assert.Equal(t, 1, payload["purged_count"])
	assert.Equal(t, vendorPurgeNeverUnlinkWarning, payload["never_unlink_warning"])
}

func TestVendorPurgeCmd_UnknownVendorFailClosed(t *testing.T) {
	t.Parallel()
	// Acceptance: CRIT negative boundary — unknown --vendor fails closed (G15 tag in tests only).

	cmd := NewVendorPurgeCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(isolatedVendorPurgeProjectRoot(t)))
	cmd.SetArgs([]string{
		"--dry-run",
		"--vendor", "not-a-real-vendor",
		"--home", t.TempDir(),
		"-f", "json",
	})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown vendor")
	assert.Contains(t, err.Error(), "not-a-real-vendor")
}

func TestVendorPurgeCmd_LivePurgeRequiresConfirm(t *testing.T) {
	t.Parallel()
	// Acceptance: CRIT negative boundary — live purge without --confirm fails closed (G15 tag in tests only).

	// Bind storage initialization to a temporary project so it does not write
	// into the linked main checkout's protected .zqk state.
	projectRoot := isolatedVendorPurgeProjectRoot(t)

	cmd := NewVendorPurgeCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(projectRoot))
	cmd.SetArgs([]string{
		"--dry-run=false",
		"--home", t.TempDir(),
	})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), errVendorPurgeConfirmRequired)

	cmd = NewVendorPurgeCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(projectRoot))
	cmd.SetArgs([]string{
		"--execute",
		"--home", t.TempDir(),
	})
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), errVendorPurgeConfirmRequired)
}

func TestVendorPurgeCmd_LiveExecuteMutatesAfterConfirm(t *testing.T) {
	// Serial: overrides cleanup quiescence / FD / scrub hooks for deterministic live mutate.
	home := seedVendorPurgeCursorHome(t)
	chatsDB := filepath.Join(home, ".cursor", "chats", "ws", "sess", "store.db")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(chatsDB), 0o700))
	require.NoError(t, fileutil.WriteFile(chatsDB, []byte("chat"), 0o600))
	mcpPath := filepath.Join(home, ".cursor", "mcp.json")
	require.NoError(t, fileutil.WriteFile(mcpPath, []byte(`{"mcpServers":{}}`), 0o600))

	cleanup.SetOpenAgentFDsProbe(func(context.Context, string) (bool, error) { return false, nil })
	t.Cleanup(func() { cleanup.SetOpenAgentFDsProbe(nil) })
	cleanup.SetPathQuiescer(func(context.Context, string, time.Duration) (bool, error) { return true, nil })
	t.Cleanup(func() { cleanup.SetPathQuiescer(nil) })
	cleanup.SetScrubPath(func(context.Context, string) error { return nil })
	t.Cleanup(func() { cleanup.SetScrubPath(nil) })

	cmd := NewVendorPurgeCmd()
	// Bind storage initialization to a temporary project so it does not write
	// into the linked main checkout's protected .zqk state.
	cli.SetContext(cmd, cli.ContextForProjectRoot(isolatedVendorPurgeProjectRoot(t)))
	out := bytes.NewBuffer(nil)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), out))
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs([]string{
		"--execute",
		"--confirm",
		"--vendor", "cursor",
		"--os", "darwin",
		"--home", home,
		"-f", "json",
	})
	require.NoError(t, cmd.Execute())

	var payload map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
	assert.Equal(t, "ok", payload["status"])
	assert.Equal(t, false, payload["dry_run"])
	assert.Equal(t, "live", payload["mode"])
	assert.NoFileExists(t, chatsDB)
	assert.FileExists(t, mcpPath)
}

func TestVendorPurgeCmd_UnsupportedOSScopeFailClosed(t *testing.T) {
	t.Parallel()
	// Acceptance: CRIT negative boundary — unsupported --os fails closed (G15 tag in tests only).

	cmd := NewVendorPurgeCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(isolatedVendorPurgeProjectRoot(t)))
	cmd.SetArgs([]string{
		"--dry-run",
		"--os", "windows",
		"--home", t.TempDir(),
	})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported --os")
	assert.Contains(t, err.Error(), "windows")
}

func locateVendorPurgeOperatorGuide(t *testing.T) (checkoutRoot, guidePath, guide string) {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok, "runtime.Caller")
	dir := filepath.Dir(thisFile)
	for {
		candidate := filepath.Join(dir, "docs", "guides", "VENDOR_DATA_PURGE_OPERATOR_GUIDE.md")
		if st, err := fileutil.Stat(candidate); err == nil && !st.IsDir() {
			checkoutRoot = dir
			guidePath = candidate
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	require.NotEmpty(t, checkoutRoot, "must locate checkout containing vendor-data purge operator guide")
	guideBytes, err := fileutil.ReadFile(guidePath)
	require.NoError(t, err, "operator guide must exist at %s", guidePath)
	guide = string(guideBytes)
	return checkoutRoot, guidePath, guide
}

func assertNoPublicKernelIDLeaks(t *testing.T, guide string) {
	t.Helper()
	for _, leak := range []string{"BLI-", "REQ-", "PRI-", "TST-", "CRIT-", "GOAL-", "MIL-", "ACC-"} {
		assert.NotContains(t, guide, leak, "operator guide must not leak kernel ID prefix %s", leak)
	}
}

// TestVendorPurgeOperatorGuide_POLDOC001 seals operator docs: guide on disk, INDEX entry,
// never-unlink + dry-run + vendor scope language, and zero public kernel-ID leaks.
func TestVendorPurgeOperatorGuide_POLDOC001(t *testing.T) {
	t.Parallel()

	checkoutRoot, _, guide := locateVendorPurgeOperatorGuide(t)

	for _, token := range []string{
		"vendor-purge",
		"--dry-run",
		"--vendor",
		"never-unlink",
		"preserved",
		"candidates",
		"--no-session-persistence",
		"## Audit telemetry",
		"gate_results",
		"purged",
		"skipped",
		"mode",
	} {
		assert.Truef(t, strings.Contains(guide, token), "operator guide must mention %q", token)
	}

	assertNoPublicKernelIDLeaks(t, guide)

	indexBytes, err := fileutil.ReadFile(filepath.Join(checkoutRoot, "docs", "INDEX.md"))
	require.NoError(t, err, "docs/INDEX.md must exist")
	assert.Contains(t, string(indexBytes), "VENDOR_DATA_PURGE_OPERATOR_GUIDE.md",
		"docs/INDEX.md must list the vendor-data purge operator guide")

	guidesReadme, err := fileutil.ReadFile(filepath.Join(checkoutRoot, "docs", "guides", "README.md"))
	require.NoError(t, err, "docs/guides/README.md must exist")
	assert.Contains(t, string(guidesReadme), "VENDOR_DATA_PURGE_OPERATOR_GUIDE.md",
		"docs/guides/README.md must list the vendor-data purge operator guide")
}

// TestVendorPurgeOperatorGuide_PathCatalog documents disposable vs never-unlink paths
// per vendor from the vendor-data-purge filesystem map (G15 acceptance).
func TestVendorPurgeOperatorGuide_PathCatalog(t *testing.T) {
	t.Parallel()

	_, _, guide := locateVendorPurgeOperatorGuide(t)

	for _, token := range []string{
		"## Path catalog",
		"disposable",
		"never-unlink",
		"scrub-in-place",
		"Antigravity",
		"~/.gemini/antigravity",
		"mcp_config.json",
		"Cursor",
		"~/.cursor/chats",
		"~/.cursor/mcp.json",
		"state.vscdb",
		"Claude",
		"~/.claude/projects",
		".credentials.json",
	} {
		assert.Truef(t, strings.Contains(guide, token), "path catalog section must mention %q", token)
	}
	assertNoPublicKernelIDLeaks(t, guide)
}

// TestVendorPurgeOperatorGuide_QuiescenceProtocol documents the 4-gate process
// quiescence checklist operators must satisfy before mutation (G15 acceptance).
func TestVendorPurgeOperatorGuide_QuiescenceProtocol(t *testing.T) {
	t.Parallel()

	_, _, guide := locateVendorPurgeOperatorGuide(t)

	for _, token := range []string{
		"## Quiescence protocol",
		"Gate 1",
		"process-group",
		"Gate 2",
		"open FD",
		"cursor-agent",
		"Gate 3",
		"WAL",
		"-shm",
		"Gate 4",
		"BEGIN IMMEDIATE",
		"cmd.Wait()",
	} {
		assert.Truef(t, strings.Contains(guide, token), "quiescence section must mention %q", token)
	}
	assertNoPublicKernelIDLeaks(t, guide)
}

// TestVendorPurgeOperatorGuide_AtomicPurgeRecipes documents rename-then-unlink
// disposable epochs and unlocked SQLite/JSON scrub recipes (G15 acceptance).
func TestVendorPurgeOperatorGuide_AtomicPurgeRecipes(t *testing.T) {
	t.Parallel()

	_, _, guide := locateVendorPurgeOperatorGuide(t)

	normalized := strings.Join(strings.Fields(guide), " ")
	for _, token := range []string{
		"## Atomic purge recipes",
		"os.Rename",
		"RemoveAll",
		"same volume",
		"BEGIN IMMEDIATE",
		"busy_timeout",
		"cursorDiskKV",
		"composerData",
		"ItemTable",
		"projects[",
		".history",
		"VACUUM",
	} {
		haystack := guide
		if strings.Contains(token, " ") {
			haystack = normalized
		}
		assert.Truef(t, strings.Contains(haystack, token), "atomic purge section must mention %q", token)
	}
	assertNoPublicKernelIDLeaks(t, guide)
}
