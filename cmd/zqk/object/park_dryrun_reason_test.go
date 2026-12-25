package object

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	testParkReasonDeferral   = "Evaluating deferral"
	testParkReasonSuperseded = "Superseded by newer decision"
	testParkWhitespaceReason = "   "
	testParkInvalidTarget    = "invalid_stage"
	testParkFlagFormat       = "--format"
	testParkFormatJSON       = "json"
	testParkFlagToArg        = "--to"
	testParkFlagDryRunArg    = "--dry-run"
	testParkFlagReasonArg    = "--reason"
	testParkSpecBoolType     = "bool"
	testParkSpecStringType   = "string"
)

type parkSpecDoc struct {
	Flags []struct {
		Name    string `yaml:"name"`
		Type    string `yaml:"type"`
		Default any    `yaml:"default"`
	} `yaml:"flags"`
	Help struct {
		Examples []struct {
			Command string `yaml:"command"`
		} `yaml:"examples"`
	} `yaml:"help"`
}

func parkTestContexts() (context.Context, *pkgctx.SecurityContext) {
	return storage.WithCLIOperation(pkgctx.NewSystemContext()), pkgctx.NewSystemSecurityContext()
}

func seedParkTestBLI(t *testing.T, provider storage.ObjectStorageProvider, id, status string) {
	t.Helper()
	ctx, secCtx := parkTestContexts()
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Park Dry-Run and Reason Test BLI",
		objects.FieldKeyDescription:   "Backlog item seeded to verify object park --dry-run and --reason ergonomics.",
		objects.FieldKeyStatus:        status,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyPriority:      "medium",
	}, status)
}

func readObjectStatusForParkTest(t *testing.T, provider storage.ObjectStorageProvider, id string) string {
	t.Helper()
	ctx, secCtx := parkTestContexts()
	obj, err := provider.Read(ctx, secCtx, id)
	require.NoError(t, err)
	return objects.GetString(obj, objects.FieldKeyStatus)
}

func TestParkDryRunReason_StaticFloor_FlagsAndSpec(t *testing.T) {
	t.Parallel()

	cmd := NewParkCmd()
	dryRunFlag := cmd.Flags().Lookup(parkFlagDryRun)
	require.NotNil(t, dryRunFlag, "NewParkCmd must expose --dry-run")
	require.Equal(t, testParkSpecBoolType, dryRunFlag.Value.Type())
	require.Equal(t, "false", dryRunFlag.DefValue)

	reasonFlag := cmd.Flags().Lookup(parkFlagReason)
	require.NotNil(t, reasonFlag, "NewParkCmd must expose --reason")
	require.Equal(t, testParkSpecStringType, reasonFlag.Value.Type())
	require.Equal(t, emptyValue, reasonFlag.DefValue)

	toFlag := cmd.Flags().Lookup(parkFlagTo)
	require.NotNil(t, toFlag, "NewParkCmd must expose --to")
	require.NotEmpty(t, toFlag.Annotations[cobra.BashCompOneRequiredFlag], "--to must remain required")

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	specPath := filepath.Join(filepath.Dir(thisFile), "..", "..", "..", ".zqk", "cli", "specs", "object", "park_command.yaml")
	raw, err := fileutil.ReadFile(specPath)
	require.NoError(t, err)

	var spec parkSpecDoc
	require.NoError(t, yaml.Unmarshal(raw, &spec))

	flagTypes := make(map[string]string, len(spec.Flags))
	for _, f := range spec.Flags {
		flagTypes[f.Name] = f.Type
	}
	require.Equal(t, testParkSpecBoolType, flagTypes[parkFlagDryRun])
	require.Equal(t, testParkSpecStringType, flagTypes[parkFlagReason])
}

func TestParkDryRunReason_DryRunPreviewsWithoutMutatingStorage(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	bliID := "BLI-PARK-DRYRUN-001"
	seedParkTestBLI(t, provider, bliID, objects.ObjectStatusExploring)

	out, err := executeObjectCommandWithFormat(
		t, tempDir, provider, cli.FormatJSON,
		parkOpName, bliID,
		testParkFlagToArg, objects.ObjectStatusDeferred,
		testParkFlagDryRunArg,
		testParkFlagReasonArg, testParkReasonDeferral,
		testParkFlagFormat, testParkFormatJSON,
	)
	require.NoError(t, err, "dry-run park output: %s", out)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &payload), "output: %s", out)
	require.Equal(t, true, payload[parkFieldDryRun])
	require.Equal(t, testParkReasonDeferral, payload[parkFieldReason])
	require.Equal(t, objects.ObjectStatusDeferred, payload[parkFieldTo])
	require.Contains(t, payload[parkFieldCluster], bliID)

	parkedEntries, ok := payload[parkFieldParked].([]any)
	require.True(t, ok)
	require.Len(t, parkedEntries, 1)
	entry, ok := parkedEntries[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, bliID, entry[objects.FieldKeyID])
	require.Equal(t, objects.ObjectStatusExploring, entry[parkFieldFromStatus])
	require.Equal(t, objects.ObjectStatusDeferred, entry[objects.FieldKeyStatus])

	require.Equal(t, objects.ObjectStatusExploring, readObjectStatusForParkTest(t, provider, bliID))
}

