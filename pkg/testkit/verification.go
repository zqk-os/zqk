package testkit

import (
	"context"
	"fmt"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/verification"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// SignTestCaseCompletion computes SHA-256 hashes of the supplied artifacts/files
// and updates the test_case object's verification_hash and status to complete.
func SignTestCaseCompletion(ctx context.Context, testCaseID string, artifacts []string) error {
	// Prefer TestRoot under tests so inherited ZQK_PROJECT_ROOT (Local CI worktree) cannot
	// resolve artifacts against the wrong tree. TRACK: .
	projectRoot := zqkenv.ProjectRoot().Get()
	if testRoot := zqkenv.TestRoot().Get(); testRoot != "" && (zqkenv.IsInTest() || projectRoot == "") {
		projectRoot = testRoot
	}
	if projectRoot == "" {
		return fmt.Errorf("project root not set")
	}

	finalHash, err := verification.ComputeTestCaseHash(projectRoot, artifacts)
	if err != nil {
		return err
	}

	// Update the test_case object via the shared storage provider cache
	store, err := storage.GetGlobalStorageProviderCache().GetOrCreate(ctx, projectRoot)
	if err != nil {
		return fmt.Errorf("failed to resolve storage provider: %w", err)
	}
	secCtx := pkgctx.NewSystemSecurityContext()

	updates := map[string]any{
		objects.FieldKeyStatus:               objects.ObjectStatusComplete,
		objects.FieldKeyVerifiedArtifactRefs: artifacts,
		objects.FieldKeyVerificationHash:     finalHash,
	}

	err = store.Update(ctx, secCtx, testCaseID, updates)
	if err != nil {
		return fmt.Errorf("failed to update test_case %s: %w", testCaseID, err)
	}

	return nil
}
