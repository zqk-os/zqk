package pm

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/dna"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"gopkg.in/yaml.v3"
)

// DefaultGenesisParentHash is the standard root genesis hash for legacy provenance blocks.
const DefaultGenesisParentHash = "0000000000000000000000000000000000000000000000000000000000000000"

// LegacyBacklogItem models the pre-cellular schema for legacy BacklogItems.
type LegacyBacklogItem struct {
	ID                       string     `json:"id" yaml:"id"`
	Kind                     string     `json:"kind" yaml:"kind"`
	NamespaceID              string     `json:"namespace_id" yaml:"namespace_id"`
	SchemaVersion            string     `json:"schema_version" yaml:"schema_version"`
	Status                   string     `json:"status" yaml:"status"`
	Title                    string     `json:"title" yaml:"title"`
	Description              string     `json:"description" yaml:"description"`
	ProblemStatement         string     `json:"problem_statement" yaml:"problem_statement"`
	AcceptanceConsiderations string     `json:"acceptance_considerations" yaml:"acceptance_considerations"`
	Priority                 string     `json:"priority" yaml:"priority"`
	PriorityTier             string     `json:"priority_tier" yaml:"priority_tier"`
	EstimatedEffort          string     `json:"estimated_effort" yaml:"estimated_effort"`
	ActualEffort             string     `json:"actual_effort" yaml:"actual_effort"`
	StartedAt                *time.Time `json:"started_at" yaml:"started_at"`
	CompletedAt              *time.Time `json:"completed_at" yaml:"completed_at"`
	CreatedAt                *time.Time `json:"created_at" yaml:"created_at"`
	CreatedBy                string     `json:"created_by" yaml:"created_by"`
	UpdatedAt                *time.Time `json:"updated_at" yaml:"updated_at"`
	UpdatedBy                string     `json:"updated_by" yaml:"updated_by"`
	CommitHashes             []string   `json:"commit_hashes" yaml:"commit_hashes"`
	RequirementRefs          []string   `json:"requirement_refs" yaml:"requirement_refs"`
	CriteriaRefs             []string   `json:"criteria_refs" yaml:"criteria_refs"`
	MilestoneRefs            []string   `json:"milestone_refs" yaml:"milestone_refs"`
	WorkstreamRefs           []string   `json:"workstream_refs" yaml:"workstream_refs"`
	PersonaRefs              []string   `json:"persona_refs" yaml:"persona_refs"`
	PriorityPlanRef          string     `json:"priority_plan_ref" yaml:"priority_plan_ref"`
	GoalRefs                 []string   `json:"goal_refs" yaml:"goal_refs"`
	VersionContext           string     `json:"version_context" yaml:"version_context"`
}

// ExtractCellID extracts a valid cellular cell name from a legacy namespace identifier.
func ExtractCellID(namespaceID string) string {
	trimmed := strings.TrimSpace(namespaceID)
	if trimmed == "" {
		return "kernel"
	}
	parts := strings.Split(trimmed, ":")
	if len(parts) > 1 && parts[1] != "" {
		return parts[1]
	}
	return parts[0]
}

// MigrateLegacyBacklogItem ingests raw YAML or JSON data of a legacy BacklogItem
// and produces a valid cellular BacklogItem composing BaseObject, Auditable (with Genesis Provenance), and Lifecycle.
func MigrateLegacyBacklogItem(rawData []byte) (*BacklogItem, error) {
	if len(rawData) == 0 {
		return nil, errfmt.Errorf("empty raw data for backlog item migration")
	}

	var legacy LegacyBacklogItem
	if err := yaml.Unmarshal(rawData, &legacy); err != nil {
		return nil, errfmt.Errorf("failed to unmarshal legacy backlog item: %w", err)
	}

	return ConvertLegacyBacklogItem(&legacy, rawData)
}

func validateLegacyBacklogItem(legacy *LegacyBacklogItem) error {
	if legacy == nil {
		return errfmt.Errorf("legacy backlog item cannot be nil")
	}
	if strings.TrimSpace(legacy.ID) == "" {
		return errfmt.Errorf("legacy backlog item missing id")
	}
	if strings.TrimSpace(legacy.Title) == "" {
		return errfmt.Errorf("legacy backlog item missing title")
	}
	return nil
}

