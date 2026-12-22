// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestParseVendor_KnownAndUnknown(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"antigravity", "cursor", "claude", "Antigravity", "CURSOR"} {
		got, err := ParseVendor(id)
		require.NoError(t, err, "vendor %q", id)
		assert.NotEmpty(t, got)
	}

	_, err := ParseVendor("unknown-vendor")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown vendor")

	_, err = ParseVendor("")
	require.Error(t, err)
}

func TestDryRunPlan_FailClosedUnknownVendor(t *testing.T) {
	t.Parallel()

	_, err := DryRunPlan(DryRunOptions{
		Home:    t.TempDir(),
		GOOS:    "darwin",
		Vendors: []string{"not-a-vendor"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown vendor")
}

func TestDryRunPlan_ListsPreservedAndCandidatesWithoutMutation(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	cursorChats := filepath.Join(home, ".cursor", "chats", "ws", "sess")
	require.NoError(t, writeTreeFile(t, filepath.Join(cursorChats, "store.db"), "x"))
	require.NoError(t, writeTreeFile(t, filepath.Join(home, ".cursor", "mcp.json"), "{}"))

	report, err := DryRunPlan(DryRunOptions{
		Home:    home,
		GOOS:    "darwin",
		Vendors: []string{"cursor"},
	})
	require.NoError(t, err)
	require.NotNil(t, report)
	assert.True(t, report.DryRun)
	assert.Equal(t, []string{string(VendorCursor)}, report.Vendors)

	require.NotEmpty(t, report.Preserved, "never-unlink paths must be listed")
	require.NotEmpty(t, report.Candidates, "disposable wipe candidates must be listed")
	require.NotEmpty(t, report.ScrubCandidates, "scrub-in-place candidates must be listed")

	for _, p := range report.Preserved {
		assert.True(t, strings.HasPrefix(p, home), "preserved path %q must expand under home", p)
		assert.NotContains(t, p, "~")
	}
	for _, p := range report.Candidates {
		assert.True(t, strings.HasPrefix(p, home), "candidate path %q must expand under home", p)
		assert.NotContains(t, p, "~")
	}

	preservedSet := map[string]struct{}{}
	for _, p := range report.Preserved {
		preservedSet[p] = struct{}{}
	}
	for _, p := range report.Candidates {
		_, hit := preservedSet[p]
		assert.False(t, hit, "disposable path %q must not also be never-unlink", p)
	}

	assert.FileExists(t, filepath.Join(cursorChats, "store.db"))
	assert.FileExists(t, filepath.Join(home, ".cursor", "mcp.json"))
}

func TestDryRunPlan_OSScopeFiltersDarwinOnlyEntries(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	darwinReport, err := DryRunPlan(DryRunOptions{
		Home:    home,
		GOOS:    "darwin",
		Vendors: []string{"antigravity"},
	})
	require.NoError(t, err)

	linuxReport, err := DryRunPlan(DryRunOptions{
		Home:    home,
		GOOS:    "linux",
		Vendors: []string{"antigravity"},
	})
	require.NoError(t, err)

	hasLibrary := false
	for _, p := range append(append([]string{}, darwinReport.Preserved...), darwinReport.Candidates...) {
		if strings.Contains(p, "Library") {
			hasLibrary = true
			break
		}
	}
	assert.True(t, hasLibrary, "darwin plan should include ~/Library Antigravity paths")

	for _, p := range append(append([]string{}, linuxReport.Preserved...), linuxReport.Candidates...) {
		assert.NotContains(t, p, "Library", "linux plan must omit darwin Library paths")
	}
}

func TestDryRunPlan_DefaultVendorsAllKnown(t *testing.T) {
	t.Parallel()

	report, err := DryRunPlan(DryRunOptions{
		Home: t.TempDir(),
		GOOS: runtime.GOOS,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		string(VendorAntigravity),
		string(VendorCursor),
		string(VendorClaude),
	}, report.Vendors)
	assert.NotEmpty(t, report.Preserved)
	assert.NotEmpty(t, report.Candidates)
}

func TestDryRunPlan_DefaultsCommaDedupAndEmptyVendorRejection(t *testing.T) {
	t.Parallel()

	// Empty Home and GOOS fall back to UserHomeDir and runtime.GOOS.
	defaultReport, err := DryRunPlan(DryRunOptions{})
	require.NoError(t, err)
	assert.NotEmpty(t, defaultReport.Home)
	assert.Equal(t, runtime.GOOS, defaultReport.GOOS)

	// Comma-separated vendors with duplicates and blank tokens deduplicate cleanly.
	dedupReport, err := DryRunPlan(DryRunOptions{
		Home:    t.TempDir(),
		GOOS:    "darwin",
		Vendors: []string{"cursor, antigravity, ", "cursor"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{string(VendorCursor), string(VendorAntigravity)}, dedupReport.Vendors)

	// All-blank vendor slice fails closed.
	_, err = DryRunPlan(DryRunOptions{
		Home:    t.TempDir(),
		GOOS:    "darwin",
		Vendors: []string{" ,  "},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown vendor")

	// dedupeSorted handles empty and duplicate slices.
	assert.Empty(t, dedupeSorted(nil))
	assert.Equal(t, []string{"a", "b"}, dedupeSorted([]string{"a", "a", "b"}))
}

func writeTreeFile(t *testing.T, path, body string) error {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fileutil.WriteFile(path, []byte(body), 0o600)
}
