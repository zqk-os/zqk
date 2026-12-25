package evolution

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type boundaryEvolutionStore struct {
	storage.NoopObjectStorage
	objs          map[string]map[string]any
	readCalls     int
	readErrOnCall int
	readErr       error
	createErr     error
	updateErr     error
}

func (s *boundaryEvolutionStore) Read(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
	s.readCalls++
	if s.readErr != nil && (s.readErrOnCall == 0 || s.readCalls == s.readErrOnCall) {
		return nil, s.readErr
	}
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, storage.ErrObjectNotFound
}

func (s *boundaryEvolutionStore) Create(_ context.Context, _ *storage.SecurityContext, obj map[string]any) error {
	if s.createErr != nil {
		return s.createErr
	}
	if s.objs == nil {
		s.objs = map[string]map[string]any{}
	}
	id, _ := obj[objects.FieldKeyID].(string)
	s.objs[id] = obj
	return nil
}

func (s *boundaryEvolutionStore) Update(_ context.Context, _ *storage.SecurityContext, id string, updates map[string]any) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	cur, ok := s.objs[id]
	if !ok {
		return storage.ErrObjectNotFound
	}
	for k, v := range updates {
		cur[k] = v
	}
	return nil
}

type failingBoundarySigner struct {
	err error
}

func (s failingBoundarySigner) Sign(_ []byte) (string, error) {
	return "", s.err
}

func (s failingBoundarySigner) PublicKey() string {
	return "failing-signer-pub"
}

type stubBoundaryVerifier struct {
	valid bool
	err   error
}

func (v stubBoundaryVerifier) Verify(_ []byte, _ string, _ string) (bool, error) {
	return v.valid, v.err
}

