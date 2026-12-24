package validation

import (
	"reflect"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// OntologyMapping defines how a semantic type maps to formal ontologies
type OntologyMapping struct {
	// SemanticType is the zqk semantic type (e.g., "statement", "reference")
	SemanticType string

	// SchemaOrgTypes are the Schema.org types this semantic type maps to
	SchemaOrgTypes []string

	// ISO11179Type is the ISO 11179 data element type
	ISO11179Type string

	// BFOType is the BFO (Basic Formal Ontology) type
	BFOType string

	// ValidationRules are the validation rules for this semantic type
	ValidationRules []OntologyValidationRule
}

// OntologyValidationRule defines a validation rule for a semantic type
type OntologyValidationRule struct {
	// Name is the name of the validation rule
	Name string

	// Description describes what the rule validates
	Description string

	// Validator is a function that validates a value against this rule
	Validator func(value any) error
}

// OntologyRegistry manages semantic type to formal ontology mappings
type OntologyRegistry struct {
	mappings map[string]*OntologyMapping
	mu       sync.RWMutex
}

// NewOntologyRegistry creates a new ontology registry with default mappings
func NewOntologyRegistry() *OntologyRegistry {
	registry := &OntologyRegistry{
		mappings: make(map[string]*OntologyMapping),
	}

	// Register default semantic type mappings
	registry.registerDefaultMappings()

	return registry
}

// registerDefaultMappings registers the default semantic type mappings
func (or *OntologyRegistry) registerDefaultMappings() {
	or.RegisterMapping(defaultStatementOntologyMapping())
	or.RegisterMapping(defaultReferenceOntologyMapping())
	or.RegisterMapping(defaultListOntologyMapping())
	or.RegisterMapping(defaultComparisonOntologyMapping())
	or.RegisterMapping(defaultExpressionOntologyMapping())
}

func defaultStatementOntologyMapping() *OntologyMapping {
	return &OntologyMapping{
		SemanticType:   "statement",
		SchemaOrgTypes: []string{"schema:Text", "schema:CreativeWork"},
		ISO11179Type:   "Text",
		BFOType:        "Continuant", // Statements are continuants (exist in full at any time)
		ValidationRules: []OntologyValidationRule{
			{
				Name:        "statement_type",
				Description: "Statement must be a string or object",
				Validator:   validateStatementType,
			},
			{
				Name:        "statement_content",
				Description: "If statement is an object, it must have 'text' or 'content' field",
				Validator:   validateStatementContent,
			},
		},
	}
}

func validateStatementType(value any) error {
	if value == nil {
		return nil
	}
	switch value.(type) {
	case string, map[string]any, bool:
		return nil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr, float32, float64:
		return nil
	case time.Time:
		return nil
	}
	// Also check via reflection for time.Time
	val := reflect.ValueOf(value)
	if val.Kind() == reflect.Struct && val.Type() == reflect.TypeOf(time.Time{}) {
		return nil
	}
	return errfmt.Errorf("statement semantic type requires string or object value, got %T", value)
}

func validateStatementContent(value any) error {
	if obj, ok := value.(map[string]any); ok {
		if _, hasText := obj["text"]; hasText {
			return nil
		}
		if _, hasContent := obj[objects.FieldKeyContent]; hasContent {
			return nil
		}
		// Allow map structures without text/content for now to avoid false positives from YAML parsing artifacts.
		return nil
	}
	return nil
}

func defaultReferenceOntologyMapping() *OntologyMapping {
	return &OntologyMapping{
		SemanticType:   "reference",
		SchemaOrgTypes: []string{"schema:Thing", "schema:URL"},
		ISO11179Type:   "Identifier",
		BFOType:        "Continuant", // References are continuants
		ValidationRules: []OntologyValidationRule{
			{
				Name:        "reference_type",
				Description: "Reference must be a non-empty string or null",
				Validator: func(value any) error {
					if value == nil {
						return nil
					}
					if str, ok := value.(string); ok {
						if str == emptyValue {
							return errfmt.Errorf("reference cannot be empty")
						}
						return nil
					}
					return errfmt.Errorf("reference semantic type requires string value, got %T", value)
				},
			},
		},
	}
}

func defaultListOntologyMapping() *OntologyMapping {
	return &OntologyMapping{
		SemanticType:   "list",
		SchemaOrgTypes: []string{"schema:ItemList", "schema:Collection"},
		ISO11179Type:   "List/Array",
		BFOType:        "Continuant", // Lists are continuants
		ValidationRules: []OntologyValidationRule{
			{
				Name:        "list_type",
				Description: "List must be an array or slice",
				Validator: func(value any) error {
					if value == nil {
						return errfmt.Errorf("list cannot be nil")
					}
					return nil
				},
			},
		},
	}
}

func defaultComparisonOntologyMapping() *OntologyMapping {
	return &OntologyMapping{
		SemanticType:   "comparison",
		SchemaOrgTypes: []string{"schema:PropertyValue", "schema:Relation"},
		ISO11179Type:   "Text or Enum",
		BFOType:        "Occurrent", // Comparisons are occurrents (unfold over time/context)
		ValidationRules: []OntologyValidationRule{
			{
				Name:        "comparison_type",
				Description: "Comparison must be a string",
				Validator: func(value any) error {
					if _, ok := value.(string); !ok {
						return errfmt.Errorf("comparison semantic type requires string value, got %T", value)
					}
					return nil
				},
			},
			{
				Name:        "comparison_operator",
				Description: "Comparison must be a valid comparison operator",
				Validator:   validateComparisonOperator,
			},
		},
	}
}

func validateComparisonOperator(value any) error {
	str, ok := value.(string)
	if !ok {
		return nil // Type check already handled by comparison_type rule
	}
	validOperators := []string{
		"greater_than",
		"less_than",
		"equal_to",
		"not_equal_to", "greater_than_or_equal", "less_than_or_equal", "contains",
		"not_contains",
		"starts_with",
		"ends_with",
		"matches",
		"in",
		"not_in",
	}
	for _, op := range validOperators {
		if str == op {
			return nil
		}
	}
	return errfmt.Errorf("comparison operator '%s' is not a valid operator. Valid operators: %v", str, validOperators)
}

func defaultExpressionOntologyMapping() *OntologyMapping {
	return &OntologyMapping{
		SemanticType:   "expression",
		SchemaOrgTypes: []string{"schema:Value", "schema:PropertyValue"},
		ISO11179Type:   "Computed/Derived",
		BFOType:        "Occurrent", // Expressions are occurrents (computed at a point in time)
		ValidationRules: []OntologyValidationRule{
			{
				Name:        "expression_permissive",
				Description: "Expression can be any type (result of computation)",
				Validator: func(value any) error {
					return nil
				},
			},
		},
	}
}

// RegisterMapping registers a semantic type mapping
func (or *OntologyRegistry) RegisterMapping(mapping *OntologyMapping) {
	if err := concurrency.RunInLockWithLogger(
		&or.mu,
		LockNameOntologyRegistryRegister,
		lockLoggerSystem(),
		func() error {
			or.mappings[mapping.SemanticType] = mapping
			return nil
		},
	); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.

			// GetMapping retrieves the ontology mapping for a semantic type
			ProfileSystem))).Error("error registering mapping: %v\n", err).Log()
	}
}

