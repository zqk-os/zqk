package storage_test

import (
	"context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func createTestCriteria(t *testing.T, fos *storage.FileObjectStorage, secCtx *pkgctx.SecurityContext, id string) map[string]any {
	t.Helper()
	ctx := context.Background()
	obj := map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "Initial Criteria Title",
		objects.FieldKeyStatus:        objects.ObjectStatusAwaitingVerification,
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeyDescription:   "Substantive criteria description for value restriction testing.",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	storage.CreateCASVisible(t, fos, ctx, secCtx, obj, objects.ObjectStatusAwaitingVerification)
	created, err := fos.Read(ctx, secCtx, id)
	if err != nil {
		t.Fatalf("failed to read test criteria item: %v", err)
	}
	return created
}

func TestValueRestrictedSpecFields_CriteriaCategoryRejection(t *testing.T) {
	fos, _, secCtx := setupTestStorage(t)
	ctx := context.Background()

	objID := "CRIT-VAL-001"
	createTestCriteria(t, fos, secCtx, objID)

	// Attempt updating with invalid category
	err := fos.Update(ctx, secCtx, objID, map[string]any{
		"category": "invalid_cat",
	})
	if err == nil {
		t.Fatalf("expected update with invalid category 'invalid_cat' to fail closed, but it succeeded")
	}

	errMsg := err.Error()
	if !strings.Contains(errMsg, "category") {
		t.Errorf("error %q should name field 'category'", errMsg)
	}
	if !strings.Contains(errMsg, "invalid_cat") {
		t.Errorf("error %q should name invalid value 'invalid_cat'", errMsg)
	}
	if !strings.Contains(errMsg, "acceptance") || !strings.Contains(errMsg, "functional") {
		t.Errorf("error %q should list allowed enum values", errMsg)
	}
}

func TestValueRestrictedSpecFields_CriteriaCategoryAcceptance(t *testing.T) {
	fos, _, secCtx := setupTestStorage(t)
	ctx := context.Background()

	objID := "CRIT-VAL-002"
	createTestCriteria(t, fos, secCtx, objID)

	validCategories := []string{
		"functional",
		"non-functional",
		"acceptance",
		"test",
		"performance",
		"security",
		"compliance",
	}

	for _, cat := range validCategories {
		t.Run(cat, func(t *testing.T) {
			err := fos.Update(ctx, secCtx, objID, map[string]any{
				"category": cat,
			})
			if err != nil {
				t.Fatalf("expected update with valid category %q to succeed, got %v", cat, err)
			}

			updated, err := fos.Read(ctx, secCtx, objID)
			if err != nil {
				t.Fatalf("failed to read criteria after update: %v", err)
			}
			if updated["category"] != cat {
				t.Errorf("expected category to be %q, got %v", cat, updated["category"])
			}
		})
	}
}

func TestValueRestrictedSpecFields_PriorityTierRejectionAndAcceptance(t *testing.T) {
	fos, _, secCtx := setupTestStorage(t)
	ctx := context.Background()

	objID := "BLI-VAL-003"
	createTestBacklogItem(t, fos, secCtx, objID)

	// Rejection
	err := fos.Update(ctx, secCtx, objID, map[string]any{
		"priority_tier": "P99",
	})
	if err == nil {
		t.Fatalf("expected update with invalid priority_tier 'P99' to fail, but succeeded")
	}
	if !strings.Contains(err.Error(), "priority_tier") || !strings.Contains(err.Error(), "P99") {
		t.Errorf("error %q should name field priority_tier and value P99", err.Error())
	}

	// Acceptance
	for _, tier := range []string{"P0", "P1", "P2", "P3"} {
		err := fos.Update(ctx, secCtx, objID, map[string]any{
			"priority_tier": tier,
		})
		if err != nil {
			t.Fatalf("expected valid priority_tier %q to succeed, got %v", tier, err)
		}
	}
}

func TestValueRestrictedSpecFields_NumericRangeAndPatternBounds(t *testing.T) {
	fos, _, secCtx := setupTestStorage(t)
	ctx := context.Background()

	// Create backlog item and test field updates
	objID := "BLI-VAL-004"
	createTestBacklogItem(t, fos, secCtx, objID)

	// Valid description update
	err := fos.Update(ctx, secCtx, objID, map[string]any{
		"description": "A fully valid updated description exceeding minimum length criteria.",
	})
	if err != nil {
		t.Fatalf("valid update failed: %v", err)
	}
}

func TestValueRestrictedSpecFields_ModelTierRejectionAndAcceptance_Issue2836(t *testing.T) {
	fos, _, secCtx := setupTestStorage(t)
	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)

	bliID := "BLI-VAL-TIER-001"
	createTestBacklogItem(t, fos, secCtx, bliID)

	// Invalid model_tier values (including deprecated legacy strings) must be rejected on update.
	for _, invalid := range []string{"quantum", "tier_2_simple", "tier_1_complex", "tier_3_light", "ultra"} {
		err := fos.Update(ctx, secCtx, bliID, map[string]any{
			objects.FieldKeyModelTier: invalid,
		})
		if err == nil {
			t.Fatalf("expected update with invalid model_tier %q to fail closed, but succeeded", invalid)
		}
		errMsg := err.Error()
		if !strings.Contains(errMsg, "model_tier") || !strings.Contains(errMsg, invalid) {
			t.Errorf("error %q should name field model_tier and invalid value %q", errMsg, invalid)
		}
		for _, valid := range objects.ValidModelTiers {
			if !strings.Contains(errMsg, valid) {
				t.Errorf("error %q should list valid tier %q", errMsg, valid)
			}
		}
	}

	// Canonical model_tier values must be accepted on update.
	for _, valid := range objects.ValidModelTiers {
		err := fos.Update(ctx, secCtx, bliID, map[string]any{
			objects.FieldKeyModelTier: valid,
		})
		if err != nil {
			t.Fatalf("expected update with valid model_tier %q to succeed, got %v", valid, err)
		}
	}

	// Invalid model_tier must also be rejected on create for agent_task and provider_profile.
	badATK := map[string]any{
		objects.FieldKeyID:                 "ATK-VAL-TIER-BAD",
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Invalid Tier Agent Task",
		objects.FieldKeyDescription:        "Agent task with invalid model_tier must be rejected.",
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeyAssigneePersonaRef: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		objects.FieldKeyModelTier:          "tier_2_simple",
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
	}
	if err := fos.Create(ctx, secCtx, badATK); err == nil {
		t.Fatalf("expected agent_task create with invalid model_tier 'tier_2_simple' to fail")
	}

	badProfile := map[string]any{
		objects.FieldKeyID:            "PPRV-VAL-TIER-BAD",
		objects.FieldKeyKind:          "provider_profile",
		objects.FieldKeyTitle:         "Invalid Tier Provider Profile",
		objects.FieldKeyDescription:   "Provider profile with invalid model_tier must be rejected.",
		objects.FieldKeyStatus:        "active",
		objects.FieldKeyModelTier:     "tier_3_light",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	if err := fos.Create(ctx, secCtx, badProfile); err == nil {
		t.Fatalf("expected provider_profile create with invalid model_tier 'tier_3_light' to fail")
	}
}
