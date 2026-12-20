package storage_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"gopkg.in/yaml.v3"
)

var hashPreconditionPattern = regexp.MustCompile("(?i)hash|content_hash|sealed")

// TestDocEntryIntegrity_Suite is the primary catalyst test case (TST-DOC-INTEGRITY-001)
// satisfying Requirement REQ-DOC-INTEGRITY-001 and validating criteria:
// - CRIT-DOC-INTEGRITY-001 (Spec definition of content_hash and content_size)
// - CRIT-DOC-INTEGRITY-002 (Lifecycle transition preconditions)
// - CRIT-DOC-INTEGRITY-003 (Verification and drift detection)
// - CRIT-DOC-INTEGRITY-004 (Automated sealing of hash and size)
func TestDocEntryIntegrity_Suite(t *testing.T) {
	t.Run("CRIT-DOC-INTEGRITY-001_SpecDefinition", verifyDocEntrySpecDefinition)
	t.Run("CRIT-DOC-INTEGRITY-002_LifecyclePreconditions", verifyDocEntryLifecyclePreconditions)
	t.Run("CRIT-DOC-INTEGRITY-003_DriftDetection", verifyDocEntryDriftDetection)
	t.Run("CRIT-DOC-INTEGRITY-004_AutomatedSealing", verifyDocEntryAutomatedSealing)
}

func verifyDocEntrySpecDefinition(t *testing.T) {
	specPath := filepath.Join("..", "..", "packs", "library", "specs", "doc_entry.yaml")
	if _, err := os.Stat(specPath); err != nil {
		specPath = filepath.Join("..", "..", paths.ProcessInternalObjectSpecsDir, "pm", "doc_entry.yaml")
	}
	//nolint:gosec
	data, err := fileutil.ReadFile(specPath)
	if err != nil {
		t.Fatalf("Failed to read doc_entry spec at %s: %v", specPath, err)
	}

	var spec struct {
		Fields map[string]struct {
			Type       string `yaml:"type"`
			Validation struct {
				Pattern string `yaml:"pattern"`
			} `yaml:"validation"`
		} `yaml:"fields"`
	}

	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatalf("Failed to parse doc_entry spec YAML: %v", err)
	}

	hashField, hasHash := spec.Fields["content_hash"]
	if !hasHash {
		t.Fatalf("doc_entry spec is missing required field: content_hash")
	}
	if hashField.Type != "string" {
		t.Errorf("expected content_hash type string, got %s", hashField.Type)
	}
	if hashField.Validation.Pattern != "^[a-f0-9]{64}$" {
		t.Errorf("expected content_hash pattern ^[a-f0-9]{64}$, got %s", hashField.Validation.Pattern)
	}

	sizeField, hasSize := spec.Fields["content_size"]
	if !hasSize {
		t.Fatalf("doc_entry spec is missing required field: content_size")
	}
	if sizeField.Type != "integer" && sizeField.Type != "int" {
		t.Errorf("expected content_size type integer, got %s", sizeField.Type)
	}
}

func verifyDocEntryLifecyclePreconditions(t *testing.T) {
	lifecyclePath := filepath.Join("..", "..", "packs", "library", "lifecycles", "doc_entry_lifecycle.yaml")
	if _, err := os.Stat(lifecyclePath); err != nil {
		lifecyclePath = filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir, "pm", "doc_entry_lifecycle.yaml")
	}
	//nolint:gosec
	data, err := fileutil.ReadFile(lifecyclePath)
	if err != nil {
		t.Fatalf("Failed to read doc_entry lifecycle at %s: %v", lifecyclePath, err)
	}

	var lc struct {
		Transitions []struct {
			From          string   `yaml:"from"`
			To            string   `yaml:"to"`
			Preconditions []string `yaml:"preconditions"`
		} `yaml:"transitions"`
	}

	if err := yaml.Unmarshal(data, &lc); err != nil {
		t.Fatalf("Failed to parse doc_entry lifecycle YAML: %v", err)
	}

	foundReviewToPublished := false
	foundOriginatedToDraft := false
	foundDraftToReview := false

	for _, tr := range lc.Transitions {
		if tr.From == "originated" && tr.To == "draft" {
			foundOriginatedToDraft = true
			if len(tr.Preconditions) == 0 {
				t.Errorf("originated -> draft transition missing preconditions")
			}
		}
		if tr.From == "draft" && tr.To == "review" {
			foundDraftToReview = true
			if len(tr.Preconditions) == 0 {
				t.Errorf("draft -> review transition missing preconditions")
			}
		}
		if tr.From == "review" && tr.To == "published" {
			foundReviewToPublished = true
			if len(tr.Preconditions) == 0 {
				t.Errorf("review -> published transition missing preconditions")
			}
			hasHashPrecondition := false
			for _, p := range tr.Preconditions {
				matched := hashPreconditionPattern.MatchString(p)
				var matchErr error
				if matchErr != nil {
					t.Fatalf("invalid precondition regex: %v", matchErr)
				}
				if matched {
					hasHashPrecondition = true
					break
				}
			}
			if !hasHashPrecondition {
				t.Errorf("review -> published transition requires content_hash sealing precondition, got %v", tr.Preconditions)
			}
		}
	}

	if !foundOriginatedToDraft {
		t.Errorf("missing originated -> draft transition")
	}
	if !foundDraftToReview {
		t.Errorf("missing draft -> review transition")
	}
	if !foundReviewToPublished {
		t.Errorf("missing review -> published transition")
	}
}

