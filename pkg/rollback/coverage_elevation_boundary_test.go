// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package rollback

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDeepCloneStateAndValue_AllCompositeTypesAndNil(t *testing.T) {
	t.Parallel()

	if clonedNil := deepCloneState(nil); clonedNil != nil {
		t.Fatalf("expected nil clone for nil map, got %v", clonedNil)
	}

	src := map[string]any{
		"scalar": "alpha",
		"nested_map": map[string]any{
			"inner_key": "inner_val",
			"deep_list": []any{"x", map[string]string{"k": "v"}},
		},
		"string_map": map[string]string{
			"env": "prod",
		},
		"any_slice": []any{
			"item-1",
			[]string{"tag-a", "tag-b"},
			map[string]any{"flag": true},
		},
		"string_slice": []string{"s1", "s2"},
	}

	cloned := deepCloneState(src)
	if cloned == nil {
		t.Fatal("expected non-nil cloned state")
	}

	// Mutate every cloned nested container and assert the original remains untouched.
	cloned["nested_map"].(map[string]any)["inner_key"] = "mutated"
	cloned["string_map"].(map[string]string)["env"] = "dev"
	cloned["string_slice"].([]string)[0] = "changed"
	cloned["any_slice"].([]any)[0] = "mutated-item"
	cloned["any_slice"].([]any)[1].([]string)[0] = "mutated-tag"
	cloned["any_slice"].([]any)[2].(map[string]any)["flag"] = false

	if src["nested_map"].(map[string]any)["inner_key"] != "inner_val" {
		t.Fatal("nested map mutation leaked into source state")
	}
	if src["string_map"].(map[string]string)["env"] != "prod" {
		t.Fatal("string map mutation leaked into source state")
	}
	if src["string_slice"].([]string)[0] != "s1" {
		t.Fatal("string slice mutation leaked into source state")
	}
	if src["any_slice"].([]any)[0] != "item-1" {
		t.Fatal("any slice mutation leaked into source state")
	}
	if src["any_slice"].([]any)[1].([]string)[0] != "tag-a" {
		t.Fatal("nested string slice mutation leaked into source state")
	}
	if src["any_slice"].([]any)[2].(map[string]any)["flag"] != true {
		t.Fatal("nested map in any slice mutation leaked into source state")
	}
}

func TestApplyReconstruct_ObjectNotFoundAfterAppliedStepWithCompensationFailure(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	targetTime := time.Now().UTC().Add(-time.Minute)
	compErr := errors.New("compensation write failed")

	updateCalls := 0
	mock := &cycle202MockStorage{
		mockRollbackStorage: mockRollbackStorage{
			objects: map[string]map[string]any{
				"OBJ-1": {
					objects.FieldKeyID:     "OBJ-1",
					objects.FieldKeyKind:   "backlog_item",
					objects.FieldKeyStatus: "complete",
					"nested":               map[string]string{"owner": "qa"},
				},
			},
		},
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
			if id == "OBJ-2" {
				return nil, nil
			}
			return map[string]any{
				objects.FieldKeyID:     id,
				objects.FieldKeyKind:   "backlog_item",
				objects.FieldKeyStatus: "complete",
			}, nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string, _ map[string]any) error {
			updateCalls++
			if updateCalls == 1 {
				return nil
			}
			return compErr
		},
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{}, nil
		},
	}

	refs := []ObjectRef{
		{Kind: "backlog_item", ID: "OBJ-1"},
		{Kind: "backlog_item", ID: "OBJ-2"},
	}

	err := ApplyReconstruct(ctx, t.TempDir(), targetTime, refs, mock, logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)))
	if err == nil {
		t.Fatal("expected error when second object is missing and compensation fails")
	}
	if !strings.Contains(err.Error(), "object OBJ-2 not found") {
		t.Fatalf("expected not found message for OBJ-2, got: %v", err)
	}
	if !strings.Contains(err.Error(), "compensation failed") {
		t.Fatalf("expected compensation failed suffix, got: %v", err)
	}
	if updateCalls != 2 {
		t.Fatalf("expected 2 updates (initial apply + failed compensation), got %d", updateCalls)
	}
}

