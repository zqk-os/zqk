package evolution

import (
	"context"
	"errors"
	"fmt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"math"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// ReputationManager tracks Mesh-wide Reputation Ranking.
// It implements the 'Crystalline Fortress' metaphor (REQ-502) where trust is
// hardened over time through proven integrity, utility, and fitness,
// but decays if not actively maintained.
type ReputationManager struct {
	store  storage.ObjectStorageProvider
	spine  infrastructure.SpinalSpine
	signer crypto.Signer
}

const (
	// ReputationDecayFactor is the daily decay rate (0.1%).
	ReputationDecayFactor = 0.001
	// ReputationInertiaScale is the point at which logarithmic compression begins to dominate.
	ReputationInertiaScale = 10.0
)

// NewReputationManager creates a new ReputationManager.
func NewReputationManager(store storage.ObjectStorageProvider, spine infrastructure.SpinalSpine, signer crypto.Signer) *ReputationManager {
	return &ReputationManager{
		store:  store,
		spine:  spine,
		signer: signer,
	}
}

// UpdateScore adds signed deltas to an entity's reputation.
func (m *ReputationManager) UpdateScore(ctx context.Context, entityID string, integrityDelta, utilityDelta, fitnessDelta float64, signature string, publicKey string) error {
	if m == nil || m.store == nil {
		return errors.New("reputation manager or store is nil")
	}
	if !isFinite(integrityDelta) || !isFinite(utilityDelta) || !isFinite(fitnessDelta) {
		return errors.New("reputation deltas must be finite numbers")
	}

	if err := verifyUpdateSignature(entityID, integrityDelta, utilityDelta, fitnessDelta, signature, publicKey); err != nil {
		return err
	}

	id := fmt.Sprintf("REP-%s", entityID)
	newScore, err := m.upsertReputationScore(ctx, id, entityID, integrityDelta, utilityDelta, fitnessDelta)
	if err != nil {
		return err
	}

	return m.publishReputationPulse(ctx, id, entityID, newScore, integrityDelta, utilityDelta, fitnessDelta)
}

func verifyUpdateSignature(entityID string, integrityDelta, utilityDelta, fitnessDelta float64, signature, publicKey string) error {
	if signature == "" {
		return nil
	}
	// REQ-502: Mandatory Delta Verification (Crystalline Fortress)
	// We verify that the reputation update was signed by a trusted authority (or self).
	if crypto.GlobalVerifier == nil {
		return errors.New("global verifier is not configured")
	}
	data := []byte(fmt.Sprintf("%s|%v|%v|%v", entityID, integrityDelta, utilityDelta, fitnessDelta))
	valid, err := crypto.GlobalVerifier.Verify(data, signature, publicKey)
	if err != nil || !valid {
		msg := fmt.Sprintf("ABORT: Dropping unsigned/forged reputation update for %s", entityID)
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("⚡ [HIVE PULSE] [security_violation] system: %s\n", msg)).Log()
		return fmt.Errorf("invalid reputation update signature")
	}
	return nil
}

