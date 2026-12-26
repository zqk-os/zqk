package guard

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	grantsDirName = "grants"

	// GrantStatusActive indicates a grant is live and eligible for use.
	GrantStatusActive = "active"
	// GrantStatusSpent indicates a one-time grant has been consumed.
	GrantStatusSpent = "spent"
	// GrantStatusRevoked indicates a grant was explicitly revoked.
	GrantStatusRevoked = "revoked"
	// GrantStatusExpired indicates a time-boxed grant has passed its expiry.
	GrantStatusExpired = "expired"
)

// WriteGrant represents a signed, scoped write grant for one or more protected paths.
type WriteGrant struct {
	ID         string            `json:"id"`
	Paths      []string          `json:"paths"`
	BaseHashes map[string]string `json:"base_hashes"`
	AccountID  string            `json:"account_id"`
	SessionID  string            `json:"session_id"`
	OneTime    bool              `json:"one_time"`
	ExpiresAt  string            `json:"expires_at,omitempty"`
	Reason     string            `json:"reason"`
	Requires   []string          `json:"requires,omitempty"`
	Status     string            `json:"status"`
	UseCount   int               `json:"use_count"`
	IssuedBy   string            `json:"issued_by"`
	IssuedAt   string            `json:"issued_at"`
	RevokedBy  string            `json:"revoked_by,omitempty"`
	RevokedAt  string            `json:"revoked_at,omitempty"`
	PublicKey  string            `json:"public_key"`
	Signature  string            `json:"signature"`
}

// grantSignablePayload is the immutable subset of WriteGrant covered by Signature.
type grantSignablePayload struct {
	ID         string            `json:"id"`
	Paths      []string          `json:"paths"`
	BaseHashes map[string]string `json:"base_hashes"`
	AccountID  string            `json:"account_id"`
	SessionID  string            `json:"session_id"`
	OneTime    bool              `json:"one_time"`
	ExpiresAt  string            `json:"expires_at,omitempty"`
	Reason     string            `json:"reason"`
	Requires   []string          `json:"requires,omitempty"`
	IssuedBy   string            `json:"issued_by"`
	IssuedAt   string            `json:"issued_at"`
}

// IssueGrantRequest configures a new protected-path write grant.
type IssueGrantRequest struct {
	Paths     []string
	AccountID string
	SessionID string
	OneTime   bool
	ExpiresIn time.Duration
	Reason    string
	Requires  []string
	KeyPath   string
	Now       time.Time
}

// GrantsDir returns <projectRoot>/.zqk/guard/grants.
func GrantsDir(projectRoot string) string {
	return filepath.Join(GuardDir(projectRoot), grantsDirName)
}

func grantFilePath(projectRoot, grantID string) string {
	return filepath.Join(GrantsDir(projectRoot), grantID+".json")
}

func generateGuardID(prefix string) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return emptyValue, errfmt.Newf("generate %s id", prefix).Wrap(err)
	}
	return fmt.Sprintf("%s-%d-%s", prefix, time.Now().UTC().UnixNano(), hex.EncodeToString(b)), nil
}

func (g *WriteGrant) signableBytes() ([]byte, error) {
	sortedPaths := append([]string(nil), g.Paths...)
	sort.Strings(sortedPaths)
	sortedRequires := append([]string(nil), g.Requires...)
	sort.Strings(sortedRequires)
	payload := grantSignablePayload{
		ID:         g.ID,
		Paths:      sortedPaths,
		BaseHashes: g.BaseHashes,
		AccountID:  g.AccountID,
		SessionID:  g.SessionID,
		OneTime:    g.OneTime,
		ExpiresAt:  g.ExpiresAt,
		Reason:     g.Reason,
		Requires:   sortedRequires,
		IssuedBy:   g.IssuedBy,
		IssuedAt:   g.IssuedAt,
	}
	return json.Marshal(payload)
}

