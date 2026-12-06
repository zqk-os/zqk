package objects

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/zqktime"
)

// FieldLifecycleState represents the lifecycle state of a field
type FieldLifecycleState string

const (
	FieldStateActive     FieldLifecycleState = "active"     // Field is active and in use
	FieldStateCreated    FieldLifecycleState = "created"    // Field was just created
	FieldStateModified   FieldLifecycleState = "modified"   // Field was modified (breaking change)
	FieldStateDeprecated FieldLifecycleState = "deprecated" // Field is deprecated (will be removed)
	FieldStateArchived   FieldLifecycleState = "archived"   // Field is archived (removed but kept for history)
	FieldStateDeleted    FieldLifecycleState = "deleted"    // Field is deleted
)

// FieldVersionInfo tracks versioning and lifecycle information for a field
type FieldVersionInfo struct {
	State           FieldLifecycleState `yaml:"state"`            // Current lifecycle state
	CreatedAt       string              `yaml:"created_at"`       // When field was created (RFC3339)
	CreatedBy       string              `yaml:"created_by"`       // Who created the field
	ModifiedAt      string              `yaml:"modified_at"`      // When field was last modified (RFC3339)
	ModifiedBy      string              `yaml:"modified_by"`      // Who last modified the field
	DeprecatedAt    string              `yaml:"deprecated_at"`    // When field was deprecated (RFC3339)
	DeprecatedBy    string              `yaml:"deprecated_by"`    // Who deprecated the field
	ArchivedAt      string              `yaml:"archived_at"`      // When field was archived (RFC3339)
	ArchivedBy      string              `yaml:"archived_by"`      // Who archived the field
	DeletedAt       string              `yaml:"deleted_at"`       // When field was deleted (RFC3339)
	DeletedBy       string              `yaml:"deleted_by"`       // Who deleted the field
	Version         string              `yaml:"version"`          // Field version (SemVer, e.g., InitialFieldVersion)
	PreviousVersion string              `yaml:"previous_version"` // Previous version (for modified fields)
	BreakingChange  bool                `yaml:"breaking_change"`  // Whether this change is breaking
	ChangeReason    string              `yaml:"change_reason"`    // Reason for the change
	MigrationNotes  string              `yaml:"migration_notes"`  // Notes for migrating existing data
	ReplacedBy      string              `yaml:"replaced_by"`      // Field that replaces this one (for deprecated/deleted)
}

// FieldChange represents a change to a field
type FieldChange struct {
	FieldName      string          // Name of the field
	ChangeType     FieldChangeType // Type of change
	OldValue       any             // Old value (for modifications)
	NewValue       any             // New value
	BreakingChange bool            // Whether this is a breaking change
	Reason         string          // Reason for the change
	MigrationNotes string          // Migration guidance
	ReplacedBy     string          // Field that replaces this (for deletions)
}

// FieldChangeType represents the type of field change
type FieldChangeType string

const (
	FieldChangeCreated    FieldChangeType = "created"    // New field added
	FieldChangeModified   FieldChangeType = "modified"   // Field modified
	FieldChangeDeprecated FieldChangeType = "deprecated" // Field deprecated
	FieldChangeArchived   FieldChangeType = "archived"   // Field archived
	FieldChangeDeleted    FieldChangeType = "deleted"    // Field deleted
)

// fieldVerKey* / fieldSpecKey* are YAML map keys for nested field definition / version_info maps.
const (
	fieldSpecKeyEnum           = "enum"
	fieldSpecKeyPattern        = "pattern"
	fieldSpecKeyRequired       = "required"
	fieldSpecKeyValidation     = "validation"
	fieldVerKeyBreakingChange  = "breaking_change"
	fieldVerKeyChangeReason    = "change_reason"
	fieldVerKeyDeletedAt       = "deleted_at"
	fieldVerKeyDeletedBy       = "deleted_by"
	fieldVerKeyDeprecatedAt    = "deprecated_at"
	fieldVerKeyDeprecatedBy    = "deprecated_by"
	fieldVerKeyMigrationNotes  = "migration_notes"
	fieldVerKeyModifiedAt      = "modified_at"
	fieldVerKeyModifiedBy      = "modified_by"
	fieldVerKeyPreviousVersion = "previous_version"
	fieldVerKeyReplacedBy      = "replaced_by"
	fieldVerKeyState           = "state"
	fieldVerKeyVersionInfo     = "version_info"
)

