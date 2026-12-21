package skill

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// VerificationResult contains the result of checking a skill file's seal.
type VerificationResult struct {
	Valid          bool
	Error          string
	Version        string
	Date           time.Time
	Issuer         string
	CompanionsHash string
}

// VerifySeal takes the raw content of a skill file (e.g., SKILL.md)
// and verifies its cryptographic seal. It checks if the hash matches the
// file body and parses the version and date.
func VerifySeal(content string) VerificationResult {
	parts := strings.SplitN(content, "---", 3)
	if len(parts) < 3 {
		return VerificationResult{Valid: false, Error: "invalid skill file format: missing frontmatter"}
	}
	// Reject any unhashed content prepended before the opening "---" delimiter
	// (allowing only an optional UTF-8 BOM or leading whitespace).
	prefix := strings.TrimPrefix(parts[0], "\xef\xbb\xbf")
	if strings.TrimSpace(prefix) != "" {
		return VerificationResult{Valid: false, Error: "invalid skill file format: unexpected content before frontmatter"}
	}

	frontmatter := parts[1]
	body := parts[2]

	var hashStr, companionsHashStr, versionStr, issuerStr, dateStr string
	lines := strings.Split(frontmatter, "\n")
	for _, line := range lines {
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		trimmedVal := strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "seal_hash":
			hashStr = trimmedVal
		case "seal_companions_hash":
			companionsHashStr = trimmedVal
		case "seal_version":
			versionStr = trimmedVal
		case "seal_issuer":
			issuerStr = trimmedVal
		case "seal_date":
			dateStr = trimmedVal
		}
	}

	if hashStr == "" {
		return VerificationResult{Valid: false, Error: "seal_hash not found in frontmatter"}
	}

	// Strip possible quotes
	hashStr = strings.Trim(hashStr, `"'`)
	companionsHashStr = strings.ToLower(strings.Trim(companionsHashStr, `"'`))
	versionStr = strings.Trim(versionStr, `"'`)
	issuerStr = strings.Trim(issuerStr, `"'`)
	dateStr = strings.Trim(dateStr, `"'`)

	if versionStr == "" {
		return VerificationResult{Valid: false, Error: "seal_version not found in frontmatter"}
	}
	if issuerStr == "" {
		return VerificationResult{Valid: false, Error: "seal_issuer not found in frontmatter"}
	}
	if dateStr == "" {
		return VerificationResult{Valid: false, Error: "seal_date not found in frontmatter"}
	}

	parsedDate, err := time.Parse(time.RFC3339, dateStr)
	if err != nil {
		return VerificationResult{Valid: false, Error: fmt.Sprintf("seal_date invalid RFC3339: %v", err)}
	}

	// Compute actual hash of the body (and companion manifest hash if declared)
	actualHashStr := ComputePackHash(body, companionsHashStr)

	normalizedExpected := strings.ToLower(hashStr)
	if len(normalizedExpected) != len(actualHashStr) || subtle.ConstantTimeCompare([]byte(normalizedExpected), []byte(actualHashStr)) != 1 {
		return VerificationResult{
			Valid: false,
			Error: fmt.Sprintf("seal hash mismatch: expected %s, got %s", hashStr, actualHashStr),
		}
	}

	return VerificationResult{
		Valid:          true,
		Version:        versionStr,
		Issuer:         issuerStr,
		Date:           parsedDate,
		CompanionsHash: companionsHashStr,
	}
}

// ComputeBodyHash computes the canonical SHA-256 hex digest of a skill body
// (everything after the second "---" frontmatter delimiter).
func ComputeBodyHash(body string) string {
	actualHash := sha256.Sum256([]byte(body))
	return hex.EncodeToString(actualHash[:])
}

// ExtractFrontmatterField returns the unquoted value of a top-level YAML frontmatter
// key (such as "seal_hash", "seal_version", or "seal_issuer"), or "" if absent.
func ExtractFrontmatterField(content, key string) string {
	parts := strings.SplitN(content, "---", 3)
	if len(parts) < 3 {
		return ""
	}
	prefix := key + ":"
	for _, line := range strings.Split(parts[1], "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			return strings.Trim(val, `"'`)
		}
	}
	return ""
}

// ExtractBody returns the raw skill body (everything after the second "---" delimiter)
// and whether YAML frontmatter was present.
func ExtractBody(content string) (string, bool) {
	parts := strings.SplitN(content, "---", 3)
	if len(parts) < 3 {
		return content, false
	}
	return parts[2], true
}

// GenerateSealData returns the key-value strings to be injected into frontmatter.
func GenerateSealData(body string, version string, issuer string, date time.Time) string {
	actualHashStr := ComputeBodyHash(body)

	return fmt.Sprintf("seal_hash: %s\nseal_version: %s\nseal_issuer: %s\nseal_date: %s",
		actualHashStr, version, issuer, date.Format(time.RFC3339))
}

// SealContent strips any existing seal_* headers from the skill's YAML frontmatter
// (or creates frontmatter if absent), injects freshly computed seal headers for the
// exact body bytes, and returns the sealed file content and its SHA-256 hex hash.
func SealContent(content, version, issuer string, date time.Time) (sealed string, hash string) {
	bodyContent, frontmatterLines := splitSealFrontmatter(content)

	if version == "" {
		version = "1.0.0"
	}
	if issuer == "" {
		issuer = "system:cli"
	}

	hash = ComputeBodyHash(bodyContent)
	sealHeader := GenerateSealData(bodyContent, version, issuer, date)
	if len(frontmatterLines) > 0 {
		sealHeader = strings.Join(frontmatterLines, "\n") + "\n" + sealHeader
	}
	sealed = "---\n" + sealHeader + "\n---" + bodyContent
	return sealed, hash
}

// splitSealFrontmatter separates skill content into its body and the frontmatter lines
// that are not seal headers.
func splitSealFrontmatter(content string) (bodyContent string, frontmatterLines []string) {
	parts := strings.SplitN(content, "---", 3)
	if len(parts) >= 3 {
		bodyContent = parts[2]
		for _, line := range strings.Split(parts[1], "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "seal_") {
				continue
			}
			if trimmed != "" {
				frontmatterLines = append(frontmatterLines, line)
			}
		}
	} else {
		bodyContent = content
		if !strings.HasPrefix(bodyContent, "\n") {
			bodyContent = "\n" + bodyContent
		}
	}
	return bodyContent, frontmatterLines
}
