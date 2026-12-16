// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/safepath"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	skillPackHashPrefix    = "zqk-skill-pack-v1\nbody:"
	skillPackCompanionsTag = "\ncompanions:"
	defaultSealVersion     = "1.0.0"
	defaultSealIssuer      = "system:cli"
)

// ComputePackHash computes the canonical SHA-256 hex seal_hash for a skill pack.
// When companionsHash is empty (legacy single-file skill), it returns ComputeBodyHash(body)
// to maintain 100% backward compatibility with existing single-file seals.
// When companionsHash is non-empty, it binds the body hash and companion manifest hash together.
func ComputePackHash(body, companionsHash string) string {
	bodyHash := ComputeBodyHash(body)
	normalized := strings.ToLower(strings.TrimSpace(companionsHash))
	if normalized == "" {
		return bodyHash
	}
	payload := skillPackHashPrefix + bodyHash + skillPackCompanionsTag + normalized + "\n"
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// ComputeCompanionsManifestHash computes a deterministic SHA-256 hex digest over sorted
// companion relative paths and their individual SHA-256 content digests.
// Returns ("", nil) when companions is empty. Fails closed on any invalid or traversal path.
func ComputeCompanionsManifestHash(companions map[string][]byte) (string, error) {
	if len(companions) == 0 {
		return "", nil
	}

	paths := make([]string, 0, len(companions))
	canonical := make(map[string][]byte, len(companions))
	for rawPath, data := range companions {
		cleanPath, err := objects.ValidateCompanionFilePath(rawPath)
		if err != nil {
			return "", err
		}
		if _, dup := canonical[cleanPath]; dup {
			return "", fmt.Errorf("duplicate companion file path %q", cleanPath)
		}
		canonical[cleanPath] = data
		paths = append(paths, cleanPath)
	}
	sort.Strings(paths)

	h := sha256.New()
	for _, relPath := range paths {
		fileSum := sha256.Sum256(canonical[relPath])
		entry := relPath + "\x00" + hex.EncodeToString(fileSum[:]) + "\n"
		if _, werr := h.Write([]byte(entry)); werr != nil {
			return "", fmt.Errorf("hash companion entry %q: %w", relPath, werr)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CompanionBytesFromStrings converts a validated string-valued companion_files map
// into a byte-slice map suitable for multi-file sealing and verification.
func CompanionBytesFromStrings(companions map[string]string) map[string][]byte {
	if len(companions) == 0 {
		return nil
	}
	out := make(map[string][]byte, len(companions))
	for k, v := range companions {
		out[k] = []byte(v)
	}
	return out
}

// GenerateSealDataWithCompanions returns the frontmatter seal_* lines and computed seal_hash
// covering both body and companion files. When companions is empty, output is identical to
// GenerateSealData for backward compatibility with single-file skills.
func GenerateSealDataWithCompanions(
	body string,
	companions map[string][]byte,
	version, issuer string,
	date time.Time,
) (sealData string, sealHash string, err error) {
	companionsHash, err := ComputeCompanionsManifestHash(companions)
	if err != nil {
		return "", "", err
	}
	if companionsHash == "" {
		return GenerateSealData(body, version, issuer, date), ComputeBodyHash(body), nil
	}

	packHash := ComputePackHash(body, companionsHash)
	sealData = fmt.Sprintf(
		"seal_hash: %s\nseal_companions_hash: %s\nseal_version: %s\nseal_issuer: %s\nseal_date: %s",
		packHash,
		companionsHash,
		version,
		issuer,
		date.Format(time.RFC3339),
	)
	return sealData, packHash, nil
}

// SealContentWithCompanions strips any existing seal_* frontmatter headers, injects fresh
// seal headers covering both the SKILL.md body and companion files, and returns the sealed
// markdown content and computed seal_hash.
func SealContentWithCompanions(
	content string,
	companions map[string][]byte,
	version, issuer string,
	date time.Time,
) (sealed string, hash string, err error) {
	parts := strings.SplitN(content, "---", 3)
	var bodyContent string
	var frontmatterLines []string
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

	if version == "" {
		version = defaultSealVersion
	}
	if issuer == "" {
		issuer = defaultSealIssuer
	}

	sealHeader, hash, err := GenerateSealDataWithCompanions(bodyContent, companions, version, issuer, date)
	if err != nil {
		return "", "", err
	}
	if len(frontmatterLines) > 0 {
		sealHeader = strings.Join(frontmatterLines, "\n") + "\n" + sealHeader
	}
	sealed = "---\n" + sealHeader + "\n---" + bodyContent
	return sealed, hash, nil
}

// VerifySealWithCompanions verifies both the SKILL.md frontmatter seal and the exact set of
// companion files. It fails closed on modified, missing, unexpected/unsealed, or invalid-path
// companion files.
func VerifySealWithCompanions(content string, companions map[string][]byte) VerificationResult {
	res := VerifySeal(content)
	if !res.Valid {
		return res
	}

	actualCompanionsHash, err := ComputeCompanionsManifestHash(companions)
	if err != nil {
		return VerificationResult{
			Valid: false,
			Error: fmt.Sprintf("invalid companion files: %v", err),
		}
	}

	declared := strings.ToLower(strings.TrimSpace(res.CompanionsHash))
	if declared == "" && actualCompanionsHash != "" {
		return VerificationResult{
			Valid: false,
			Error: fmt.Sprintf("unexpected unsealed companion file(s) found (%d file(s) not covered by seal)", len(companions)),
		}
	}
	if declared != "" && actualCompanionsHash == "" {
		return VerificationResult{
			Valid: false,
			Error: "missing companion files: seal_companions_hash declared in frontmatter but no companion files found",
		}
	}
	if declared != "" && (len(declared) != len(actualCompanionsHash) ||
		subtle.ConstantTimeCompare([]byte(declared), []byte(actualCompanionsHash)) != 1) {
		return VerificationResult{
			Valid: false,
			Error: fmt.Sprintf("companion manifest hash mismatch: expected %s, got %s", declared, actualCompanionsHash),
		}
	}
	return res
}

// ReadCompanionFiles recursively reads all companion files under skillDir (excluding root SKILL.md).
// Symlinked skillDir roots are resolved first (supporting vendor symlinks like .agent/skills/<name>),
// while any symlink inside skillDir is rejected fail-closed.
func ReadCompanionFiles(skillDir string) (map[string][]byte, error) {
	resolvedRoot, err := filepath.EvalSymlinks(skillDir)
	if err != nil {
		return nil, fmt.Errorf("resolve skill dir %s: %w", skillDir, err)
	}
	info, err := fileutil.Stat(resolvedRoot)
	if err != nil {
		return nil, fmt.Errorf("stat skill dir %s: %w", resolvedRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("skill path %s is not a directory", resolvedRoot)
	}

	companions := make(map[string][]byte)
	if err := collectCompanionFilesRecursive(resolvedRoot, "", companions); err != nil {
		return nil, err
	}
	if len(companions) == 0 {
		return nil, nil
	}
	return companions, nil
}

func collectCompanionFilesRecursive(rootDir, relDir string, out map[string][]byte) error {
	currDir := rootDir
	if relDir != "" {
		var err error
		currDir, err = safepath.JoinUnderRoot(rootDir, filepath.FromSlash(relDir))
		if err != nil {
			return fmt.Errorf("companion subdir %q escapes skill root: %w", relDir, err)
		}
	}

	entries, err := fileutil.ReadDir(currDir)
	if err != nil {
		return fmt.Errorf("read skill dir %s: %w", currDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		relSlash := name
		if relDir != "" {
			relSlash = relDir + "/" + name
		}

		entryPath, err := safepath.JoinUnderRoot(rootDir, filepath.FromSlash(relSlash))
		if err != nil {
			return fmt.Errorf("companion path %q escapes skill root: %w", relSlash, err)
		}
		linfo, err := fileutil.Lstat(entryPath)
		if err != nil {
			return fmt.Errorf("lstat companion entry %q: %w", relSlash, err)
		}
		if linfo.Mode()&fileutil.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed inside skill pack: %s", relSlash)
		}
		if linfo.IsDir() {
			if err := collectCompanionFilesRecursive(rootDir, relSlash, out); err != nil {
				return err
			}
			continue
		}
		if relDir == "" && strings.EqualFold(name, skillMarkdownFilename) {
			continue
		}

		cleanPath, err := objects.ValidateCompanionFilePath(relSlash)
		if err != nil {
			return err
		}
		data, err := fileutil.ReadFile(entryPath)
		if err != nil {
			return fmt.Errorf("read companion file %q: %w", cleanPath, err)
		}
		out[cleanPath] = data
	}
	return nil
}

// SealSkillDir reads SKILL.md and all companion files under skillDir, computes a fresh
// deterministic seal covering the entire skill pack, verifies the generated seal, and returns
// the sealed SKILL.md content, seal hash, and companion file count.
func SealSkillDir(skillDir, version, issuer string, date time.Time) (sealed string, hash string, companionCount int, err error) {
	resolvedRoot, err := filepath.EvalSymlinks(skillDir)
	if err != nil {
		return "", "", 0, fmt.Errorf("resolve skill dir %s: %w", skillDir, err)
	}
	skillPath, err := safepath.JoinUnderRoot(resolvedRoot, skillMarkdownFilename)
	if err != nil {
		return "", "", 0, fmt.Errorf("resolve %s: %w", skillMarkdownFilename, err)
	}
	raw, err := fileutil.ReadFile(skillPath)
	if err != nil {
		return "", "", 0, fmt.Errorf("read %s: %w", skillPath, err)
	}
	companions, err := ReadCompanionFiles(resolvedRoot)
	if err != nil {
		return "", "", 0, err
	}
	sealed, hash, err = SealContentWithCompanions(string(raw), companions, version, issuer, date)
	if err != nil {
		return "", "", 0, err
	}
	if res := VerifySealWithCompanions(sealed, companions); !res.Valid {
		return "", "", 0, fmt.Errorf("internal error: generated skill pack seal failed verification: %s", res.Error)
	}
	return sealed, hash, len(companions), nil
}

// VerifySkillDir verifies a skill pack directory's SKILL.md seal together with all companion
// files present on disk under skillDir.
func VerifySkillDir(skillDir string) VerificationResult {
	resolvedRoot, err := filepath.EvalSymlinks(skillDir)
	if err != nil {
		return VerificationResult{Valid: false, Error: fmt.Sprintf("resolve skill dir: %v", err)}
	}
	skillPath, err := safepath.JoinUnderRoot(resolvedRoot, skillMarkdownFilename)
	if err != nil {
		return VerificationResult{Valid: false, Error: fmt.Sprintf("invalid skill path: %v", err)}
	}
	raw, err := fileutil.ReadFile(skillPath)
	if err != nil {
		return VerificationResult{Valid: false, Error: err.Error()}
	}
	companions, err := ReadCompanionFiles(resolvedRoot)
	if err != nil {
		return VerificationResult{Valid: false, Error: err.Error()}
	}
	return VerifySealWithCompanions(string(raw), companions)
}