// GetFieldVersionInfo extracts version info from a field definition
func GetFieldVersionInfo(fieldDef map[string]any) *FieldVersionInfo {
	versionInfo := &FieldVersionInfo{
		State: FieldStateActive, // Default state
	}

	if versionMap, ok := fieldDef[fieldVerKeyVersionInfo].(map[string]any); ok {
		if state, ok := versionMap[fieldVerKeyState].(string); ok {
			versionInfo.State = FieldLifecycleState(state)
		}
		if createdAt, ok := versionMap[FieldKeyCreatedAt].(string); ok {
			versionInfo.CreatedAt = createdAt
		}
		if createdBy, ok := versionMap[FieldKeyCreatedBy].(string); ok {
			versionInfo.CreatedBy = createdBy
		}
		if modifiedAt, ok := versionMap[fieldVerKeyModifiedAt].(string); ok {
			versionInfo.ModifiedAt = modifiedAt
		}
		if modifiedBy, ok := versionMap[fieldVerKeyModifiedBy].(string); ok {
			versionInfo.ModifiedBy = modifiedBy
		}
		if deprecatedAt, ok := versionMap[fieldVerKeyDeprecatedAt].(string); ok {
			versionInfo.DeprecatedAt = deprecatedAt
		}
		if deprecatedBy, ok := versionMap[fieldVerKeyDeprecatedBy].(string); ok {
			versionInfo.DeprecatedBy = deprecatedBy
		}
		if archivedAt, ok := versionMap[FieldKeyArchivedAt].(string); ok {
			versionInfo.ArchivedAt = archivedAt
		}
		if archivedBy, ok := versionMap[FieldKeyArchivedBy].(string); ok {
			versionInfo.ArchivedBy = archivedBy
		}
		if deletedAt, ok := versionMap[fieldVerKeyDeletedAt].(string); ok {
			versionInfo.DeletedAt = deletedAt
		}
		if deletedBy, ok := versionMap[fieldVerKeyDeletedBy].(string); ok {
			versionInfo.DeletedBy = deletedBy
		}
		if version, ok := versionMap[FieldKeyVersion].(string); ok {
			versionInfo.Version = version
		}
		if prevVersion, ok := versionMap[fieldVerKeyPreviousVersion].(string); ok {
			versionInfo.PreviousVersion = prevVersion
		}
		if breaking, ok := versionMap[fieldVerKeyBreakingChange].(bool); ok {
			versionInfo.BreakingChange = breaking
		}
		if reason, ok := versionMap[fieldVerKeyChangeReason].(string); ok {
			versionInfo.ChangeReason = reason
		}
		if notes, ok := versionMap[fieldVerKeyMigrationNotes].(string); ok {
			versionInfo.MigrationNotes = notes
		}
		if replacedBy, ok := versionMap[fieldVerKeyReplacedBy].(string); ok {
			versionInfo.ReplacedBy = replacedBy
		}
	}

	return versionInfo
}

// SetFieldVersionInfo sets version info in a field definition
func SetFieldVersionInfo(fieldDef map[string]any, versionInfo *FieldVersionInfo) {
	if fieldDef == nil || versionInfo == nil {
		return
	}

	versionMap := make(map[string]any)
	versionMap[fieldVerKeyState] = string(versionInfo.State)
	if versionInfo.CreatedAt != emptyValue {
		versionMap[FieldKeyCreatedAt] = versionInfo.CreatedAt
	}
	if versionInfo.CreatedBy != emptyValue {
		versionMap[FieldKeyCreatedBy] = versionInfo.CreatedBy
	}
	if versionInfo.ModifiedAt != emptyValue {
		versionMap[fieldVerKeyModifiedAt] = versionInfo.ModifiedAt
	}
	if versionInfo.ModifiedBy != emptyValue {
		versionMap[fieldVerKeyModifiedBy] = versionInfo.ModifiedBy
	}
	if versionInfo.DeprecatedAt != emptyValue {
		versionMap[fieldVerKeyDeprecatedAt] = versionInfo.DeprecatedAt
	}
	if versionInfo.DeprecatedBy != emptyValue {
		versionMap[fieldVerKeyDeprecatedBy] = versionInfo.DeprecatedBy
	}
	if versionInfo.ArchivedAt != emptyValue {
		versionMap[FieldKeyArchivedAt] = versionInfo.ArchivedAt
	}
	if versionInfo.ArchivedBy != emptyValue {
		versionMap[FieldKeyArchivedBy] = versionInfo.ArchivedBy
	}
	if versionInfo.DeletedAt != emptyValue {
		versionMap[fieldVerKeyDeletedAt] = versionInfo.DeletedAt
	}
	if versionInfo.DeletedBy != emptyValue {
		versionMap[fieldVerKeyDeletedBy] = versionInfo.DeletedBy
	}
	if versionInfo.Version != emptyValue {
		versionMap[FieldKeyVersion] = versionInfo.Version
	}
	if versionInfo.PreviousVersion != emptyValue {
		versionMap[fieldVerKeyPreviousVersion] = versionInfo.PreviousVersion
	}
	if versionInfo.BreakingChange {
		versionMap[fieldVerKeyBreakingChange] = true
	}
	if versionInfo.ChangeReason != emptyValue {
		versionMap[fieldVerKeyChangeReason] = versionInfo.ChangeReason
	}
	if versionInfo.MigrationNotes != emptyValue {
		versionMap[fieldVerKeyMigrationNotes] = versionInfo.MigrationNotes
	}
	if versionInfo.ReplacedBy != emptyValue {
		versionMap[fieldVerKeyReplacedBy] = versionInfo.ReplacedBy
	}

	fieldDef[fieldVerKeyVersionInfo] = versionMap
}