func verifyDocEntryDriftDetection(t *testing.T) {
	tmpDir := t.TempDir()
	relDoc := "docs/architecture/sample.md"
	fullDocPath := filepath.Join(tmpDir, relDoc)
	if err := fileutil.MkdirAll(filepath.Dir(fullDocPath), paths.DirPerm750); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}

	initialContent := "# Architecture Sample\nOriginal content."
	if err := fileutil.WriteFile(fullDocPath, []byte(initialContent), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write initial doc: %v", err)
	}

	h := sha256.Sum256([]byte(initialContent))
	expectedHash := hex.EncodeToString(h[:])
	expectedSize := int64(len(initialContent))

	docObj := map[string]any{
		objects.FieldKeyID:     "DOC-SAMPLE-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: "published",
		objects.FieldKeyPath:   "prefix:" + relDoc,
		"content_hash":         expectedHash,
		"content_size":         expectedSize,
	}

	// 1. Clean verification
	violations := storage.ValidateDocEntryIntegrity(tmpDir, docObj)
	if len(violations) != 0 {
		t.Errorf("expected 0 violations for pristine doc, got %d: %+v", len(violations), violations)
	}

	// 2. Drift verification: content modified
	modifiedContent := "# Architecture Sample\nTampered content!"
	if err := fileutil.WriteFile(fullDocPath, []byte(modifiedContent), paths.FilePerm644); err != nil {
		t.Fatalf("failed to tamper doc: %v", err)
	}
	driftViolations := storage.ValidateDocEntryIntegrity(tmpDir, docObj)
	if len(driftViolations) == 0 {
		t.Errorf("expected drift violations for modified content, got 0")
	} else {
		foundHashMismatch := false
		for _, v := range driftViolations {
			if v.Code == storage.DocIntegrityCodeHashMismatch {
				foundHashMismatch = true
				if !strings.Contains(v.Message, "docman verify --auto-seal") {
					t.Errorf("expected hash drift message to suggest docman verify --auto-seal (#2703), got: %s", v.Message)
				}
				break
			}
		}
		if !foundHashMismatch {
			t.Errorf("expected DocIntegrityCodeHashMismatch, got %+v", driftViolations)
		}
	}

	// 3. Unreachable target: file removed
	if err := os.Remove(fullDocPath); err != nil {
		t.Fatalf("failed to remove doc: %v", err)
	}
	missingViolations := storage.ValidateDocEntryIntegrity(tmpDir, docObj)
	if len(missingViolations) == 0 {
		t.Errorf("expected missing target violation, got 0")
	} else {
		foundTargetMissing := false
		for _, v := range missingViolations {
			if v.Code == storage.DocIntegrityCodeTargetMissing {
				foundTargetMissing = true
				break
			}
		}
		if !foundTargetMissing {
			t.Errorf("expected DocIntegrityCodeTargetMissing, got %+v", missingViolations)
		}
	}

	// 4. Unsealed published doc
	docObjUnsealed := map[string]any{
		objects.FieldKeyID:     "DOC-SAMPLE-002",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: "published",
		objects.FieldKeyPath:   "prefix:" + relDoc,
		// content_hash missing
	}
	// recreate file
	if err := fileutil.WriteFile(fullDocPath, []byte(initialContent), paths.FilePerm644); err != nil {
		t.Fatalf("failed to recreate doc: %v", err)
	}
	unsealedViolations := storage.ValidateDocEntryIntegrity(tmpDir, docObjUnsealed)
	foundUnsealed := false
	for _, v := range unsealedViolations {
		if v.Code == storage.DocIntegrityCodeUnsealedPublished {
			foundUnsealed = true
			break
		}
	}
	if !foundUnsealed {
		t.Errorf("expected DocIntegrityCodeUnsealedPublished for published doc with missing hash, got %+v", unsealedViolations)
	}
}