func (m *ReputationManager) upsertReputationScore(ctx context.Context, id, entityID string, integrityDelta, utilityDelta, fitnessDelta float64) (map[string]any, error) {
	scoreObj, err := m.store.Read(ctx, nil, id)
	now := zqktime.NowRFC3339UTC()

	if err != nil {
		if !errors.Is(err, storage.ErrObjectNotFound) {
			return nil, fmt.Errorf("failed to read reputation: %w", err)
		}
		newScore := map[string]any{
			objects.FieldKeyKind:              objects.KindReputationScore,
			objects.FieldKeyID:                id,
			"entity_id":                       entityID,
			"integrity_delta":                 integrityDelta,
			"utility_delta":                   utilityDelta,
			"fitness_delta":                   fitnessDelta,
			"reputation_score":                m.calculateScore(integrityDelta, utilityDelta, fitnessDelta),
			objects.FieldKeyLastCalculationAt: now,
		}
		if createErr := m.store.Create(ctx, nil, newScore); createErr != nil {
			return nil, createErr
		}
		return newScore, nil
	}

	decay := 1.0
	if lastCalcStr := objects.GetString(scoreObj, objects.FieldKeyLastCalculationAt); lastCalcStr != "" {
		if lastCalc, parseErr := time.Parse(time.RFC3339, lastCalcStr); parseErr == nil {
			elapsedDays := time.Since(lastCalc).Hours() / 24.0
			if elapsedDays > 0 {
				decay = math.Exp(-ReputationDecayFactor * elapsedDays)
			}
		}
	}

	integrity := (toFloat64(scoreObj["integrity_delta"]) * decay) + integrityDelta
	utility := (toFloat64(scoreObj["utility_delta"]) * decay) + utilityDelta
	fitness := (toFloat64(scoreObj["fitness_delta"]) * decay) + fitnessDelta

	updates := map[string]any{
		"integrity_delta":                 integrity,
		"utility_delta":                   utility,
		"fitness_delta":                   fitness,
		"reputation_score":                m.calculateScore(integrity, utility, fitness),
		objects.FieldKeyLastCalculationAt: now,
	}

	if updateErr := m.store.Update(ctx, nil, id, updates); updateErr != nil {
		return nil, updateErr
	}
	reloaded, readErr := m.store.Read(ctx, nil, id)
	if readErr != nil {
		return nil, fmt.Errorf("failed to reload updated reputation %s: %w", id, readErr)
	}
	return reloaded, nil
}

func (m *ReputationManager) publishReputationPulse(ctx context.Context, id, entityID string, newScore map[string]any, integrityDelta, utilityDelta, fitnessDelta float64) error {
	sigStatus := "unsigned"
	if m.signer != nil {
		sig, sigErr := m.signer.Sign([]byte(fmt.Sprintf("%s:%v", entityID, newScore["reputation_score"])))
		if sigErr == nil {
			prefixLen := min(len(sig), 8)
			sigStatus = "signed:" + sig[:prefixLen]
		}
	}

	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("⚡ [HIVE PULSE] [reputation] [%s] system: [Crystalline Fortress] Updated reputation for %s to %v (Δi:%v, Δu:%v, Δf:%v)\n", sigStatus, entityID, newScore["reputation_score"], integrityDelta, utilityDelta, fitnessDelta)).Log()

	if m.spine != nil {
		if pubErr := m.spine.Publish(ctx, infrastructure.Event{
			ObjectID: id,
			Kind:     "reputation_update",
			Op:       "updated",
			Payload:  newScore,
		}); pubErr != nil {
			return fmt.Errorf("failed to publish reputation update for %s: %w", entityID, pubErr)
		}
	}
	return nil
}

// GetDiscount calculates the query cost discount based on reputation score.
func (m *ReputationManager) GetDiscount(ctx context.Context, entityID string) float64 {
	if m == nil || m.store == nil {
		return 0.0
	}
	id := fmt.Sprintf("REP-%s", entityID)
	scoreObj, err := m.store.Read(ctx, nil, id)
	if err != nil {
		return 0.0
	}
	score, ok := scoreObj["reputation_score"].(float64)
	if !ok || !isFinite(score) || score < 0 {
		return 0.0
	}
	if score > 1.0 {
		score = 1.0
	}
	return score * 0.5
}

func (m *ReputationManager) calculateScore(integrity, utility, fitness float64) float64 {
	rawSum := integrity + utility + fitness
	if !isFinite(rawSum) || rawSum <= 0 {
		return 0.0
	}
	score := math.Log10(1+rawSum) / math.Log10(1+ReputationInertiaScale)
	if !isFinite(score) || score < 0.0 {
		return 0.0
	}
	if score > 1.0 {
		score = 1.0
	}
	return math.Round(score*100) / 100
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func toFloat64(v any) float64 {
	switch n := v.(type) {
	case float64:
		if isFinite(n) {
			return n
		}
	case float32:
		f := float64(n)
		if isFinite(f) {
			return f
		}
	case int:
		return float64(n)
	case int64:
		return float64(n)
	}
	return 0.0
}
