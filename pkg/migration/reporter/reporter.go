package reporter

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// MigrationReport contains migration statistics and results
type MigrationReport struct {
	StartTime         time.Time
	EndTime           time.Time
	Duration          time.Duration
	ObjectsScanned    int
	ObjectsMigrated   int
	DocumentsCreated  int
	EntitiesCreated   int
	EdgesCreated      int
	Errors            []ReportError
	Warnings          []string
	ValidationResults *ValidationReport
}

// ReportError represents an error during migration
type ReportError struct {
	Type       string // "parse", "validation", "reference", "write"
	ObjectID   string
	ObjectType string
	Message    string
	FilePath   string
}

// ValidationReport contains validation results
type ValidationReport struct {
	UnresolvedReferences  []string
	OrphanedEntities      []string
	DuplicateIDs          []string
	InvalidEdgeTypes      []string
	MissingRequiredFields []ReportError
}

// Reporter generates migration reports
type Reporter struct {
	mu     sync.RWMutex
	report *MigrationReport
}

func newEmptyMigrationReport() *MigrationReport {
	return &MigrationReport{
		StartTime: time.Now(),
		Errors:    make([]ReportError, 0),
		Warnings:  make([]string, 0),
		ValidationResults: &ValidationReport{
			UnresolvedReferences:  make([]string, 0),
			OrphanedEntities:      make([]string, 0),
			DuplicateIDs:          make([]string, 0),
			InvalidEdgeTypes:      make([]string, 0),
			MissingRequiredFields: make([]ReportError, 0),
		},
	}
}

// NewReporter creates a new reporter
func NewReporter() *Reporter {
	return &Reporter{
		report: newEmptyMigrationReport(),
	}
}

func (r *Reporter) ensureReportLocked() *MigrationReport {
	if r.report == nil {
		r.report = newEmptyMigrationReport()
	}
	if r.report.ValidationResults == nil {
		r.report.ValidationResults = &ValidationReport{
			UnresolvedReferences:  make([]string, 0),
			OrphanedEntities:      make([]string, 0),
			DuplicateIDs:          make([]string, 0),
			InvalidEdgeTypes:      make([]string, 0),
			MissingRequiredFields: make([]ReportError, 0),
		}
	}
	return r.report
}

func cloneMigrationReport(src *MigrationReport) *MigrationReport {
	if src == nil {
		return newEmptyMigrationReport()
	}
	cp := *src
	cp.Errors = slices.Clone(src.Errors)
	cp.Warnings = slices.Clone(src.Warnings)
	if src.ValidationResults != nil {
		vr := *src.ValidationResults
		vr.UnresolvedReferences = slices.Clone(src.ValidationResults.UnresolvedReferences)
		vr.OrphanedEntities = slices.Clone(src.ValidationResults.OrphanedEntities)
		vr.DuplicateIDs = slices.Clone(src.ValidationResults.DuplicateIDs)
		vr.InvalidEdgeTypes = slices.Clone(src.ValidationResults.InvalidEdgeTypes)
		vr.MissingRequiredFields = slices.Clone(src.ValidationResults.MissingRequiredFields)
		cp.ValidationResults = &vr
	}
	return &cp
}

func escapeMarkdownCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(s, "|", "\\|")
}

// Start begins the migration report
func (r *Reporter) Start() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureReportLocked().StartTime = time.Now()
}

// Finish completes the migration report
func (r *Reporter) Finish() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rep := r.ensureReportLocked()
	rep.EndTime = time.Now()
	rep.Duration = rep.EndTime.Sub(rep.StartTime)
}

// RecordObjectScanned records a scanned object
func (r *Reporter) RecordObjectScanned() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureReportLocked().ObjectsScanned++
}

// RecordObjectMigrated records a successfully migrated object
func (r *Reporter) RecordObjectMigrated() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureReportLocked().ObjectsMigrated++
}