func buildMigratedBaseObject(legacy *LegacyBacklogItem, urn dna.URN, now time.Time) dna.BaseObject {
	createdAt := now
	if legacy.CreatedAt != nil && !legacy.CreatedAt.IsZero() {
		createdAt = legacy.CreatedAt.UTC()
	}
	updatedAt := now
	if legacy.UpdatedAt != nil && !legacy.UpdatedAt.IsZero() {
		updatedAt = legacy.UpdatedAt.UTC()
	}

	// Plane determination: promoted if already completed/archived or in persistent CAS
	plane := dna.PlanePromoted
	trimmedStatus := strings.TrimSpace(legacy.Status)
	if strings.EqualFold(trimmedStatus, "draft") || strings.EqualFold(trimmedStatus, "conceptual") {
		plane = dna.PlaneDraft
	}

	return dna.BaseObject{
		URN:       urn,
		Kind:      "backlog_item",
		SchemaRef: "2.0.0",
		Plane:     plane,
		Version:   1,
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
}

func buildMigratedProvenance(legacy *LegacyBacklogItem, rawPayload []byte, now time.Time) dna.Provenance {
	agentID := strings.TrimSpace(legacy.CreatedBy)
	if agentID == "" {
		agentID = strings.TrimSpace(legacy.UpdatedBy)
	}
	if agentID == "" {
		agentID = "legacy-migrator"
	}

	payloadHashBytes := sha256.Sum256(rawPayload)
	payloadHash := hex.EncodeToString(payloadHashBytes[:])

	return dna.Provenance{
		ParentHash: DefaultGenesisParentHash,
		AgentID:    agentID,
		Hash:       payloadHash,
		Signature:  "migrated:" + payloadHash,
		Metadata: map[string]string{
			"migration_source": "legacy_v1",
			"migrated_at":      now.Format(time.RFC3339),
			"legacy_namespace": legacy.NamespaceID,
		},
	}
}

func buildMigratedLifecycle(rawStatus string) dna.Lifecycle {
	allowedTransitions := map[string][]string{
		"conceptual":  {"originated", "archived"},
		"originated":  {"exploring", "archived"},
		"exploring":   {"planned", "deferred", "archived"},
		"planned":     {"testing", "in_progress", "deferred", "archived"},
		"testing":     {"in_progress", "planned", "archived"},
		"in_progress": {"complete", "planned", "error", "archived"},
		"complete":    {"archived"},
		"archived":    {},
	}

	status := strings.TrimSpace(rawStatus)
	if status == "" {
		status = "planned"
	}
	return dna.NewLifecycle(status, allowedTransitions)
}

func cloneStringSlice(s []string) []string {
	if len(s) == 0 {
		return make([]string, 0)
	}
	return slices.Clone(s)
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

// ConvertLegacyBacklogItem converts a decoded LegacyBacklogItem struct into a cellular BacklogItem.
func ConvertLegacyBacklogItem(legacy *LegacyBacklogItem, rawPayload []byte) (*BacklogItem, error) {
	if err := validateLegacyBacklogItem(legacy); err != nil {
		return nil, err
	}

	cellID := ExtractCellID(legacy.NamespaceID)
	urn, err := dna.NewURN(cellID, "backlog_item", legacy.ID)
	if err != nil {
		return nil, errfmt.Errorf("failed to construct cellular URN for migrated item: %w", err)
	}

	now := time.Now().UTC()
	base := buildMigratedBaseObject(legacy, urn, now)
	prov := buildMigratedProvenance(legacy, rawPayload, now)
	lc := buildMigratedLifecycle(legacy.Status)

	return &BacklogItem{
		BaseObject:               base,
		Auditable:                dna.Auditable{Provenance: prov},
		Lifecycle:                lc,
		Title:                    legacy.Title,
		Description:              legacy.Description,
		ProblemStatement:         legacy.ProblemStatement,
		AcceptanceConsiderations: legacy.AcceptanceConsiderations,
		Priority:                 legacy.Priority,
		PriorityTier:             legacy.PriorityTier,
		EstimatedEffort:          legacy.EstimatedEffort,
		ActualEffort:             legacy.ActualEffort,
		StartedAt:                cloneTimePtr(legacy.StartedAt),
		CompletedAt:              cloneTimePtr(legacy.CompletedAt),
		CommitHashes:             cloneStringSlice(legacy.CommitHashes),
		RequirementRefs:          cloneStringSlice(legacy.RequirementRefs),
		CriteriaRefs:             cloneStringSlice(legacy.CriteriaRefs),
		MilestoneRefs:            cloneStringSlice(legacy.MilestoneRefs),
		WorkstreamRefs:           cloneStringSlice(legacy.WorkstreamRefs),
		PersonaRefs:              cloneStringSlice(legacy.PersonaRefs),
		PriorityPlanRef:          legacy.PriorityPlanRef,
		GoalRefs:                 cloneStringSlice(legacy.GoalRefs),
	}, nil
}
