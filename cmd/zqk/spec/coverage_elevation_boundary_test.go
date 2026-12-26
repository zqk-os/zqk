package spec

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCoverageElevation_ReadBoolFlagAndResolveErrors(t *testing.T) {
	projectRoot, storageProvider := setupSpecTestProject(t)

	// 1. readBoolFlagIfPresent returns false, nil when cmd is nil or flag is absent.
	val, err := readBoolFlagIfPresent(nil, "raw")
	require.NoError(t, err)
	assert.False(t, val)

	bare := &cobra.Command{Use: "bare"}
	val, err = readBoolFlagIfPresent(bare, "raw")
	require.NoError(t, err)
	assert.False(t, val)

	// 2. Non-bool "raw" flag triggers readBoolFlagIfPresent error inside resolveSpecAndFields.
	cmdBadRaw := createSpecGetTestCommand(t, projectRoot, storageProvider, cli.FormatTable)
	badRawCmd := &cobra.Command{Use: "get"}
	badRawCmd.Flags().String("raw", "not-a-bool", "")
	badRawCmd.SetContext(cmdBadRaw.Context())
	cli.SetContext(badRawCmd, cli.GetContext(cmdBadRaw))
	proc, err := cli.NewProcessor(badRawCmd)
	require.NoError(t, err)

	_, _, _, err = resolveSpecAndFields(badRawCmd, proc, "widget")
	require.Error(t, err)

	// 3. Non-bool "required-only" flag triggers error inside runSpecFields after resolveSpecAndFields succeeds.
	specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.MkdirAll(specsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(specsDir, "alpha.yaml"),
		[]byte("schema_version: \"2.0.0\"\nontology: alpha\nfields:\n  id:\n    type: string\n"),
		paths.FilePerm644,
	))

	cmdSrc := createSpecFieldsTestCommand(t, projectRoot, storageProvider, cli.FormatTable)
	badReqCmd := &cobra.Command{Use: "fields"}
	badReqCmd.Flags().Bool("raw", false, "")
	badReqCmd.Flags().String("required-only", "not-a-bool", "")
	badReqCmd.SetContext(cmdSrc.Context())
	cli.SetContext(badReqCmd, cli.GetContext(cmdSrc))

	err = runSpecFields(badReqCmd, []string{"alpha"})
	require.Error(t, err)
}

func TestCoverageElevation_SpecGetAndFieldsStructuredFormats(t *testing.T) {
	projectRoot, storageProvider := setupSpecTestProject(t)
	specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.MkdirAll(specsDir, paths.DirPerm755))

	sampleSpec := `schema_version: "2.0.0"
ontology: "beacon"
description: "Structured format beacon spec"
traits:
  - "traceable"
fields:
  id:
    type: "string"
    validation:
      required: true
  summary:
    checklist:
      purpose: "This is an intentionally verbose checklist purpose string exceeding sixty characters for truncation testing."
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(specsDir, "beacon.yaml"), []byte(sampleSpec), paths.FilePerm644))

	// 1. spec get --format json & --format yaml hit structured output branch.
	outDir := filepath.Join(projectRoot, "spec-out")
	require.NoError(t, fileutil.MkdirAll(outDir, paths.DirPerm755))
	for _, fmtName := range []string{"json", "yaml"} {
		cmd := createSpecGetTestCommand(t, projectRoot, storageProvider, cli.FormatTable)
		if cmd.Flags().Lookup("format") == nil {
			cmd.Flags().StringP("format", "f", "", "")
		}
		if cmd.Flags().Lookup("output") == nil {
			cmd.Flags().StringP("output", "o", "", "")
		}
		outPath := filepath.Join(outDir, "get."+fmtName)
		require.NoError(t, cmd.Flags().Set("format", fmtName))
		require.NoError(t, cmd.Flags().Set("output", outPath))
		require.NoError(t, runSpecGet(cmd, []string{"beacon"}))
		raw, readErr := fileutil.ReadFile(outPath)
		require.NoError(t, readErr)
		if fmtName == "json" {
			var parsed map[string]any
			require.NoError(t, json.Unmarshal(raw, &parsed))
			assert.Equal(t, "beacon", parsed["ontology"])
		} else {
			assert.Contains(t, string(raw), "ontology: beacon")
		}
	}

	// 2. spec fields --format json & --format yaml hit structured output branch.
	for _, fmtName := range []string{"json", "yaml"} {
		cmd := createSpecFieldsTestCommand(t, projectRoot, storageProvider, cli.FormatTable)
		if cmd.Flags().Lookup("format") == nil {
			cmd.Flags().StringP("format", "f", "", "")
		}
		if cmd.Flags().Lookup("output") == nil {
			cmd.Flags().StringP("output", "o", "", "")
		}
		outPath := filepath.Join(outDir, "fields."+fmtName)
		require.NoError(t, cmd.Flags().Set("format", fmtName))
		require.NoError(t, cmd.Flags().Set("output", outPath))
		require.NoError(t, runSpecFields(cmd, []string{"beacon"}))
		raw, readErr := fileutil.ReadFile(outPath)
		require.NoError(t, readErr)
		assert.Contains(t, string(raw), "beacon")
	}
}

func TestCoverageElevation_CollectAndRenderSpecFieldsBoundaries(t *testing.T) {
	t.Parallel()

	longPurpose := strings.Repeat("a", 75)
	fieldsMap := map[string]any{
		"ignored_scalar": "not-a-map",
		"untyped_field": map[string]any{
			"checklist": map[string]any{
				"purpose": longPurpose,
			},
		},
		"req_field": map[string]any{
			"type": "string",
			"validation": map[string]any{
				"required": true,
			},
		},
	}

	items := collectSpecFieldItems(fieldsMap, false)
	require.Len(t, items, 2)
	assert.Equal(t, "req_field", items[0].Name)
	assert.True(t, items[0].Required)
	assert.Equal(t, "untyped_field", items[1].Name)
	assert.Equal(t, "unknown", items[1].Type)

	table := renderSpecFieldsTable(&objects.Spec{Ontology: "demo"}, items)
	assert.Contains(t, table, "unknown")
	assert.Contains(t, table, strings.Repeat("a", 57)+"...")
}

func TestCoverageElevation_RunSpecListErrorPaths(t *testing.T) {
	projectRoot, storageProvider := setupSpecTestProject(t)

	// 1. listSpecsFromFiles error when a parent path component is a regular file (ENOTDIR cross-OS).
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file-blocker"), paths.FilePerm644))
	cmdScanErr := createSpecListTestCommand(t, blockedRoot, storageProvider)
	err := runSpecList(cmdScanErr, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to list object specs")

	// 2. FormatOutput error when output target cannot be written (cross-OS file blocker).
	cmdFmtErr := createSpecListTestCommand(t, projectRoot, storageProvider)
	if cmdFmtErr.Flags().Lookup("output") == nil {
		cmdFmtErr.Flags().StringP("output", "o", "", "")
	}
	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644))
	require.NoError(t, cmdFmtErr.Flags().Set("output", filepath.Join(blockerFile, "specs.json")))
	err = runSpecList(cmdFmtErr, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "format output")
}