// RecordDocumentCreated records a created document node
func (r *Reporter) RecordDocumentCreated() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureReportLocked().DocumentsCreated++
}

// RecordEntityCreated records a created entity node
func (r *Reporter) RecordEntityCreated() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureReportLocked().EntitiesCreated++
}

// RecordEdgeCreated records a created edge
func (r *Reporter) RecordEdgeCreated() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureReportLocked().EdgesCreated++
}

// RecordError records an error
func (r *Reporter) RecordError(errType, objectID, objectType, message, filePath string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rep := r.ensureReportLocked()
	rep.Errors = append(rep.Errors, ReportError{
		Type:       errType,
		ObjectID:   objectID,
		ObjectType: objectType,
		Message:    message,
		FilePath:   filePath,
	})
}

// RecordWarning records a warning
func (r *Reporter) RecordWarning(message string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rep := r.ensureReportLocked()
	rep.Warnings = append(rep.Warnings, message)
}

// RecordUnresolvedReference records an unresolved reference
func (r *Reporter) RecordUnresolvedReference(refID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	vr := r.ensureReportLocked().ValidationResults
	vr.UnresolvedReferences = append(vr.UnresolvedReferences, refID)
}

// RecordOrphanedEntity records an orphaned entity
func (r *Reporter) RecordOrphanedEntity(entityID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	vr := r.ensureReportLocked().ValidationResults
	vr.OrphanedEntities = append(vr.OrphanedEntities, entityID)
}

// RecordDuplicateID records a duplicate ID
func (r *Reporter) RecordDuplicateID(id string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	vr := r.ensureReportLocked().ValidationResults
	vr.DuplicateIDs = append(vr.DuplicateIDs, id)
}

// RecordInvalidEdgeType records an invalid edge type
func (r *Reporter) RecordInvalidEdgeType(edgeType string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	vr := r.ensureReportLocked().ValidationResults
	vr.InvalidEdgeTypes = append(vr.InvalidEdgeTypes, edgeType)
}

// RecordMissingRequiredField records a missing required field
func (r *Reporter) RecordMissingRequiredField(objectID, objectType, field, filePath string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	vr := r.ensureReportLocked().ValidationResults
	vr.MissingRequiredFields = append(vr.MissingRequiredFields, ReportError{
		Type:       "validation",
		ObjectID:   objectID,
		ObjectType: objectType,
		Message:    fmt.Sprintf("missing required field: %s", field),
		FilePath:   filePath,
	})
}

// GetReport returns a defensive snapshot of the current report
func (r *Reporter) GetReport() *MigrationReport {
	if r == nil {
		return newEmptyMigrationReport()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return cloneMigrationReport(r.report)
}

// GenerateJSON generates a JSON report
func (r *Reporter) GenerateJSON(outputPath string) error {
	if r == nil {
		return errfmt.Newf("reporter cannot be nil")
	}
	if err := strutil.ErrorOnBlank(outputPath, "output path is required"); err != nil {
		return err
	}
	snapshot := r.GetReport()
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return errfmt.Newf("failed to marshal report").Wrap(err)
	}

	if err := fileutil.WriteFileAtomic(strings.TrimSpace(outputPath), data, paths.FilePerm644); err != nil {
		return errfmt.Newf("failed to write report").Wrap(err)
	}

	return nil
}