func verifyDocEntryAutomatedSealing(t *testing.T) {
	tmpDir := t.TempDir()
	relDoc := "docs/architecture/seal_test.md"
	fullDocPath := filepath.Join(tmpDir, relDoc)
	if err := fileutil.MkdirAll(filepath.Dir(fullDocPath), paths.DirPerm750); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	content := "# Seal Test Doc\nTesting automated SHA-256 sealing."
	if err := fileutil.WriteFile(fullDocPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write doc: %v", err)
	}

	computedHash, computedSize, err := storage.ComputeFileIntegrity(fullDocPath)
	if err != nil {
		t.Fatalf("ComputeFileIntegrity failed: %v", err)
	}

	expectedHashBytes := sha256.Sum256([]byte(content))
	expectedHash := hex.EncodeToString(expectedHashBytes[:])
	if computedHash != expectedHash {
		t.Errorf("expected hash %s, got %s", expectedHash, computedHash)
	}
	if computedSize != int64(len(content)) {
		t.Errorf("expected size %d, got %d", len(content), computedSize)
	}
}

func TestValidateDocEntryIntegrity_SymlinkedProjectRoot(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	realRoot := filepath.Join(base, "real-root")
	outsideDir := filepath.Join(base, "outside")
	symlinkRoot := filepath.Join(base, "symlink-root")

	if err := fileutil.MkdirAll(filepath.Join(realRoot, "docs"), paths.DirPerm750); err != nil {
		t.Fatalf("failed to create realRoot docs dir: %v", err)
	}
	if err := fileutil.MkdirAll(outsideDir, paths.DirPerm750); err != nil {
		t.Fatalf("failed to create outsideDir: %v", err)
	}
	if err := os.Symlink(realRoot, symlinkRoot); err != nil {
		t.Fatalf("failed to create symlinked project root: %v", err)
	}

	validContent := "# Symlinked Root Doc\nValid content.\n"
	validDocPath := filepath.Join(realRoot, "docs", "valid.md")
	if err := fileutil.WriteFile(validDocPath, []byte(validContent), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write valid doc: %v", err)
	}

	outsidePath := filepath.Join(outsideDir, "outside.md")
	if err := fileutil.WriteFile(outsidePath, []byte("# Outside\nSecret.\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write outside doc: %v", err)
	}

	escapeLink := filepath.Join(realRoot, "docs", "escape.md")
	if err := os.Symlink(outsidePath, escapeLink); err != nil {
		t.Fatalf("failed to create escaping symlink: %v", err)
	}

	sum := sha256.Sum256([]byte(validContent))
	expectedHash := hex.EncodeToString(sum[:])

	t.Run("valid_doc_inside_symlink_root", func(t *testing.T) {
		docObj := map[string]any{
			objects.FieldKeyID:     "DOC-SYMLINK-ROOT-OK",
			objects.FieldKeyKind:   objects.KindDocEntry,
			objects.FieldKeyStatus: "published",
			objects.FieldKeyPath:   "docs/valid.md",
			"content_hash":         expectedHash,
			"content_size":         int64(len(validContent)),
		}
		violations := storage.ValidateDocEntryIntegrity(symlinkRoot, docObj)
		if len(violations) != 0 {
			t.Fatalf("expected 0 violations for valid doc under symlinked project root, got %+v", violations)
		}
	})

	t.Run("escaping_symlink_inside_symlink_root_rejected", func(t *testing.T) {
		docObj := map[string]any{
			objects.FieldKeyID:     "DOC-SYMLINK-ROOT-ESCAPE",
			objects.FieldKeyKind:   objects.KindDocEntry,
			objects.FieldKeyStatus: "published",
			objects.FieldKeyPath:   "docs/escape.md",
		}
		violations := storage.ValidateDocEntryIntegrity(symlinkRoot, docObj)
		if len(violations) != 1 || violations[0].Code != storage.DocIntegrityCodeTargetUnreadable {
			t.Fatalf("expected single %s violation for escaping symlink, got %+v", storage.DocIntegrityCodeTargetUnreadable, violations)
		}
	})

	t.Run("parent_traversal_from_symlink_root_rejected", func(t *testing.T) {
		docObj := map[string]any{
			objects.FieldKeyID:     "DOC-SYMLINK-ROOT-TRAVERSAL",
			objects.FieldKeyKind:   objects.KindDocEntry,
			objects.FieldKeyStatus: "published",
			objects.FieldKeyPath:   "../outside.md",
		}
		violations := storage.ValidateDocEntryIntegrity(symlinkRoot, docObj)
		if len(violations) != 1 || violations[0].Code != storage.DocIntegrityCodeTargetUnreadable {
			t.Fatalf("expected single %s violation for traversal path, got %+v", storage.DocIntegrityCodeTargetUnreadable, violations)
		}
	})
}

func TestDocEntryIntegrity_ASTAudit(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"doc_entry_integrity.go", "doc_entry_integrity_test.go"} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AST audit failed for %s: %v", file, err)
		}
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
				t.Errorf("Prohibited AST violation in %s [%s] %s at line %d: %s", file, v.Severity, v.Type, v.Pos.Line, v.Message)
			}
		}
	}
}