// MarkFieldCreated marks a field as newly created
func MarkFieldCreated(fieldDef map[string]any, createdBy string) {
	versionInfo := GetFieldVersionInfo(fieldDef)
	if versionInfo.CreatedAt == emptyValue {
		versionInfo.State = FieldStateCreated
		versionInfo.CreatedAt = zqktime.NowRFC3339UTC()
		versionInfo.CreatedBy = createdBy
		versionInfo.Version = InitialFieldVersion
		SetFieldVersionInfo(fieldDef, versionInfo)
	}
}

// MarkFieldModified marks a field as modified (with breaking change detection)
func MarkFieldModified(fieldDef map[string]any, modifiedBy string, breakingChange bool, reason, migrationNotes string) {
	versionInfo := GetFieldVersionInfo(fieldDef)

	// Increment version
	if versionInfo.Version == emptyValue {
		versionInfo.Version = InitialFieldVersion
	}
	versionInfo.PreviousVersion = versionInfo.Version

	// Bump version based on breaking change
	if breakingChange {
		// Major version bump for breaking changes
		versionInfo.Version = incrementMajorVersion(versionInfo.Version)
	} else {
		// Minor version bump for non-breaking changes
		versionInfo.Version = incrementMinorVersion(versionInfo.Version)
	}

	versionInfo.State = FieldStateModified
	versionInfo.ModifiedAt = zqktime.NowRFC3339UTC()
	versionInfo.ModifiedBy = modifiedBy
	versionInfo.BreakingChange = breakingChange
	versionInfo.ChangeReason = reason
	versionInfo.MigrationNotes = migrationNotes

	SetFieldVersionInfo(fieldDef, versionInfo)
}

func mutateFieldVersionInfo(fieldDef map[string]any, fn func(*FieldVersionInfo)) {
	info := GetFieldVersionInfo(fieldDef)
	fn(info)
	SetFieldVersionInfo(fieldDef, info)
}

func mutateFieldLifecycle(fieldDef map[string]any, state FieldLifecycleState, author, replacedBy, reason string) {
	mutateFieldVersionInfo(fieldDef, func(v *FieldVersionInfo) {
		now := zqktime.NowRFC3339UTC()
		v.State = state
		v.ReplacedBy, v.ChangeReason = replacedBy, reason
		switch state {
		case FieldStateDeprecated:
			v.DeprecatedAt, v.DeprecatedBy = now, author
		case FieldStateArchived:
			v.ArchivedAt, v.ArchivedBy = now, author
		case FieldStateDeleted:
			v.DeletedAt, v.DeletedBy = now, author
		}
	})
}

// MarkFieldDeprecated marks a field as deprecated
func MarkFieldDeprecated(fieldDef map[string]any, deprecatedBy, replacedBy, reason string) {
	mutateFieldLifecycle(fieldDef, FieldStateDeprecated, deprecatedBy, replacedBy, reason)
}

// MarkFieldArchived marks a field as archived
func MarkFieldArchived(fieldDef map[string]any, archivedBy, reason string) {
	mutateFieldLifecycle(fieldDef, FieldStateArchived, archivedBy, "", reason)
}

// MarkFieldDeleted marks a field as deleted
func MarkFieldDeleted(fieldDef map[string]any, deletedBy, replacedBy, reason string) {
	mutateFieldLifecycle(fieldDef, FieldStateDeleted, deletedBy, replacedBy, reason)
}

func anySliceToStringSet(slice []any) map[string]bool {
	set := make(map[string]bool, len(slice))
	for _, v := range slice {
		if str, ok := v.(string); ok {
			set[str] = true
		}
	}
	return set
}