// VerifyGrantSignature verifies the grant's ECDSA signature against one of trustedPubKeys.
func VerifyGrantSignature(g *WriteGrant, trustedPubKeys []string) error {
	if g == nil {
		return errfmt.Errorf("grant is nil")
	}
	if strings.TrimSpace(g.Signature) == emptyValue {
		return errfmt.Errorf("grant %s is unsigned", g.ID)
	}
	payload, err := g.signableBytes()
	if err != nil {
		return errfmt.Newf("marshal signable grant %s", g.ID).Wrap(err)
	}
	for _, pub := range trustedPubKeys {
		if VerifyPayloadSignature(pub, payload, g.Signature) == nil {
			return nil
		}
	}
	return errfmt.Errorf("grant %s signature does not verify against any trusted approver key", g.ID)
}

func validateIssueGrantRequest(projectRoot string, req IssueGrantRequest) (string, string, string, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return emptyValue, emptyValue, emptyValue, errfmt.Errorf("project root is required")
	}
	if len(req.Paths) == 0 {
		return emptyValue, emptyValue, emptyValue, errfmt.Errorf("at least one --paths entry is required")
	}
	accountID := strings.TrimSpace(req.AccountID)
	if accountID == emptyValue {
		return emptyValue, emptyValue, emptyValue, errfmt.Errorf("--to-account is required")
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == emptyValue {
		return emptyValue, emptyValue, emptyValue, errfmt.Errorf("--to-session is required")
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == emptyValue {
		return emptyValue, emptyValue, emptyValue, errfmt.Errorf("--reason is required")
	}
	if !req.OneTime && req.ExpiresIn <= 0 {
		return emptyValue, emptyValue, emptyValue, errfmt.Errorf("specify either --one-time or --expires-in <duration>")
	}
	return accountID, sessionID, reason, nil
}

func hashGrantTargetPaths(projectRoot string, rawPaths []string) ([]string, map[string]string, error) {
	normPaths := make([]string, 0, len(rawPaths))
	seen := make(map[string]struct{}, len(rawPaths))
	baseHashes := make(map[string]string, len(rawPaths))
	for _, raw := range rawPaths {
		norm := NormalizeRelPath(raw)
		if norm == emptyValue {
			return nil, nil, errfmt.Errorf("invalid grant path %q", raw)
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		normPaths = append(normPaths, norm)

		absPath := filepath.Join(projectRoot, filepath.FromSlash(norm))
		h, hashErr := FileSHA256(absPath)
		if hashErr != nil {
			return nil, nil, errfmt.Newf("compute base hash for %s", norm).Wrap(hashErr)
		}
		baseHashes[norm] = h
	}
	sort.Strings(normPaths)
	return normPaths, baseHashes, nil
}

func normalizeGrantRequires(raw []string) []string {
	requires := make([]string, 0, len(raw))
	reqSeen := make(map[string]struct{}, len(raw))
	for _, r := range raw {
		trimmed := strings.TrimSpace(r)
		if trimmed == emptyValue {
			continue
		}
		if _, ok := reqSeen[trimmed]; !ok {
			reqSeen[trimmed] = struct{}{}
			requires = append(requires, trimmed)
		}
	}
	sort.Strings(requires)
	return requires
}

// IssueGrant authenticates the approver's external key, hashes each target path,
// signs the grant, persists it atomically, and journals the issuance.
func IssueGrant(ctx context.Context, store storage.ObjectStorageProvider, projectRoot string, req IssueGrantRequest) (*WriteGrant, error) {
	accountID, sessionID, reason, err := validateIssueGrantRequest(projectRoot, req)
	if err != nil {
		return nil, err
	}

	approver, err := AuthenticateApprover(ctx, store, projectRoot, req.KeyPath)
	if err != nil {
		return nil, err
	}

	now := guardTimeOrNow(req.Now)
	normPaths, baseHashes, err := hashGrantTargetPaths(projectRoot, req.Paths)
	if err != nil {
		return nil, err
	}
	requires := normalizeGrantRequires(req.Requires)

	grantID, err := generateGuardID("GRT")
	if err != nil {
		return nil, err
	}

	expiresAt := emptyValue
	if req.ExpiresIn > 0 {
		expiresAt = now.Add(req.ExpiresIn).UTC().Format(time.RFC3339)
	}

	grant := &WriteGrant{
		ID:         grantID,
		Paths:      normPaths,
		BaseHashes: baseHashes,
		AccountID:  accountID,
		SessionID:  sessionID,
		OneTime:    req.OneTime,
		ExpiresAt:  expiresAt,
		Reason:     reason,
		Requires:   requires,
		Status:     GrantStatusActive,
		UseCount:   0,
		IssuedBy:   approver.AccountID,
		IssuedAt:   now.UTC().Format(time.RFC3339),
		PublicKey:  approver.PublicKey,
	}

	signable, err := grant.signableBytes()
	if err != nil {
		return nil, errfmt.Newf("serialize grant for signing").Wrap(err)
	}
	sig, err := SignPayload(approver.PrivateKey, signable)
	if err != nil {
		return nil, errfmt.Newf("sign grant").Wrap(err)
	}
	grant.Signature = sig

	if err := saveGrant(projectRoot, grant); err != nil {
		return nil, err
	}

	if _, jErr := AppendJournalEntry(projectRoot, "grant_issue", approver.AccountID, map[string]any{
		"grant_id":   grant.ID,
		"paths":      grant.Paths,
		"account_id": grant.AccountID,
		"session_id": grant.SessionID,
		"one_time":   grant.OneTime,
		"expires_at": grant.ExpiresAt,
		"requires":   grant.Requires,
		"reason":     grant.Reason,
	}); jErr != nil {
		return nil, errfmt.Newf("journal grant issue").Wrap(jErr)
	}

	return grant, nil
}

func saveGrant(projectRoot string, g *WriteGrant) error {
	dir := GrantsDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create grants dir").Wrap(err)
	}
	data, err := json.MarshalIndent(g, emptyValue, "  ")
	if err != nil {
		return errfmt.Newf("marshal grant %s", g.ID).Wrap(err)
	}
	return fileutil.WriteFileAtomic(grantFilePath(projectRoot, g.ID), data, paths.FilePerm600)
}

// ListGrants returns all grants in the project's grant store, failing closed if the store
// directory or any grant file is unreadable or malformed.
func ListGrants(projectRoot string) ([]*WriteGrant, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil, errfmt.Errorf("grant store: project root is required")
	}
	dir := GrantsDir(projectRoot)
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("grant store: read dir %s", dir).Wrap(err)
	}

	grants := make([]*WriteGrant, 0, len(entries))
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, de.Name())
		data, readErr := fileutil.ReadFile(p)
		if readErr != nil {
			return nil, errfmt.Newf("grant store: read %s", p).Wrap(readErr)
		}
		var g WriteGrant
		if unmarshalErr := json.Unmarshal(data, &g); unmarshalErr != nil {
			return nil, errfmt.Newf("grant store: corrupt grant file %s", p).Wrap(unmarshalErr)
		}
		grants = append(grants, &g)
	}

	sort.SliceStable(grants, func(i, j int) bool {
		return grants[i].IssuedAt > grants[j].IssuedAt
	})
	return grants, nil
}

