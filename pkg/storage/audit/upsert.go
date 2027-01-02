package audit

import "github.com/zqk-os/zqk/pkg/objects"

// MetricUpdateFields copies metric for an upsert, dropping id/created_at/created_by
// and stream chain envelope fields (entry_hash, prev_hash, signer), and stamping updated_at / updated_by.
func MetricUpdateFields(metric map[string]any, updatedAt, updatedBy string) map[string]any {
	updates := make(map[string]any, len(metric))
	for k, v := range metric {
		switch k {
		case objects.FieldKeyID, objects.FieldKeyCreatedAt, objects.FieldKeyCreatedBy,
			objects.FieldKeyUpdatedAt, objects.FieldKeyUpdatedBy,
			"entry_hash", "prev_hash", "signer":
			continue
		}
		updates[k] = v
	}
	if updatedAt != "" {
		updates[objects.FieldKeyUpdatedAt] = updatedAt
	}
	if updatedBy != "" {
		updates[objects.FieldKeyUpdatedBy] = updatedBy
	}
	return updates
}
