package storage

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Constants for DocIntegrity validation codes
const (
	DocIntegrityCodeTargetMissing     = "DOC_TARGET_MISSING"
	DocIntegrityCodeTargetUnreadable  = "DOC_TARGET_UNREADABLE"
	DocIntegrityCodeHashMismatch      = "DOC_HASH_MISMATCH"
	DocIntegrityCodeSizeMismatch      = "DOC_SIZE_MISMATCH"
	DocIntegrityCodeUnsealedPublished = "DOC_UNSEALED_PUBLISHED"
)

// DocIntegrityViolation captures a cryptographic leash or drift violation on a doc_entry
type DocIntegrityViolation struct {
	ObjectID     string `json:"object_id"`
	Path         string `json:"path"`
	Code         string `json:"code"`
	Severity     string `json:"severity"` // "error", "warning"
	Message      string `json:"message"`
	ExpectedHash string `json:"expected_hash,omitempty"`
	ActualHash   string `json:"actual_hash,omitempty"`
	ExpectedSize int64  `json:"expected_size,omitempty"`
	ActualSize   int64  `json:"actual_size,omitempty"`
}

// ErrDocPathOutsideRoot indicates a doc_entry path escapes the project root lexically or via symlink.
var ErrDocPathOutsideRoot = errors.New("doc_entry path escapes project root")

// ResolveContainedDocEntryPath resolves pathRef strictly within projectRoot and verifies
// both lexical and symlink containment before any file integrity read or auto-seal.
func ResolveContainedDocEntryPath(projectRoot, pathRef string) (string, error) {
	if strings.TrimSpace(projectRoot) == "" || strings.TrimSpace(pathRef) == "" {
		return "", ErrDocPathOutsideRoot
	}
	resolved, err := paths.ResolveDocEntryPath(projectRoot, pathRef)
	if err != nil || resolved == "" {
		normRel := paths.NormalizeDocEntryPathForKey(pathRef)
		if normRel == "" {
			return "", ErrDocPathOutsideRoot
		}
		resolved = filepath.Join(projectRoot, normRel)
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", ErrDocPathOutsideRoot
	}
	absResolved, err := filepath.Abs(resolved)
	if err != nil || !paths.UnderProjectRoot(absRoot, absResolved) {
		return "", ErrDocPathOutsideRoot
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", ErrDocPathOutsideRoot
	}
	realResolved, err := filepath.EvalSymlinks(absResolved)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return absResolved, nil
		}
		return "", ErrDocPathOutsideRoot
	}
	if !paths.UnderProjectRoot(realRoot, realResolved) {
		return "", ErrDocPathOutsideRoot
	}
	return realResolved, nil
}

// ComputeFileIntegrity calculates the SHA-256 hash and byte size of a target file.
func ComputeFileIntegrity(filePath string) (hash string, size int64, err error) {
	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		return "", 0, fmt.Errorf("failed to read file for integrity check: %w", err)
	}

	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), int64(len(data)), nil
}

type docIntegrityMeta struct {
	id           string
	rawPath      string
	status       string
	expectedHash string
	expectedSize int64
}

func extractDocIntegrityMeta(docObj map[string]any) docIntegrityMeta {
	id, _ := docObj[objects.FieldKeyID].(string)
	rawPath, _ := docObj[objects.FieldKeyPath].(string)
	status, _ := docObj[objects.FieldKeyStatus].(string)
	expectedHash, _ := docObj["content_hash"].(string)

	var expectedSize int64
	switch v := docObj["content_size"].(type) {
	case int:
		expectedSize = int64(v)
	case int64:
		expectedSize = v
	case float64:
		expectedSize = int64(v)
	}

	return docIntegrityMeta{
		id:           id,
		rawPath:      rawPath,
		status:       status,
		expectedHash: expectedHash,
		expectedSize: expectedSize,
	}
}

