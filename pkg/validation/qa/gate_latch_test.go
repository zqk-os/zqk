package qa

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	testLatchBacklogItemID    = "BLI-LATCH-ALL-PASS"
	testValidGoContent        = "package valid\n"
	testCleanFileName         = "valid_clean.go"
	testErrSignerFailed       = "NewAuditorSigner failed"
	testErrGatePassedExpected = "expected VerifyComplete to pass all 3 latches"
)

func TestAuditorGate_LatchCountdownSequenceDedicated(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	tmpDir := t.TempDir()

	store := newMockQASuccessStore()

	signer, err := NewAuditorSigner("")
	require.NoError(t, err, testErrSignerFailed)

	store.objs[AuditorKeyID] = map[string]any{
		objects.FieldKeyID:          AuditorKeyID,
		objects.FieldKeyDescription: signer.PublicKey(),
	}

	cleanFile := filepath.Join(tmpDir, testCleanFileName)
	err = fileutil.WriteFile(cleanFile, []byte(testValidGoContent), 0644)
	require.NoError(t, err)

	store.objs[testLatchBacklogItemID] = map[string]any{
		objects.FieldKeyID:        testLatchBacklogItemID,
		objects.FieldKeyKind:      objects.KindBacklogItem,
		objects.FieldKeyArtifacts: []any{cleanFile},
	}

	status := objects.ObjectStatusSuccess
	data := []byte(testLatchBacklogItemID + status)
	sig, err := signer.Sign(data)
	require.NoError(t, err)

	qaObj, err := buildQASuccessObject(testLatchBacklogItemID, sig, signer.PublicKey())
	require.NoError(t, err)
	qaObj[objects.FieldKeyStatus] = status

	err = store.Create(ctx, secCtx, qaObj)
	require.NoError(t, err)

	err = gateVerify(ctx, store, testLatchBacklogItemID)
	require.NoError(t, err, testErrGatePassedExpected)
}

func gateVerify(ctx context.Context, store *mockQASuccessStore, itemID string) error {
	gate := NewAuditorGate(store)
	return gate.VerifyComplete(ctx, itemID)
}

func TestAuditorGate_LatchRemediationErrors(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	store := newMockQASuccessStore()

	signer, err := NewAuditorSigner("")
	require.NoError(t, err, testErrSignerFailed)
	store.objs[AuditorKeyID] = map[string]any{
		objects.FieldKeyID:          AuditorKeyID,
		objects.FieldKeyDescription: signer.PublicKey(),
	}

	// Latch 1: missing artifacts field names 'artifacts' and 'object update' without mentioning qa verify.
	const missingArtID = "BLI-LATCH1-MSG"
	store.objs[missingArtID] = map[string]any{
		objects.FieldKeyID:   missingArtID,
		objects.FieldKeyKind: objects.KindBacklogItem,
	}
	err1 := gateVerify(ctx, store, missingArtID)
	require.Error(t, err1)
	assert.True(t, errors.Is(err1, ErrMissingDeliverables))
	assert.Contains(t, err1.Error(), "latch 1 failed")
	assert.Contains(t, err1.Error(), "artifacts")
	assert.Contains(t, err1.Error(), "object update "+missingArtID+" --field artifacts=")
	assert.NotContains(t, err1.Error(), "qa verify")

	// Latch 2: missing QASuccess names real truth-sentinel issuance command and qa.AuditorService.
	cleanFile := filepath.Join(tmpDir, testCleanFileName)
	require.NoError(t, fileutil.WriteFile(cleanFile, []byte(testValidGoContent), 0644))
	const missingQASID = "BLI-LATCH2-MSG"
	store.objs[missingQASID] = map[string]any{
		objects.FieldKeyID:        missingQASID,
		objects.FieldKeyKind:      objects.KindBacklogItem,
		objects.FieldKeyArtifacts: []any{cleanFile},
	}
	err2 := gateVerify(ctx, store, missingQASID)
	require.Error(t, err2)
	assert.Contains(t, err2.Error(), "system truth-sentinel --once --ids "+missingQASID)
	assert.Contains(t, err2.Error(), "qa.AuditorService")
	assert.NotContains(t, err2.Error(), "qa verify")
}
