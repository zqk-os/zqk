package storage

import (
	"context"
	"encoding/json"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/wal"
	"gopkg.in/yaml.v3"
)

// ExportFormat is the serialization format for export (yaml or json).
type ExportFormat string

const (
	ExportFormatYAML ExportFormat = "yaml"
	ExportFormatJSON ExportFormat = "json"
)

// ExportObjects exports objects matching the filter from the storage provider.
// Uses List with pagination to fetch all matching objects, then marshals to the requested format.
// Returns the serialized bytes (YAML array or JSON array of objects).
func ExportObjects(
	ctx context.Context,
	provider ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	storageCtx *pkgctx.StorageContext,
	filter ListFilter,
	format ExportFormat,
) ([]byte, error) {
	if provider == nil || secCtx == nil {
		return nil, errfmt.Errorf(ConstMiscProviderAndSecctxAreRequired)
	}
	if storageCtx == nil {
		storageCtx = pkgctx.GetStorageContext()
	}

	var all []map[string]any
	offset := 0
	limit := filter.Limit
	if limit <= 0 && storageCtx.MaxPageSize > 0 {
		limit = storageCtx.MaxPageSize
	}
	if limit <= 0 {
		limit = 1000
	}

	for {
		f := filter
		f.Offset = offset
		f.Limit = limit
		result, err := provider.List(ctx, secCtx, storageCtx, f)
		if err != nil {
			return nil, errfmt.Newf(ConstMiscListDuringExport).Wrap(err)
		}
		if len(result.Objects) == 0 {
			break
		}
		all = append(all, result.Objects...)
		if len(result.Objects) < limit {
			break
		}
		offset += len(result.Objects)
	}

	return marshalExport(all, format)
}

func marshalExport(records []map[string]any, format ExportFormat) ([]byte, error) {
	switch strings.ToLower(string(format)) {
	case string(ExportFormatYAML), "":
		return yaml.Marshal(records)
	case string(ExportFormatJSON):
		return json.MarshalIndent(records, "", "  ")
	default:
		return nil, errfmt.Errorf(ConstMiscUnsupportedExportFormatSUseYamlOrJson, format)
	}
}

// ImportMode controls how import handles existing objects.
type ImportMode string

const (
	ImportModeCreateOnly ImportMode = "create_only" // Skip objects that already exist
	ImportModeUpsert     ImportMode = "upsert"      // Create or update per object
)

// ImportOptions configures import behavior.
type ImportOptions struct {
	Mode                 ImportMode // create_only or upsert
	ValidateOnly         bool       // If true, only validate; do not write
	ContinueOnError      bool       // If true, continue after per-object errors
	AllowPrivilegedKinds bool       // Internal-only opt-in to allow identity/security kinds (e.g. account, role)
}

// ImportResult holds the result of an import operation.
type ImportResult struct {
	Created      int
	Updated      int
	Skipped      int
	Failed       int
	Errors       []BulkOperationError
	SkippedItems []ImportSkip
}

// ImportSkip describes an object skipped during import (e.g. already exists in create_only mode).
type ImportSkip struct {
	ID     string
	Index  int
	Reason string
}

const (
	provenanceFieldCASAddress     = "cas_address"
	provenanceFieldHash           = "hash"
	importIDPathSeparators        = "/\\"
	importIDTraversalSegment      = ".."
	importSkipReasonAlreadyExists = "already exists"
)

// privilegedImportKinds enumerates identity and security object kinds that cannot be
// created or modified through ordinary object import (issue #1848).
var privilegedImportKinds = map[string]bool{
	"account":      true,
	"role":         true,
	"permission":   true,
	"capability":   true,
	"api_key":      true,
	"credential":   true,
	"secret":       true,
	"token":        true,
	"identity":     true,
	"rbac_binding": true,
}