func TestInspectVerifyHelpers_ValidationErrorsAndEdgeBranches(t *testing.T) {
	t.Parallel()

	// ComputePointDigest fails cleanly on unmarshalable metadata/state.
	badPoint := &RollbackPoint{
		ID:        "rb-unmarshalable",
		Timestamp: time.Now().UTC(),
		ScopeType: ScopeTypeMaintenance,
		ScopeID:   "scope-1",
		Metadata:  map[string]any{"bad": make(chan int)},
	}
	if _, err := ComputePointDigest(badPoint); err == nil {
		t.Fatal("expected ComputePointDigest error for unmarshalable metadata")
	}

	// resolvePointReason nil and ScopeID-only fallback branches.
	if got := resolvePointReason(nil); got != "" {
		t.Fatalf("expected empty reason for nil point, got %q", got)
	}
	if got := resolvePointReason(&RollbackPoint{ScopeID: "scope-only"}); got != "scope-only" {
		t.Fatalf("expected ScopeID fallback reason, got %q", got)
	}

	// validateRollbackPoint missing fields, invalid object fields, and invalid sha256 metadata.
	t.Run("missing_fields_and_invalid_digest_metadata", func(t *testing.T) {
		t.Parallel()
		p := &RollbackPoint{
			ID:        "",
			Timestamp: time.Time{},
			ScopeType: "   ",
			ScopeID:   "",
			ObjectStates: []ObjectState{
				{ID: "", Kind: "", State: nil},
			},
			Metadata: map[string]any{
				metadataKeySHA256: 12345,
			},
		}
		_, valErrs := validateRollbackPoint(p)
		joined := strings.Join(valErrs, " | ")
		for _, want := range []string{
			errMissingPointID,
			errMissingTimestamp,
			errMissingScopeType,
			errMissingScopeID,
			"object_states[0]: missing id",
			"object_states[0]: missing kind",
			"object_states[0]: nil state",
			errInvalidDigestMetadata,
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected validation error containing %q, got %q", want, joined)
			}
		}
	})

	t.Run("traversal_point_id_and_unmarshalable_digest", func(t *testing.T) {
		t.Parallel()
		p := &RollbackPoint{
			ID:        "../escape",
			Timestamp: time.Now().UTC(),
			ScopeType: ScopeTypeLifecycle,
			ScopeID:   "plan:1",
			ObjectStates: []ObjectState{
				{ID: "OBJ-1", Kind: "goal", State: map[string]any{"bad": make(chan int)}},
			},
		}
		digest, valErrs := validateRollbackPoint(p)
		if digest != "" {
			t.Fatalf("expected empty digest on marshal failure, got %q", digest)
		}
		joined := strings.Join(valErrs, " | ")
		if !strings.Contains(joined, "must not contain path separators") {
			t.Errorf("expected invalid point id error, got %q", joined)
		}
		if !strings.Contains(joined, "marshal canonical rollback point") {
			t.Errorf("expected digest marshal error, got %q", joined)
		}
	})
}

func TestStoreInspectVerify_InvalidIDsCorruptWALAndNewStoreErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Direct Store.Inspect and Store.Verify reject traversal IDs before reading WAL.
	if _, err := store.Inspect("../bad-id"); err == nil {
		t.Fatal("expected Store.Inspect error for traversal ID")
	}
	if _, err := store.Verify("../bad-id"); err == nil {
		t.Fatal("expected Store.Verify error for traversal ID")
	}

	// Package-level Inspect and Verify propagate NewStore error on empty project root.
	if _, err := Inspect("", "rb-valid"); err == nil {
		t.Fatal("expected Inspect error on empty project root")
	}
	if _, err := Verify("", "rb-valid"); err == nil {
		t.Fatal("expected Verify error on empty project root")
	}

	// Seed WAL with a blank line, a corrupt JSON line, and a valid rollback point.
	validPoint := RollbackPoint{
		ID:        "rb-good-line",
		Timestamp: time.Now().UTC(),
		ScopeType: ScopeTypeMaintenance,
		ScopeID:   "maint-1",
		ObjectStates: []ObjectState{
			{ID: "OBJ-1", Kind: "goal", State: map[string]any{"status": "active"}},
		},
	}
	validBytes, err := json.Marshal(validPoint)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	walContent := "\n   \n{corrupt-json-line\n" + string(validBytes) + "\n"
	if err := fileutil.WriteStandardFile(store.path, []byte(walContent)); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}

	// Inspecting a missing ID while corrupt lines exist must surface corrupt line count.
	if _, err := store.Inspect("rb-missing"); err == nil || !strings.Contains(err.Error(), "corrupt line") {
		t.Fatalf("expected corrupt-line not-found error, got: %v", err)
	}

	// Inspecting the valid ID past blank and corrupt lines succeeds.
	rep, err := store.Inspect("rb-good-line")
	if err != nil {
		t.Fatalf("Store.Inspect valid point: %v", err)
	}
	if rep.ID != "rb-good-line" || rep.ObjectCount != 1 {
		t.Fatalf("unexpected InspectReport: %+v", rep)
	}
}