func resolveAndStatDocTarget(projectRoot string, meta docIntegrityMeta) (string, *DocIntegrityViolation) {
	if meta.rawPath == "" {
		return "", &DocIntegrityViolation{
			ObjectID: meta.id,
			Code:     DocIntegrityCodeTargetMissing,
			Severity: "error",
			Message:  "doc_entry path is empty",
		}
	}

	// Resolve the target file path strictly within projectRoot (lexical + symlink containment)
	resolvedPath, err := ResolveContainedDocEntryPath(projectRoot, meta.rawPath)
	if err != nil {
		return "", &DocIntegrityViolation{
			ObjectID: meta.id,
			Path:     meta.rawPath,
			Code:     DocIntegrityCodeTargetUnreadable,
			Severity: "error",
			Message:  fmt.Sprintf("target document path escapes project root: %s", meta.rawPath),
		}
	}

	// Enforce projectRoot containment (lexical + symlink) for project-relative paths.
	if projectRoot != "" && !strings.HasPrefix(meta.rawPath, paths.PathSchemeAbs) && !strings.HasPrefix(meta.rawPath, paths.PathSchemeWeb) {
		if !isDocPathContainedWithinRoot(projectRoot, resolvedPath) {
			return "", &DocIntegrityViolation{
				ObjectID: meta.id,
				Path:     meta.rawPath,
				Code:     DocIntegrityCodeTargetUnreadable,
				Severity: "error",
				Message:  fmt.Sprintf("target document path escapes project root: %s", meta.rawPath),
			}
		}
	}

	info, err := fileutil.Stat(resolvedPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return "", &DocIntegrityViolation{
				ObjectID: meta.id,
				Path:     meta.rawPath,
				Code:     DocIntegrityCodeTargetMissing,
				Severity: "error",
				Message:  fmt.Sprintf("target document file not found at %s", resolvedPath),
			}
		}
		return "", &DocIntegrityViolation{
			ObjectID: meta.id,
			Path:     meta.rawPath,
			Code:     DocIntegrityCodeTargetUnreadable,
			Severity: "error",
			Message:  fmt.Sprintf("target document file unreadable at %s: %v", resolvedPath, err),
		}
	}

	if info.IsDir() {
		return "", &DocIntegrityViolation{
			ObjectID: meta.id,
			Path:     meta.rawPath,
			Code:     DocIntegrityCodeTargetUnreadable,
			Severity: "error",
			Message:  fmt.Sprintf("target document path is a directory: %s", resolvedPath),
		}
	}

	return resolvedPath, nil
}

// ValidateDocEntryIntegrity verifies that a doc_entry's referenced file is reachable,
// uncorrupted, matches its cryptographic leash, and satisfies lifecycle publication rules.
func ValidateDocEntryIntegrity(projectRoot string, docObj map[string]any) []DocIntegrityViolation {
	meta := extractDocIntegrityMeta(docObj)
	resolvedPath, targetViolation := resolveAndStatDocTarget(projectRoot, meta)
	if targetViolation != nil {
		return []DocIntegrityViolation{*targetViolation}
	}

	// Target exists, compute cryptographic hash and size
	actualHash, actualSize, err := ComputeFileIntegrity(resolvedPath)
	if err != nil {
		return []DocIntegrityViolation{{
			ObjectID: meta.id,
			Path:     meta.rawPath,
			Code:     DocIntegrityCodeTargetUnreadable,
			Severity: "error",
			Message:  fmt.Sprintf("failed to compute integrity hash for %s: %v", resolvedPath, err),
		}}
	}

	var violations []DocIntegrityViolation

	// Check published/active status requirements
	isPublishedOrActive := strings.EqualFold(meta.status, "published") || strings.EqualFold(meta.status, "active")
	if isPublishedOrActive && meta.expectedHash == "" {
		violations = append(violations, DocIntegrityViolation{
			ObjectID: meta.id,
			Path:     meta.rawPath,
			Code:     DocIntegrityCodeUnsealedPublished,
			Severity: "error",
			Message:  "doc_entry is in published/active status but lacks cryptographic content_hash",
		})
	}

	// Validate hash if expected is provided using constant-time comparison
	if meta.expectedHash != "" {
		expectedNorm := strings.ToLower(strings.TrimSpace(meta.expectedHash))
		actualNorm := strings.ToLower(actualHash)
		if subtle.ConstantTimeCompare([]byte(expectedNorm), []byte(actualNorm)) != 1 {
			violations = append(violations, DocIntegrityViolation{
				ObjectID:     meta.id,
				Path:         meta.rawPath,
				Code:         DocIntegrityCodeHashMismatch,
				Severity:     "error",
				Message:      fmt.Sprintf("cryptographic drift detected: expected SHA-256 %s, got %s (run `%s` to accept the new content)", meta.expectedHash, actualHash, paths.CLIUsage("docman", "verify", "--auto-seal")),
				ExpectedHash: meta.expectedHash,
				ActualHash:   actualHash,
			})
		}
	}

	// Validate size if expected is provided (>0)
	if meta.expectedSize > 0 && meta.expectedSize != actualSize {
		violations = append(violations, DocIntegrityViolation{
			ObjectID:     meta.id,
			Path:         meta.rawPath,
			Code:         DocIntegrityCodeSizeMismatch,
			Severity:     "warning",
			Message:      fmt.Sprintf("document size drift detected: expected %d bytes, got %d bytes", meta.expectedSize, actualSize),
			ExpectedSize: meta.expectedSize,
			ActualSize:   actualSize,
		})
	}

	return violations
}

// isDocPathContainedWithinRoot verifies that candidate stays within projectRoot
// both lexically and after resolving symlinks (when the target exists).
func isDocPathContainedWithinRoot(projectRoot, candidate string) bool {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return false
	}
	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		realRoot = absRoot
	}
	if !isLexicallyWithin(absRoot, absCandidate) && !isLexicallyWithin(realRoot, absCandidate) {
		return false
	}

	realCandidate, err := filepath.EvalSymlinks(absCandidate)
	if err != nil {
		// If the target does not exist yet, lexical containment already passed;
		// caller's Stat check will emit DocIntegrityCodeTargetMissing.
		if fileutil.IsNotExist(err) {
			return true
		}
		return false
	}
	return isLexicallyWithin(realRoot, realCandidate)
}

func isLexicallyWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
