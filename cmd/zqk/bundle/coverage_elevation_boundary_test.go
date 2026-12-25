// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package bundle

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgbundle "github.com/zqk-os/zqk/pkg/bundle"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errBundleWriter struct{}

func (errBundleWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("synthetic bundle write failure")
}

type failAfterCallsWriter struct {
	allowCalls int
	calls      int
}

func (w *failAfterCallsWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls > w.allowCalls {
		return 0, errors.New("synthetic delayed write failure")
	}
	return len(p), nil
}

type errYAMLMarshaler struct{}

func (errYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("synthetic yaml marshal failure")
}

func TestBundleCoverage_FlagAndContextErrorBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("openBundleContext_invalid_format_flag_type", func(t *testing.T) {
		cmd := &cobra.Command{Use: "test"}
		cmd.Flags().Int("format", 0, "")
		_, _, err := openBundleContext(cmd)
		require.Error(t, err)
	})

	t.Run("list_cmd_format_flag_error", func(t *testing.T) {
		cmd := newListCmd()
		cmd.ResetFlags()
		cmd.Flags().Int("format", 0, "")
		err := cmd.RunE(cmd, nil)
		require.Error(t, err)
	})

	t.Run("info_cmd_format_flag_error", func(t *testing.T) {
		cmd := newInfoCmd()
		cmd.ResetFlags()
		cmd.Flags().Int("format", 0, "")
		err := cmd.RunE(cmd, []string{"lang-go"})
		require.Error(t, err)
	})

	t.Run("install_cmd_file_flag_error", func(t *testing.T) {
		cmd := newInstallCmd()
		cmd.ResetFlags()
		cmd.Flags().Int("file", 0, "")
		err := cmd.RunE(cmd, nil)
		require.Error(t, err)
	})

	t.Run("parseBundleFormatFlag_missing_flag", func(t *testing.T) {
		cmd := &cobra.Command{Use: "validate"}
		_, err := parseBundleFormatFlag(cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read --format flag")
	})

	t.Run("runBundleValidate_missing_file_flag", func(t *testing.T) {
		cmd := &cobra.Command{Use: "validate"}
		err := runBundleValidate(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read --file flag")
	})
}

func TestBundleCoverage_ListFlushAndStructuredPayloadErrors(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	reg := pkgbundle.NewRegistry(tmpDir)
	require.NoError(t, reg.Install(&pkgbundle.LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "flush-pack",
		Language:      "go",
		Version:       "1.0.0",
		Description:   "Flush test",
	}))

	listCmd := newListCmd()
	cliapp.SetContext(listCmd, cliapp.ContextForProjectRoot(tmpDir))
	listCmd.SetOut(errBundleWriter{})
	listCmd.SetErr(new(bytes.Buffer))
	require.Error(t, listCmd.Execute())

	var buf bytes.Buffer
	handled, err := renderStructuredPayload(&buf, bundleFormatJSON, make(chan int))
	assert.True(t, handled)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal json report")

	handled, err = renderStructuredPayload(errBundleWriter{}, bundleFormatJSON, map[string]string{"ok": "1"})
	assert.True(t, handled)
	require.Error(t, err)

	handled, err = renderStructuredPayload(&buf, bundleFormatYAML, errYAMLMarshaler{})
	assert.True(t, handled)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal yaml report")

	handled, err = renderStructuredPayload(errBundleWriter{}, bundleFormatYAML, map[string]string{"ok": "1"})
	assert.True(t, handled)
	require.Error(t, err)
}

func TestBundleCoverage_ValidateAndVerifyRenderErrorBoundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	manifestPath := filepath.Join(tmpDir, "valid.yaml")
	require.NoError(t, fileutil.WriteFile(manifestPath, []byte(testValidBundleYAML), paths.FilePerm644))

	valCmd := newValidateCmd()
	valCmd.SetOut(errBundleWriter{})
	valCmd.SetErr(new(bytes.Buffer))
	valCmd.SetArgs([]string{"--file", manifestPath, "--format", "json"})
	require.Error(t, valCmd.Execute())

	verCmd := newVerifyCmd()
	cliapp.SetContext(verCmd, cliapp.ContextForProjectRoot(tmpDir))
	verCmd.SetOut(errBundleWriter{})
	verCmd.SetErr(new(bytes.Buffer))
	verCmd.SetArgs([]string{"--format", "json"})
	require.Error(t, verCmd.Execute())

	report := &pkgbundle.ManifestValidationReport{
		Name:     "lang-go",
		Language: "go",
		Version:  "1.0.0",
		Status:   pkgbundle.VerificationStatusFail,
		SHA256:   "abcdef0123456789",
		Errors:   []string{"missing directive"},
	}
	require.Error(t, renderManifestValidationReport(errBundleWriter{}, bundleFormatTable, report))

	// Measure exact writes produced by the table flush, then fail on the subsequent error line write.
	probe := &failAfterCallsWriter{allowCalls: 1000}
	noErrReport := &pkgbundle.ManifestValidationReport{
		Name:     report.Name,
		Language: report.Language,
		Version:  report.Version,
		Status:   report.Status,
		SHA256:   report.SHA256,
	}
	require.NoError(t, renderManifestValidationReport(probe, bundleFormatTable, noErrReport))
	require.Error(t, renderManifestValidationReport(&failAfterCallsWriter{allowCalls: probe.calls}, bundleFormatTable, report))

	// Embedded newline with an untabbed line flushes tabwriter during fmt.Fprintf.
	inlineFlushReport := &pkgbundle.ManifestValidationReport{
		Name:   "bad\nuntabbed\n",
		Status: pkgbundle.VerificationStatusFail,
	}
	require.Error(t, renderManifestValidationReport(errBundleWriter{}, bundleFormatTable, inlineFlushReport))

	audit := &pkgbundle.WorkspaceBundleAudit{
		Total:  1,
		Failed: 1,
		Bundles: []pkgbundle.BundleVerificationResult{
			{Name: "p1", Language: "go", Version: "1.0.0", Status: pkgbundle.VerificationStatusFail, Error: "corrupt"},
		},
	}
	require.Error(t, renderWorkspaceBundleAudit(errBundleWriter{}, bundleFormatTable, audit))

	inlineAudit := &pkgbundle.WorkspaceBundleAudit{
		Total:  1,
		Failed: 1,
		Bundles: []pkgbundle.BundleVerificationResult{
			{Name: "p1", Language: "go", Version: "1.0.0", Status: pkgbundle.VerificationStatusFail, Error: "line1\nuntabbed\n"},
		},
	}
	require.Error(t, renderWorkspaceBundleAudit(errBundleWriter{}, bundleFormatTable, inlineAudit))
}