func TestFitnessAssessor_PersistFailureBoundary(t *testing.T) {
	store := &boundaryEvolutionStore{
		updateErr: errors.New("update unavailable"),
		createErr: errors.New("create disk full"),
	}
	assessor := NewFitnessAssessor(store)

	score, err := assessor.Compare(t.Context(), "comp-fail", []infrastructure.Event{{ObjectID: "e1"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "failed to persist maturation report MAT-comp-fail") {
		t.Fatalf("expected persist maturation report error, got score=%v err=%v", score, err)
	}
	if score != 0.9 {
		t.Fatalf("expected computed fitness score 0.9 even on persist failure, got %v", score)
	}
}

func TestReputationManager_SignedUpdateAndPulse(t *testing.T) {
	ctx := t.Context()
	signer, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}
	store := &boundaryEvolutionStore{objs: map[string]map[string]any{}}
	spine := &pulseSpine{}
	mgr := NewReputationManager(store, spine, signer)

	payload := []byte(fmt.Sprintf("%s|%v|%v|%v", "entity-signed", 2.0, 3.0, 1.0))
	sig, err := signer.Sign(payload)
	if err != nil {
		t.Fatalf("Sign payload: %v", err)
	}

	if err := mgr.UpdateScore(ctx, "entity-signed", 2.0, 3.0, 1.0, sig, signer.PublicKey()); err != nil {
		t.Fatalf("expected signed UpdateScore to succeed, got %v", err)
	}
	if len(spine.published) != 1 {
		t.Fatalf("expected 1 published reputation pulse, got %d", len(spine.published))
	}
	if store.objs["REP-entity-signed"] == nil {
		t.Fatal("expected persisted reputation record for entity-signed")
	}
}

func TestReputationManager_StoreAndSpineErrorPropagation(t *testing.T) {
	ctx := t.Context()

	createFailStore := &boundaryEvolutionStore{
		objs:      map[string]map[string]any{},
		createErr: errors.New("create boom"),
	}
	mgrCreate := NewReputationManager(createFailStore, nil, nil)
	if err := mgrCreate.UpdateScore(ctx, "new-ent", 1, 0, 0, "", ""); err == nil || !strings.Contains(err.Error(), "create boom") {
		t.Fatalf("expected create error propagation, got %v", err)
	}

	seedRecord := func(id string) map[string]map[string]any {
		return map[string]map[string]any{
			id: {
				objects.FieldKeyID: id,
				"integrity_delta":  float32(1.5),
				"utility_delta":    int64(2),
				"fitness_delta":    float64(0.5),
			},
		}
	}

	updateFailStore := &boundaryEvolutionStore{
		objs:      seedRecord("REP-upd-ent"),
		updateErr: errors.New("update boom"),
	}
	mgrUpdate := NewReputationManager(updateFailStore, nil, nil)
	if err := mgrUpdate.UpdateScore(ctx, "upd-ent", 1, 0, 0, "", ""); err == nil || !strings.Contains(err.Error(), "update boom") {
		t.Fatalf("expected update error propagation, got %v", err)
	}

	reloadFailStore := &boundaryEvolutionStore{
		objs:          seedRecord("REP-reload-ent"),
		readErrOnCall: 2,
		readErr:       errors.New("reload boom"),
	}
	mgrReload := NewReputationManager(reloadFailStore, nil, nil)
	if err := mgrReload.UpdateScore(ctx, "reload-ent", 1, 0, 0, "", ""); err == nil || !strings.Contains(err.Error(), "failed to reload updated reputation REP-reload-ent") {
		t.Fatalf("expected reload error propagation, got %v", err)
	}

	spineFailStore := &boundaryEvolutionStore{objs: map[string]map[string]any{}}
	failSpine := &pulseSpine{err: errors.New("spine down")}
	mgrSpine := NewReputationManager(spineFailStore, failSpine, nil)
	if err := mgrSpine.UpdateScore(ctx, "spine-ent", 1, 1, 1, "", ""); err == nil || !strings.Contains(err.Error(), "failed to publish reputation update for spine-ent") {
		t.Fatalf("expected spine publish error propagation, got %v", err)
	}
}

func TestReputationManager_DiscountClampAndFloatConversions(t *testing.T) {
	ctx := t.Context()
	store := &boundaryEvolutionStore{
		objs: map[string]map[string]any{
			"REP-bad-type": {"reputation_score": "not-a-float"},
			"REP-nan":      {"reputation_score": math.NaN()},
			"REP-neg":      {"reputation_score": -0.5},
			"REP-over":     {"reputation_score": 2.5},
		},
	}
	mgr := NewReputationManager(store, nil, nil)

	for _, id := range []string{"bad-type", "nan", "neg"} {
		if got := mgr.GetDiscount(ctx, id); got != 0.0 {
			t.Fatalf("expected 0.0 discount for %s, got %v", id, got)
		}
	}
	if got := mgr.GetDiscount(ctx, "over"); got != 0.5 {
		t.Fatalf("expected clamped 0.5 discount for >1.0 score, got %v", got)
	}

	cases := []struct {
		name string
		in   any
		want float64
	}{
		{name: "finite float64", in: float64(3.25), want: 3.25},
		{name: "non-finite float64", in: math.Inf(1), want: 0.0},
		{name: "finite float32", in: float32(1.5), want: 1.5},
		{name: "non-finite float32", in: float32(math.NaN()), want: 0.0},
		{name: "int", in: int(7), want: 7.0},
		{name: "int64", in: int64(42), want: 42.0},
		{name: "unsupported string", in: "abc", want: 0.0},
		{name: "nil", in: nil, want: 0.0},
	}
	for _, tc := range cases {
		if got := toFloat64(tc.in); got != tc.want {
			t.Errorf("%s: toFloat64(%v) = %v, want %v", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestSkillBundle_SignAndVerifyErrorBoundaries(t *testing.T) {
	t.Run("BundleSkill propagates signer error", func(t *testing.T) {
		bundle, err := BundleSkill([]byte("skill-payload"), failingBoundarySigner{err: errors.New("hsm offline")})
		if err == nil || !strings.Contains(err.Error(), "failed to sign skill") {
			t.Fatalf("expected sign failure error, got bundle=%v err=%v", bundle, err)
		}
	})

	signer, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}
	bundle, err := BundleSkill([]byte(`{"id":"skill-boundary"}`), signer)
	if err != nil {
		t.Fatalf("BundleSkill: %v", err)
	}

	t.Run("Verify fails closed when GlobalVerifier is nil", func(t *testing.T) {
		prev := crypto.GlobalVerifier
		crypto.GlobalVerifier = nil
		t.Cleanup(func() { crypto.GlobalVerifier = prev })

		if err := bundle.Verify(); err == nil || !strings.Contains(err.Error(), "signature verifier is not configured") {
			t.Fatalf("expected nil verifier error, got %v", err)
		}
	})

	t.Run("Verify propagates verifier error", func(t *testing.T) {
		prev := crypto.GlobalVerifier
		crypto.GlobalVerifier = stubBoundaryVerifier{valid: false, err: errors.New("verifier fault")}
		t.Cleanup(func() { crypto.GlobalVerifier = prev })

		if err := bundle.Verify(); err == nil || !strings.Contains(err.Error(), "signature verification failed") {
			t.Fatalf("expected signature verification failed error, got %v", err)
		}
	})

	t.Run("Verify rejects invalid signature when verifier returns false", func(t *testing.T) {
		prev := crypto.GlobalVerifier
		crypto.GlobalVerifier = stubBoundaryVerifier{valid: false, err: nil}
		t.Cleanup(func() { crypto.GlobalVerifier = prev })

		if err := bundle.Verify(); err == nil || !strings.Contains(err.Error(), "invalid skill signature") {
			t.Fatalf("expected invalid skill signature error, got %v", err)
		}
	})
}