// RevokeGrant revokes an existing write grant by ID and records the revocation in the guard journal.
func RevokeGrant(projectRoot, grantID, actor, reason string) (*WriteGrant, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil, errfmt.Errorf("project root is required")
	}
	id := strings.TrimSpace(grantID)
	if id == emptyValue {
		return nil, errfmt.Errorf("grant ID is required")
	}
	p := grantFilePath(projectRoot, id)
	data, err := fileutil.ReadFile(p)
	if err != nil {
		return nil, errfmt.Newf("grant %s not found", id).Wrap(err)
	}
	var g WriteGrant
	if err := json.Unmarshal(data, &g); err != nil {
		return nil, errfmt.Newf("parse grant %s", id).Wrap(err)
	}
	g.Status = GrantStatusRevoked
	g.RevokedBy = strings.TrimSpace(actor)
	g.RevokedAt = zqktime.NowRFC3339UTC()
	if err := saveGrant(projectRoot, &g); err != nil {
		return nil, err
	}
	if _, jErr := AppendJournalEntry(projectRoot, "grant_revoke", actor, map[string]any{
		"grant_id": g.ID,
		"reason":   strings.TrimSpace(reason),
	}); jErr != nil {
		return nil, errfmt.Newf("journal grant revoke").Wrap(jErr)
	}
	return &g, nil
}