func TestParkDryRunReason_ApplyWithAndWithoutReason(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	withReasonID := "BLI-PARK-REASON-001"
	withoutReasonID := "BLI-PARK-NOREASON-002"
	seedParkTestBLI(t, provider, withReasonID, objects.ObjectStatusExploring)
	seedParkTestBLI(t, provider, withoutReasonID, objects.ObjectStatusExploring)

	outWith, err := executeObjectCommandWithFormat(
		t, tempDir, provider, cli.FormatJSON,
		parkOpName, withReasonID,
		testParkFlagToArg, objects.ObjectStatusArchived,
		testParkFlagReasonArg, testParkReasonSuperseded,
		testParkFlagFormat, testParkFormatJSON,
	)
	require.NoError(t, err, "park with reason output: %s", outWith)

	var payloadWith map[string]any
	require.NoError(t, json.Unmarshal([]byte(outWith), &payloadWith), "output: %s", outWith)
	require.Equal(t, testParkReasonSuperseded, payloadWith[parkFieldReason])
	_, hasDryRun := payloadWith[parkFieldDryRun]
	require.False(t, hasDryRun, "non-dry-run output must omit dry_run")
	require.Equal(t, objects.ObjectStatusArchived, readObjectStatusForParkTest(t, provider, withReasonID))

	outWithout, err := executeObjectCommandWithFormat(
		t, tempDir, provider, cli.FormatJSON,
		parkOpName, withoutReasonID,
		testParkFlagToArg, objects.ObjectStatusArchived,
		testParkFlagFormat, testParkFormatJSON,
	)
	require.NoError(t, err, "park without reason output: %s", outWithout)

	var payloadWithout map[string]any
	require.NoError(t, json.Unmarshal([]byte(outWithout), &payloadWithout), "output: %s", outWithout)
	_, hasReason := payloadWithout[parkFieldReason]
	require.False(t, hasReason, "omitting --reason must omit reason field for backwards compatibility")
	require.Equal(t, objects.ObjectStatusArchived, readObjectStatusForParkTest(t, provider, withoutReasonID))
}

func TestParkDryRunReason_NegativeBoundaries_FailClosedWithoutMutation(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	exploringID := "BLI-PARK-NEG-001"
	archivedID := "BLI-PARK-NEG-002"
	seedParkTestBLI(t, provider, exploringID, objects.ObjectStatusExploring)
	seedParkTestBLI(t, provider, archivedID, objects.ObjectStatusArchived)

	_, errInvalid := executeObjectCommandWithFormat(
		t, tempDir, provider, cli.FormatJSON,
		parkOpName, exploringID,
		testParkFlagToArg, testParkInvalidTarget,
		testParkFlagDryRunArg,
	)
	require.Error(t, errInvalid)
	require.Equal(t, objects.ObjectStatusExploring, readObjectStatusForParkTest(t, provider, exploringID))

	_, errBlankReason := executeObjectCommandWithFormat(
		t, tempDir, provider, cli.FormatJSON,
		parkOpName, exploringID,
		testParkFlagToArg, objects.ObjectStatusDeferred,
		testParkFlagReasonArg, testParkWhitespaceReason,
	)
	require.Error(t, errBlankReason)
	require.Contains(t, errBlankReason.Error(), parkFlagReason)
	require.Equal(t, objects.ObjectStatusExploring, readObjectStatusForParkTest(t, provider, exploringID))

	_, errNoEdge := executeObjectCommandWithFormat(
		t, tempDir, provider, cli.FormatJSON,
		parkOpName, archivedID,
		testParkFlagToArg, objects.ObjectStatusDeferred,
		testParkFlagDryRunArg,
	)
	require.Error(t, errNoEdge)
	require.Equal(t, objects.ObjectStatusArchived, readObjectStatusForParkTest(t, provider, archivedID))
}