func TestStoreInternal_LockFallbackFlockErrorsAndAtomicWriteFailures(t *testing.T) {
	t.Parallel()

	// Zero-value Store without path or pathMu falls back to its embedded mutex.
	zeroStore := &Store{}
	if got := zeroStore.lockMutex(); got != &zeroStore.mu {
		t.Fatal("expected zero-value Store.lockMutex to return embedded &s.mu")
	}

	// withStoreFileFlock fails EnsureDir when parent component is a regular file.
	tmpDir := t.TempDir()
	blockerFile := filepath.Join(tmpDir, "not-a-dir")
	if err := fileutil.WriteStandardFile(blockerFile, []byte("blocker")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	err := withStoreFileFlock(filepath.Join(blockerFile, "sub", "rollback_points"), func() error {
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "create rollback store dir") {
		t.Fatalf("expected EnsureDir failure from withStoreFileFlock, got: %v", err)
	}

	// withStoreFileFlock fails OpenFile when lockPath is an existing directory.
	walDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.WalDir)
	if err := fileutil.EnsureDir(walDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	storePath := filepath.Join(walDir, rollbackWALFileName)
	lockDirPath := storePath + storeLockFileSuffix
	if err := fileutil.EnsureDir(lockDirPath); err != nil {
		t.Fatalf("EnsureDir lock dir: %v", err)
	}
	err = withStoreFileFlock(storePath, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "open rollback store lock") {
		t.Fatalf("expected OpenFile failure when lock path is a directory, got: %v", err)
	}

	// writeRetainedPointsAtomic fails json.Marshal and cleans up temp file via defer.
	marshalDir := filepath.Join(tmpDir, "marshal-fail")
	if err := fileutil.EnsureDir(marshalDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	marshalTarget := filepath.Join(marshalDir, rollbackWALFileName)
	unmarshalable := []RollbackPoint{
		{
			ID:        "rb-bad-marshal",
			Timestamp: time.Now().UTC(),
			ScopeType: ScopeTypeMaintenance,
			ScopeID:   "m1",
			Metadata:  map[string]any{"fn": func() {}},
		},
	}
	err = writeRetainedPointsAtomic(marshalTarget, unmarshalable)
	if err == nil || !strings.Contains(err.Error(), "marshal rollback point") {
		t.Fatalf("expected marshal rollback point error, got: %v", err)
	}

	// writeRetainedPointsAtomic fails Rename when target path is an existing non-empty directory.
	renameDir := filepath.Join(tmpDir, "rename-fail")
	targetAsDir := filepath.Join(renameDir, rollbackWALFileName)
	if err := fileutil.EnsureDir(targetAsDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(targetAsDir, "keep"), []byte("occupied")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	validKeep := []RollbackPoint{
		{
			ID:        "rb-rename-fail",
			Timestamp: time.Now().UTC(),
			ScopeType: ScopeTypeMaintenance,
			ScopeID:   "m2",
		},
	}
	if err := writeRetainedPointsAtomic(targetAsDir, validKeep); err == nil {
		t.Fatal("expected Rename failure when storePath is an existing directory")
	}
}