// FormatProtectedWriteDenial formats a clear fail-closed denial message naming the path,
// account, session, denial reason, and exact command to request a grant.
func FormatProtectedWriteDenial(relPath, accountID, sessionID, reason string) string {
	acct := strings.TrimSpace(accountID)
	if acct == emptyValue {
		acct = "<unknown-account>"
	}
	sess := strings.TrimSpace(sessionID)
	if sess == emptyValue {
		sess = "<unknown-session>"
	}
	return fmt.Sprintf(
		"Protected-path write denied: path=%s account=%s session=%s (%s). Request a signed grant with: zqk grant issue --paths %s --to-account %s --to-session %s --one-time --reason \"<reason>\"",
		relPath, acct, sess, reason, relPath, acct, sess,
	)
}

// AuthorizeProtectedWrite checks whether accountID in sessionID holds a live, cryptographically
// valid write grant for relPath whose base hash matches the file's current SHA-256 on disk.
// On success it increments use_count, marks a one-time grant spent, and journals the use.
// Fails closed if the grant store or trusted keys cannot be read.
func AuthorizeProtectedWrite(projectRoot, relPath, accountID, sessionID string, now time.Time) (*WriteGrant, error) {
	normPath := NormalizeRelPath(relPath)
	if now.IsZero() {
		now = time.Now().UTC()
	}

	grants, err := ListGrants(projectRoot)
	if err != nil {
		return nil, errfmt.Errorf("%s", FormatProtectedWriteDenial(normPath, accountID, sessionID, fmt.Sprintf("grant store unreadable (fail-closed): %v", err)))
	}
	if len(grants) == 0 {
		return nil, errfmt.Errorf("%s", FormatProtectedWriteDenial(normPath, accountID, sessionID, "no live grant found"))
	}

	trustedKeys, keyErr := loadLocalTrustedPublicKeys(projectRoot)
	if keyErr != nil {
		return nil, errfmt.Errorf("%s", FormatProtectedWriteDenial(normPath, accountID, sessionID, fmt.Sprintf("trusted approver keys unavailable (fail-closed): %v", keyErr)))
	}

	absPath := filepath.Join(projectRoot, filepath.FromSlash(normPath))
	currentHash, hashErr := FileSHA256(absPath)
	if hashErr != nil {
		return nil, errfmt.Errorf("%s", FormatProtectedWriteDenial(normPath, accountID, sessionID, fmt.Sprintf("unable to hash target file: %v", hashErr)))
	}

	bestReason := "no live grant found"
	for _, g := range grants {
		if !grantCoversPath(g, normPath) {
			continue
		}
		if sigErr := VerifyGrantSignature(g, trustedKeys); sigErr != nil {
			bestReason = fmt.Sprintf("grant %s failed signature verification", g.ID)
			continue
		}
		if g.Status == GrantStatusRevoked {
			bestReason = fmt.Sprintf("grant %s was revoked", g.ID)
			continue
		}
		if g.Status == GrantStatusSpent {
			bestReason = fmt.Sprintf("one-time grant %s is already spent", g.ID)
			continue
		}
		if g.Status != GrantStatusActive {
			bestReason = fmt.Sprintf("grant %s has status %s", g.ID, g.Status)
			continue
		}
		if g.ExpiresAt != emptyValue {
			exp, parseErr := time.Parse(time.RFC3339, g.ExpiresAt)
			if parseErr != nil || now.After(exp) {
				bestReason = fmt.Sprintf("grant %s expired at %s", g.ID, g.ExpiresAt)
				continue
			}
		}
		if strings.TrimSpace(g.AccountID) != strings.TrimSpace(accountID) {
			bestReason = fmt.Sprintf("grant %s is bound to account %s, not %s", g.ID, g.AccountID, accountID)
			continue
		}
		if strings.TrimSpace(g.SessionID) != strings.TrimSpace(sessionID) {
			bestReason = fmt.Sprintf("grant %s is bound to session %s, not %s", g.ID, g.SessionID, sessionID)
			continue
		}
		expectedHash := g.BaseHashes[normPath]
		if expectedHash != currentHash {
			bestReason = fmt.Sprintf("grant %s base hash mismatch for %s (expected %s, current %s)", g.ID, normPath, shortHex(expectedHash), shortHex(currentHash))
			continue
		}

		// All checks passed: consume / record use and journal it.
		g.UseCount++
		if g.OneTime {
			g.Status = GrantStatusSpent
		}
		if saveErr := saveGrant(projectRoot, g); saveErr != nil {
			return nil, errfmt.Errorf("%s", FormatProtectedWriteDenial(normPath, accountID, sessionID, fmt.Sprintf("failed to persist grant use: %v", saveErr)))
		}
		if _, jErr := AppendJournalEntry(projectRoot, "grant_use", accountID, map[string]any{
			"grant_id":   g.ID,
			"path":       normPath,
			"account_id": accountID,
			"session_id": sessionID,
			"base_hash":  currentHash,
			"use_count":  g.UseCount,
			"spent":      g.Status == GrantStatusSpent,
		}); jErr != nil {
			return nil, errfmt.Errorf("%s", FormatProtectedWriteDenial(normPath, accountID, sessionID, fmt.Sprintf("failed to journal grant use: %v", jErr)))
		}
		return g, nil
	}

	return nil, errfmt.Errorf("%s", FormatProtectedWriteDenial(normPath, accountID, sessionID, bestReason))
}