func validateImportObjectID(id string) error {
	if strings.ContainsAny(id, importIDPathSeparators) || strings.Contains(id, importIDTraversalSegment) {
		return errfmt.Errorf("invalid object id %q: path separators and traversal segments are not allowed", id)
	}
	if strings.TrimSpace(id) != id || strings.HasPrefix(id, ".") {
		return errfmt.Errorf("invalid object id %q: leading/trailing whitespace or leading dot is not allowed", id)
	}
	for _, r := range id {
		if r > 0x7f {
			return errfmt.Errorf("invalid object id %q: non-ASCII characters (including homoglyphs) are not allowed", id)
		}
		isAlphaNum := (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		isAllowedPunct := r == '-' || r == '_' || r == '.' || r == ':'
		if !isAlphaNum && !isAllowedPunct {
			return errfmt.Errorf("invalid object id %q: character %q is not allowed (permitted: ASCII alphanumeric, '-', '_', '.', ':')", id, r)
		}
	}
	return nil
}

func validateImportRecord(obj map[string]any, options ImportOptions) error {
	id, _ := obj[objects.FieldKeyID].(string)
	if id != emptyValue {
		if err := validateImportObjectID(id); err != nil {
			return err
		}
	}
	rawKind, _ := obj[objects.FieldKeyKind].(string)
	lowerKind := strings.ToLower(strings.TrimSpace(rawKind))
	if lowerKind == emptyValue {
		return errfmt.Errorf("invalid object: missing required field %q", objects.FieldKeyKind)
	}
	if !options.AllowPrivilegedKinds && privilegedImportKinds[lowerKind] {
		return errfmt.Errorf("import refused: kind %q is a privileged identity/security kind and cannot be imported", lowerKind)
	}
	if lowerKind == objects.KindAccount {
		username, _ := obj[objects.FieldKeyUsername].(string)
		if strings.TrimSpace(username) == emptyValue {
			return errfmt.Errorf("invalid account object: missing required field %q", objects.FieldKeyUsername)
		}
	}
	return nil
}

func validateImportObjectWALSize(obj map[string]any) error {
	kind, _ := obj[objects.FieldKeyKind].(string)
	if StreamStorageEnabledForKind(kind) {
		return nil
	}
	id, _ := obj[objects.FieldKeyID].(string)
	yamlData, err := yaml.Marshal(obj)
	if err != nil {
		return errfmt.Newf(ConstMiscParseImportData).Wrap(err)
	}
	return wal.ValidateRecordSize(OpCreate, kind, id, yamlData)
}

func stripSystemProvenanceFields(obj map[string]any) {
	delete(obj, objects.FieldKeyCreatedAt)
	delete(obj, objects.FieldKeyCreatedBy)
	delete(obj, objects.FieldKeyUpdatedAt)
	delete(obj, objects.FieldKeyUpdatedBy)
	delete(obj, provenanceFieldCASAddress)
	delete(obj, provenanceFieldHash)
}

func recordImportFailure(result *ImportResult, id string, index int, err error) {
	result.Failed++
	result.Errors = append(result.Errors, BulkOperationError{
		ID:      id,
		Index:   index,
		Error:   err,
		Message: err.Error(),
	})
}

// ImportObjects deserializes data (YAML or JSON array of objects) and creates/updates them
// via the storage provider according to ImportOptions.
func ImportObjects(
	ctx context.Context,
	provider ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	data []byte,
	format ExportFormat,
	options ImportOptions,
) (*ImportResult, error) {
	if provider == nil || secCtx == nil {
		return nil, errfmt.Errorf(ConstMiscProviderAndSecctxAreRequired)
	}

	importRecords, err := unmarshalImport(data, format)
	if err != nil {
		return nil, errfmt.Newf(ConstMiscParseImportData).Wrap(err)
	}

	result := &ImportResult{}

	if options.ValidateOnly {
		return validateImportRecordsOnly(importRecords, options, result)
	}

	switch options.Mode {
	case ImportModeCreateOnly:
		if err := importCreateOnly(ctx, provider, secCtx, importRecords, options, result); err != nil {
			return result, err
		}
	case ImportModeUpsert:
		if err := importUpsert(ctx, provider, secCtx, importRecords, options, result); err != nil {
			return result, err
		}
	default:
		return nil, errfmt.Errorf(ConstMiscUnsupportedImportModeSUseCreateOnlyOrUps, options.Mode)
	}

	if result.Failed > 0 {
		return result, errfmt.Errorf("import completed with %d failure(s)", result.Failed)
	}

	return result, nil
}

func validateImportRecordsOnly(
	importRecords []map[string]any,
	options ImportOptions,
	result *ImportResult,
) (*ImportResult, error) {
	for i, obj := range importRecords {
		id, _ := obj[objects.FieldKeyID].(string)
		if err := validateImportRecord(obj, options); err != nil {
			recordImportFailure(result, id, i, err)
			if !options.ContinueOnError {
				return result, err
			}
			continue
		}
		if err := validateImportObjectWALSize(obj); err != nil {
			recordImportFailure(result, id, i, err)
			if !options.ContinueOnError {
				return result, err
			}
			continue
		}
		result.Skipped++
	}
	if result.Failed > 0 {
		return result, errfmt.Errorf("import dry-run validation failed with %d error(s)", result.Failed)
	}
	return result, nil
}

func importCreateOnly(
	ctx context.Context,
	provider ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	importRecords []map[string]any,
	options ImportOptions,
	result *ImportResult,
) error {
	for i, obj := range importRecords {
		id, _ := obj[objects.FieldKeyID].(string)
		if err := validateImportRecord(obj, options); err != nil {
			recordImportFailure(result, id, i, err)
			if !options.ContinueOnError {
				return err
			}
			continue
		}
		if id != emptyValue {
			exists, err := provider.Exists(ctx, secCtx, id)
			if err != nil {
				recordImportFailure(result, id, i, err)
				if !options.ContinueOnError {
					return err
				}
				continue
			}
			if exists {
				result.Skipped++
				result.SkippedItems = append(result.SkippedItems, ImportSkip{
					ID:     id,
					Index:  i,
					Reason: importSkipReasonAlreadyExists,
				})
				continue
			}
		}

		stripSystemProvenanceFields(obj)
		if err := validateImportObjectWALSize(obj); err != nil {
			recordImportFailure(result, id, i, err)
			if !options.ContinueOnError {
				return err
			}
			continue
		}
		if err := provider.Create(ctx, secCtx, obj); err != nil {
			recordImportFailure(result, id, i, err)
			if !options.ContinueOnError {
				return err
			}
			continue
		}
		result.Created++
	}
	return nil
}

func importUpsert(
	ctx context.Context,
	provider ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	importRecords []map[string]any,
	options ImportOptions,
	result *ImportResult,
) error {
	for i, obj := range importRecords {
		id, _ := obj[objects.FieldKeyID].(string)
		if id == emptyValue {
			missingErr := errfmt.Errorf(ConstMiscObjectMissingId)
			recordImportFailure(result, emptyValue, i, missingErr)
			if !options.ContinueOnError {
				return missingErr
			}
			continue
		}
		if err := validateImportRecord(obj, options); err != nil {
			recordImportFailure(result, id, i, err)
			if !options.ContinueOnError {
				return err
			}
			continue
		}

		stripSystemProvenanceFields(obj)
		if err := validateImportObjectWALSize(obj); err != nil {
			recordImportFailure(result, id, i, err)
			if !options.ContinueOnError {
				return err
			}
			continue
		}

		exists, err := provider.Exists(ctx, secCtx, id)
		if err != nil {
			recordImportFailure(result, id, i, err)
			if !options.ContinueOnError {
				return err
			}
			continue
		}
		if exists {
			updates := buildImportUpdates(obj)
			if err := provider.Update(ctx, secCtx, id, updates); err != nil {
				recordImportFailure(result, id, i, err)
				if !options.ContinueOnError {
					return err
				}
				continue
			}
			result.Updated++
		} else {
			if err := provider.Create(ctx, secCtx, obj); err != nil {
				recordImportFailure(result, id, i, err)
				if !options.ContinueOnError {
					return err
				}
				continue
			}
			result.Created++
		}
	}
	return nil
}

func buildImportUpdates(obj map[string]any) map[string]any {
	updates := make(map[string]any, len(obj))
	for k, v := range obj {
		switch k {
		case objects.FieldKeyID, objects.FieldKeyKind,
			objects.FieldKeyCreatedAt, objects.FieldKeyCreatedBy,
			objects.FieldKeyUpdatedAt, objects.FieldKeyUpdatedBy,
			provenanceFieldCASAddress, provenanceFieldHash:
			continue
		default:
			updates[k] = v
		}
	}
	return updates
}

func unmarshalImport(data []byte, format ExportFormat) ([]map[string]any, error) {
	var importRecords []map[string]any
	switch strings.ToLower(string(format)) {
	case string(ExportFormatYAML), "":
		if err := yaml.Unmarshal(data, &importRecords); err != nil {
			return nil, err
		}
	case string(ExportFormatJSON):
		if err := json.Unmarshal(data, &importRecords); err != nil {
			return nil, err
		}
	default:
		return nil, errfmt.Errorf(ConstMiscUnsupportedImportFormatSUseYamlOrJson, format)
	}
	if importRecords == nil {
		importRecords = []map[string]any{}
	}
	return importRecords, nil
}
