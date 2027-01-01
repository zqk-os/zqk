package verification

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
)

// PolicyOverlayFailure records a failed validation_overlays check from an active automated policy.
type PolicyOverlayFailure struct {
	PolicyID    string
	PolicyTitle string
	OverlayID   string
	Description string
	Severity    string
	Feedback    string
}

// OverlayLabel returns a human-readable identifier for the failing overlay.
func (f PolicyOverlayFailure) OverlayLabel() string {
	if f.OverlayID != "" {
		return f.OverlayID
	}
	if f.Description != "" {
		return f.Description
	}
	return "validation_overlay"
}

// IsBlockingSeverity reports whether an enforcement severity blocks object promotion / Tier 1 check.
func IsBlockingSeverity(severity string) bool {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "warning", "warn", "info", "advisory", "recommendation":
		return false
	default:
		return true
	}
}

// EvaluateAutomatedPolicyOverlays evaluates active policies with enforcement.automated=true
// whose applicability.object_types includes targetKind against targetObj.
func EvaluateAutomatedPolicyOverlays(
	ctx context.Context,
	secCtx *storage.SecurityContext,
	sp storage.ObjectStorageProvider,
	targetObj map[string]any,
	targetKind string,
) []PolicyOverlayFailure {
	if sp == nil || strings.TrimSpace(targetKind) == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	policies, err := sp.List(ctx, secCtx, &storage.StorageContext{}, storage.ListFilter{Kind: objects.KindPolicy})
	if err != nil || policies == nil {
		return nil
	}

	var failures []PolicyOverlayFailure
	for _, pol := range policies.Objects {
		if !strings.EqualFold(koi.Status(pol), objects.ObjectStatusActive) {
			continue
		}
		enf := koi.GetMap(pol, objects.FieldKeyEnforcement)
		if enf == nil {
			continue
		}
		automated, _ := enf["automated"].(bool)
		if !automated {
			continue
		}
		applicability := koi.GetMap(pol, objects.FieldKeyApplicability)
		if applicability == nil || !policyAppliesToKind(koi.GetStringSlice(applicability, "object_types"), targetKind) {
			continue
		}
		overlays := koi.GetSlice(pol, objects.FieldKeyValidationOverlays)
		if len(overlays) == 0 {
			continue
		}

		severity := strings.TrimSpace(koi.GetString(enf, objects.FieldKeySeverity))
		if severity == "" {
			severity = "error"
		}
		polID := koi.ID(pol)
		polTitle := koi.GetString(pol, objects.FieldKeyTitle)
		targetID := koi.ID(targetObj)

		for _, raw := range overlays {
			overlayMap, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			stepMap := maps.Clone(overlayMap)
			if targetID != "" {
				if _, exists := stepMap["task_id"]; !exists {
					stepMap["task_id"] = targetID
				}
			}
			stepMap["object_kind"] = targetKind

			res, runErr := RunVerification(ctx, secCtx, sp, stepMap)
			if runErr != nil {
				failures = append(failures, PolicyOverlayFailure{
					PolicyID:    polID,
					PolicyTitle: polTitle,
					OverlayID:   koi.GetString(overlayMap, objects.FieldKeyID),
					Description: koi.GetString(overlayMap, objects.FieldKeyDescription),
					Severity:    severity,
					Feedback:    runErr.Error(),
				})
				continue
			}
			if !res.Passed {
				failures = append(failures, PolicyOverlayFailure{
					PolicyID:    polID,
					PolicyTitle: polTitle,
					OverlayID:   koi.GetString(overlayMap, objects.FieldKeyID),
					Description: koi.GetString(overlayMap, objects.FieldKeyDescription),
					Severity:    severity,
					Feedback:    res.Feedback,
				})
			}
		}
	}
	return failures
}

// FormatPolicyOverlayFailures formats policy overlay failures for promotion rejection errors.
func FormatPolicyOverlayFailures(failures []PolicyOverlayFailure) string {
	if len(failures) == 0 {
		return ""
	}
	parts := make([]string, 0, len(failures))
	for _, f := range failures {
		parts = append(parts, fmt.Sprintf("policy %s (%s) overlay %s failed: %s", f.PolicyID, f.Severity, f.OverlayLabel(), strings.TrimSpace(f.Feedback)))
	}
	return strings.Join(parts, "; ")
}

func policyAppliesToKind(objectTypes []string, targetKind string) bool {
	for _, ot := range objectTypes {
		trimmed := strings.TrimSpace(ot)
		if trimmed == "*" || strings.EqualFold(trimmed, "all") || strings.EqualFold(trimmed, targetKind) {
			return true
		}
	}
	return false
}