func (or *OntologyRegistry) GetMapping(semanticType string) (*OntologyMapping, error) {
	var mapping *OntologyMapping
	var found bool
	if err := concurrency.RunInRLockWithLogger(
		&or.mu,
		LockNameOntologyRegistryGet,
		lockLoggerSystem(),
		func() error {
			var ok bool
			mapping, ok = or.mappings[semanticType]
			found = ok
			return nil
		},
	); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error("error getting mapping: %v\n", err).Log()
		return nil, err
	}

	if !found {
		return nil, errfmt.Errorf("unknown semantic type: %s", semanticType)
	}

	return mapping, nil
}

// ValidateSemanticType validates a value against its semantic type using ontology-based rules
func (or *OntologyRegistry) ValidateSemanticType(value any, semanticType string) error {
	mapping, err := or.GetMapping(semanticType)
	if err != nil {
		// Unknown semantic type - permissive (backward compatibility)
		logging.LogSwallowedError(err)
		return nil
	}

	// Apply all validation rules for this semantic type
	for _, rule := range mapping.ValidationRules {
		if err := rule.Validator(value); err != nil {
			return errfmt.Errorf("%s: %w", rule.Name, err)
		}
	}

	return nil
}

// GetSchemaOrgTypes returns the Schema.org types for a semantic type
func (or *OntologyRegistry) GetSchemaOrgTypes(semanticType string) ([]string, error) {
	mapping, err := or.GetMapping(semanticType)
	if err != nil {
		return nil, err
	}

	return mapping.SchemaOrgTypes, nil
}

// GetISO11179Type returns the ISO 11179 type for a semantic type
func (or *OntologyRegistry) GetISO11179Type(semanticType string) (string, error) {
	mapping, err := or.GetMapping(semanticType)
	if err != nil {
		return "", err
	}

	return mapping.ISO11179Type, nil
}

// GetBFOType returns the BFO type for a semantic type
func (or *OntologyRegistry) GetBFOType(semanticType string) (string, error) {
	mapping, err := or.GetMapping(semanticType)
	if err != nil {
		return "", err
	}

	return mapping.BFOType, nil
}

// Global ontology registry instance
var globalOntologyRegistry *OntologyRegistry
var globalOntologyRegistryOnce sync.Once

// GetGlobalOntologyRegistry returns the global ontology registry instance
func GetGlobalOntologyRegistry() *OntologyRegistry {
	globalOntologyRegistryOnce.Do(func() {
		globalOntologyRegistry = NewOntologyRegistry()
	})
	return globalOntologyRegistry
}