// GenerateMarkdown generates a markdown report
func (r *Reporter) GenerateMarkdown(outputPath string) error {
	if r == nil {
		return errfmt.Newf("reporter cannot be nil")
	}
	if err := strutil.ErrorOnBlank(outputPath, "output path is required"); err != nil {
		return err
	}
	snapshot := r.GetReport()
	var report strings.Builder

	report.WriteString("# Migration Report\n\n")
	fmt.Fprintf(&report, "**Start Time**: %s\n", snapshot.StartTime.Format(time.RFC3339))
	fmt.Fprintf(&report, "**End Time**: %s\n", snapshot.EndTime.Format(time.RFC3339))
	fmt.Fprintf(&report, "**Duration**: %s\n\n", snapshot.Duration.Round(time.Second))

	report.WriteString("## Statistics\n\n")
	report.WriteString("| Metric | Count |\n")
	report.WriteString("|--------|-------|\n")
	fmt.Fprintf(&report, "| Objects Scanned | %d |\n", snapshot.ObjectsScanned)
	fmt.Fprintf(&report, "| Objects Migrated | %d |\n", snapshot.ObjectsMigrated)
	fmt.Fprintf(&report, "| Documents Created | %d |\n", snapshot.DocumentsCreated)
	fmt.Fprintf(&report, "| Entities Created | %d |\n", snapshot.EntitiesCreated)
	fmt.Fprintf(&report, "| Edges Created | %d |\n", snapshot.EdgesCreated)
	fmt.Fprintf(&report, "| Errors | %d |\n", len(snapshot.Errors))
	fmt.Fprintf(&report, "| Warnings | %d |\n\n", len(snapshot.Warnings))

	if len(snapshot.Errors) > 0 {
		report.WriteString("## Errors\n\n")
		report.WriteString("| Type | Object ID | Object Type | Message | File Path |\n")
		report.WriteString("|------|-----------|-------------|---------|-----------|\n")
		for _, err := range snapshot.Errors {
			fmt.Fprintf(&report, "| %s | %s | %s | %s | %s |\n",
				escapeMarkdownCell(err.Type),
				escapeMarkdownCell(err.ObjectID),
				escapeMarkdownCell(err.ObjectType),
				escapeMarkdownCell(err.Message),
				escapeMarkdownCell(err.FilePath))
		}
		report.WriteString("\n")
	}

	if len(snapshot.Warnings) > 0 {
		report.WriteString("## Warnings\n\n")
		for _, warning := range snapshot.Warnings {
			fmt.Fprintf(&report, "- %s\n", warning)
		}
		report.WriteString("\n")
	}

	if snapshot.ValidationResults != nil {
		report.WriteString("## Validation Results\n\n")

		if len(snapshot.ValidationResults.UnresolvedReferences) > 0 {
			report.WriteString("### Unresolved References\n\n")
			for _, ref := range snapshot.ValidationResults.UnresolvedReferences {
				fmt.Fprintf(&report, "- %s\n", ref)
			}
			report.WriteString("\n")
		}

		if len(snapshot.ValidationResults.OrphanedEntities) > 0 {
			report.WriteString("### Orphaned Entities\n\n")
			for _, entity := range snapshot.ValidationResults.OrphanedEntities {
				fmt.Fprintf(&report, "- %s\n", entity)
			}
			report.WriteString("\n")
		}

		if len(snapshot.ValidationResults.DuplicateIDs) > 0 {
			report.WriteString("### Duplicate IDs\n\n")
			for _, id := range snapshot.ValidationResults.DuplicateIDs {
				fmt.Fprintf(&report, "- %s\n", id)
			}
			report.WriteString("\n")
		}

		if len(snapshot.ValidationResults.InvalidEdgeTypes) > 0 {
			report.WriteString("### Invalid Edge Types\n\n")
			for _, edgeType := range snapshot.ValidationResults.InvalidEdgeTypes {
				fmt.Fprintf(&report, "- %s\n", edgeType)
			}
			report.WriteString("\n")
		}

		if len(snapshot.ValidationResults.MissingRequiredFields) > 0 {
			report.WriteString("### Missing Required Fields\n\n")
			for _, err := range snapshot.ValidationResults.MissingRequiredFields {
				fmt.Fprintf(&report, "- %s (%s): %s\n", err.ObjectID, err.ObjectType, err.Message)
			}
			report.WriteString("\n")
		}
	}

	if err := fileutil.WriteFileAtomic(strings.TrimSpace(outputPath), []byte(report.String()), paths.FilePerm644); err != nil {
		return errfmt.Newf("failed to write report").Wrap(err)
	}

	return nil
}
