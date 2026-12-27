package object

import (
	stdctx "context"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const nonTTYOverrideReason = "Operator blocked by this guard; record the gap for later review"

// nonTTYOverrideCase runs `object update <id> args...` from a non-TTY shell.
// wantDebt lists text the single recorded technical_debt must contain; empty means none is recorded.
type nonTTYOverrideCase struct {
	name     string
	id       string
	args     []string
	wantErr  []string
	notErr   []string
	wantDebt []string
}

func nonTTYOverrideCases() []nonTTYOverrideCase {
	reason := "--reason-code=" + nonTTYOverrideReason
	status := []string{"--field", "status=archived", "--override"}
	provenance := []string{"--field", "created_at=2020-01-01T00:00:00Z", "--override"}
	return []nonTTYOverrideCase{
		{name: "lifecycle field records debt and refuses", id: "BLI-OVR-STATUS", args: append(status, reason),
			wantErr: []string{"lifecycle", "Recorded technical debt", "not applied"}, wantDebt: []string{"BLI-OVR-STATUS", objects.FieldKeyStatus, "manual status update guard", nonTTYOverrideReason}},
		{name: "provenance field records debt and refuses", id: "BLI-OVR-PROV", args: append(provenance, reason),
			wantErr: []string{objects.FieldKeyCreatedAt, "system provenance field guard", "Recorded technical debt", "not applied"}, notErr: []string{"lifecycle"},
			wantDebt: []string{"BLI-OVR-PROV", objects.FieldKeyCreatedAt, "system provenance field guard", nonTTYOverrideReason}},
		{name: "reference field records debt and refuses", id: "BLI-OVR-REF", args: []string{"--field", `requirement_refs=["REQ-1"]`, "--override", reason},
			wantErr: []string{"requirement_refs", "reference field guard", "Recorded technical debt", "not applied"}, notErr: []string{"lifecycle"},
			wantDebt: []string{"BLI-OVR-REF", "requirement_refs", "reference field guard", nonTTYOverrideReason}},
		{name: "missing reason refused without debt", id: "BLI-OVR-NOREASON", args: status, wantErr: []string{"--reason-code is required"}},
		{name: "short reason refused without debt", id: "BLI-OVR-SHORT", args: append(status, "--reason-code=too short"),
			wantErr: []string{"--reason-code must be at least 30 characters"}},
		{name: "few-word reason refused without debt", id: "BLI-OVR-WORDS", args: append(provenance, "--reason-code=averyveryverylongsinglewordreasonwithnospaces"),
			wantErr: []string{"minimum 5 words"}},
		{name: "dry-run lifecycle field records nothing", id: "BLI-OVR-DRY-STATUS", args: append(status, reason, "--dry-run"),
			wantErr: []string{"lifecycle", "no technical debt was recorded"}},
		{name: "dry-run provenance field records nothing", id: "BLI-OVR-DRY-PROV", args: append(provenance, reason, "--dry-run"),
			wantErr: []string{objects.FieldKeyCreatedAt, "no technical debt was recorded"}, notErr: []string{"lifecycle"}},
	}
}

func TestUpdateOverride_NonTTYRecordsDebtWithoutApplying_3488(t *testing.T) {
	useNonTTYStdinForOverride(t)
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	for _, tc := range nonTTYOverrideCases() {
		t.Run(tc.name, func(t *testing.T) {
			storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI(tc.id, "Override "+tc.id), objectStatusPlanned)
			before := snapshotParityObjects(t, provider, secCtx, []string{tc.id})
			debtBefore := countTechnicalDebt(t, tempDir, provider, secCtx)

			out, err := executeObjectCommand(t, tempDir, provider, append([]string{"update", tc.id}, tc.args...)...)

			require.Error(t, err, "override must exit non-zero; output: %s", out)
			for _, want := range tc.wantErr {
				assert.Contains(t, err.Error(), want)
			}
			for _, unwanted := range tc.notErr {
				assert.NotContains(t, err.Error(), unwanted)
			}
			assert.Equal(t, before, snapshotParityObjects(t, provider, secCtx, []string{tc.id}), "refused override must not apply the change")
			assertNonTTYOverrideDebt(t, tempDir, provider, secCtx, tc, debtBefore, err.Error(), out)
		})
	}
}

func assertNonTTYOverrideDebt(t *testing.T, root string, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, tc nonTTYOverrideCase, debtBefore int, errMsg, out string) {
	t.Helper()
	if len(tc.wantDebt) == 0 {
		assert.Equal(t, debtBefore, countTechnicalDebt(t, root, provider, secCtx), "no technical debt may be recorded")
		return
	}
	require.Equal(t, debtBefore+1, countTechnicalDebt(t, root, provider, secCtx), "exactly one technical debt must be recorded")
	debt := technicalDebtNaming(t, root, provider, secCtx, tc.id)
	require.NotNil(t, debt, "recorded debt must name %s", tc.id)
	debtText := objects.GetString(debt, objects.FieldKeyTitle) + " " + objects.GetString(debt, objects.FieldKeyDescription)
	for _, want := range tc.wantDebt {
		assert.Contains(t, debtText, want)
	}
	debtID := objects.GetString(debt, objects.FieldKeyID)
	assert.Contains(t, errMsg, debtID, "refusal must cite the recorded debt ID")
	assert.Contains(t, out, debtID, "the recorded debt ID must be printed")
}

func technicalDebtNaming(t *testing.T, root string, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, targetID string) map[string]any {
	t.Helper()
	for _, id := range technicalDebtIDs(t, root, provider, secCtx) {
		debt, err := provider.Read(stdctx.Background(), secCtx, id)
		require.NoError(t, err)
		if strings.Contains(objects.GetString(debt, objects.FieldKeyDescription), targetID) {
			return debt
		}
	}
	return nil
}

func TestUpdateHelp_DocumentsNonTTYOverrideDebtPath_3488(t *testing.T) {
	tempDir, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	out, err := executeObjectCommand(t, tempDir, provider, "update", "--help")
	require.NoError(t, err)
	assert.Contains(t, out, "Without an interactive TTY")
	assert.Contains(t, out, "technical_debt")
	assert.Contains(t, out, "not applied")
}

func useNonTTYStdinForOverride(t *testing.T) {
	t.Helper()
	t.Setenv(zqkenv.EnvCI().Name(), "")
	t.Setenv(zqkenv.ExecSource().Name(), "")
	r, w, err := os.Pipe()
	require.NoError(t, err)
	origIn := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = origIn
		assert.NoError(t, w.Close())
		assert.NoError(t, r.Close())
	})
}