func grantCoversPath(g *WriteGrant, normPath string) bool {
	if g == nil {
		return false
	}
	for _, p := range g.Paths {
		if strings.EqualFold(NormalizeRelPath(p), normPath) {
			return true
		}
	}
	return false
}

// FindRequiredTestsForPaths returns the deduplicated sorted list of test_case IDs declared
// via --requires on grants covering any of relPaths (for the given account/session if non-empty).
func FindRequiredTestsForPaths(projectRoot string, relPaths []string, accountID, sessionID string) ([]string, error) {
	grants, err := ListGrants(projectRoot)
	if err != nil {
		return nil, err
	}
	reqSet := make(map[string]struct{})
	for _, rp := range relPaths {
		norm := NormalizeRelPath(rp)
		for _, g := range grants {
			if g.Status == GrantStatusRevoked {
				continue
			}
			if !grantCoversPath(g, norm) {
				continue
			}
			if accountID != emptyValue && g.AccountID != accountID {
				continue
			}
			if sessionID != emptyValue && g.SessionID != sessionID {
				continue
			}
			for _, tcID := range g.Requires {
				if strings.TrimSpace(tcID) != emptyValue {
					reqSet[strings.TrimSpace(tcID)] = struct{}{}
				}
			}
		}
	}
	out := make([]string, 0, len(reqSet))
	for id := range reqSet {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

func guardTimeOrNow(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now
}
