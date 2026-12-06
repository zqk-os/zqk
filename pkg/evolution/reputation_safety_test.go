// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package evolution

import (
	"context"
	"math"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type stubShortSigner struct {
	sig string
}

func (s *stubShortSigner) Sign(_ []byte) (string, error) { return s.sig, nil }
func (s *stubShortSigner) PublicKey() string             { return "pub" }

type stubRepStore struct {
	storage.ObjectStorageProvider
	objs map[string]map[string]any
}

func (s *stubRepStore) Read(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, storage.ErrObjectNotFound
}

func (s *stubRepStore) Create(_ context.Context, _ *storage.SecurityContext, obj map[string]any) error {
	s.objs[obj[objects.FieldKeyID].(string)] = obj
	return nil
}

func (s *stubRepStore) Update(_ context.Context, _ *storage.SecurityContext, id string, updates map[string]any) error {
	if obj, ok := s.objs[id]; ok {
		for k, v := range updates {
			obj[k] = v
		}
	}
	return nil
}

func TestReputationManager_NilAndNonFiniteGuards(t *testing.T) {
	var nilMgr *ReputationManager
	if err := nilMgr.UpdateScore(context.Background(), "e1", 1, 1, 1, "", ""); err == nil {
		t.Fatal("expected error from nil ReputationManager.UpdateScore")
	}
	if got := nilMgr.GetDiscount(context.Background(), "e1"); got != 0.0 {
		t.Fatalf("expected 0.0 from nil ReputationManager.GetDiscount, got %v", got)
	}

	store := &stubRepStore{objs: map[string]map[string]any{}}
	mgr := NewReputationManager(store, nil, nil)
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := mgr.UpdateScore(context.Background(), "e1", bad, 0, 0, "", ""); err == nil {
			t.Fatalf("expected error for non-finite delta %v", bad)
		}
	}
}

func TestReputationManager_NilVerifierAndMissingDeltaTypesAndShortSig(t *testing.T) {
	store := &stubRepStore{objs: map[string]map[string]any{
		"REP-e1": {
			objects.FieldKeyID: "REP-e1",
			// Intentionally omit float64 deltas / use int and invalid timestamp to verify no panic.
			"integrity_delta":                 int(2),
			"utility_delta":                   "not-a-number",
			objects.FieldKeyLastCalculationAt: "invalid-ts",
		},
	}}
	mgr := NewReputationManager(store, nil, &stubShortSigner{sig: "abc"})

	// 1. Short signature (< 8 chars) and non-float64 stored deltas must not panic.
	if err := mgr.UpdateScore(context.Background(), "e1", 1.0, 1.0, 1.0, "", ""); err != nil {
		t.Fatalf("expected UpdateScore to succeed without panic, got: %v", err)
	}

	// 2. Nil GlobalVerifier with non-empty signature must fail closed without panic.
	prev := crypto.GlobalVerifier
	crypto.GlobalVerifier = nil
	defer func() { crypto.GlobalVerifier = prev }()
	if err := mgr.UpdateScore(context.Background(), "e1", 1.0, 0, 0, "sig", "pub"); err == nil {
		t.Fatal("expected error when GlobalVerifier is nil")
	}
}