// DetectBreakingChange compares two field definitions and detects if the change is breaking
func DetectBreakingChange(oldFieldDef, newFieldDef map[string]any) (bool, []string) {
	var breakingReasons []string

	// Check type changes
	oldType, oldHasType := oldFieldDef[FieldKeyType].(string)
	newType, newHasType := newFieldDef[FieldKeyType].(string)
	if oldHasType && newHasType && oldType != newType {
		breakingReasons = append(breakingReasons, fmt.Sprintf("type changed from %s to %s", oldType, newType))
	}

	// Check required changes (adding required is breaking, including when old field had no validation block)
	oldValidation, oldHasValidation := oldFieldDef[fieldSpecKeyValidation].(map[string]any)
	newValidation, newHasValidation := newFieldDef[fieldSpecKeyValidation].(map[string]any)
	if newHasValidation {
		oldRequired := false
		if oldHasValidation {
			oldRequired, _ = oldValidation[fieldSpecKeyRequired].(bool)
		}
		newRequired, newHasRequired := newValidation[fieldSpecKeyRequired].(bool)
		if newHasRequired && !oldRequired && newRequired {
			breakingReasons = append(breakingReasons, "field changed from optional to required")
		}
	}

	// Check enum changes (removing values is breaking)
	oldEnum, oldHasEnum := oldValidation[fieldSpecKeyEnum].([]any)
	newEnum, newHasEnum := newValidation[fieldSpecKeyEnum].([]any)
	if oldHasEnum && newHasEnum {
		newEnumSet := anySliceToStringSet(newEnum)
		for _, v := range oldEnum {
			if str, ok := v.(string); ok {
				if !newEnumSet[str] {
					breakingReasons = append(breakingReasons, fmt.Sprintf("enum value %s removed", str))
				}
			}
		}
	}

	// Check pattern changes (stricter pattern is breaking)
	oldPattern, oldHasPattern := oldValidation[fieldSpecKeyPattern].(string)
	newPattern, newHasPattern := newValidation[fieldSpecKeyPattern].(string)
	if oldHasPattern && newHasPattern && oldPattern != newPattern {
		breakingReasons = append(breakingReasons, "validation pattern changed")
	}

	// Check trait changes (removing traits can be breaking)
	oldTraits := ExtractFieldTraits(oldFieldDef)
	newTraits := ExtractFieldTraits(newFieldDef)
	oldTraitSet := make(map[string]bool)
	for _, t := range oldTraits {
		oldTraitSet[t] = true
	}
	for _, t := range newTraits {
		if !oldTraitSet[t] {
			// New trait added - not breaking
		}
	}
	// Check for removed traits
	newTraitSet := make(map[string]bool)
	for _, t := range newTraits {
		newTraitSet[t] = true
	}
	for _, t := range oldTraits {
		if !newTraitSet[t] {
			// Trait removed - potentially breaking depending on trait
			if t == "readable" || t == "writable" {
				breakingReasons = append(breakingReasons, fmt.Sprintf("trait %s removed", t))
			}
		}
	}

	return len(breakingReasons) > 0, breakingReasons
}

func parseSemVerCore(version string) (major, minor, patch int, ok bool) {
	trimmed := strings.TrimSpace(version)
	trimmed = strings.TrimPrefix(trimmed, "v")
	if idx := strings.IndexAny(trimmed, "-+"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) < 2 {
		return 0, 0, 0, false
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return 0, 0, 0, false
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil || min < 0 {
		return 0, 0, 0, false
	}
	pat := 0
	if len(parts) >= 3 {
		p, err := strconv.Atoi(parts[2])
		if err != nil || p < 0 {
			return 0, 0, 0, false
		}
		pat = p
	}
	return maj, min, pat, true
}

// incrementMajorVersion increments the major version (e.g., 1.2.3 -> 2.0.0, 9.0.0 -> 10.0.0)
func incrementMajorVersion(version string) string {
	if strings.TrimSpace(version) == emptyValue {
		return InitialFieldVersion
	}
	major, _, _, ok := parseSemVerCore(version)
	if !ok {
		return version
	}
	return fmt.Sprintf("%d.0.0", major+1)
}

// incrementMinorVersion increments the minor version (e.g., 1.9.3 -> 1.10.0)
func incrementMinorVersion(version string) string {
	if strings.TrimSpace(version) == emptyValue {
		return InitialFieldVersion
	}
	major, minor, _, ok := parseSemVerCore(version)
	if !ok {
		return version
	}
	return fmt.Sprintf("%d.%d.0", major, minor+1)
}
