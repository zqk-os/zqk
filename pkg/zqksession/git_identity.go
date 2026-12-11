package zqksession

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	// GitCarrierTrailers embeds identity as git commit message trailers (default).
	GitCarrierTrailers = "trailers"
	// GitCarrierNotes stores identity JSON as a git note under refs/notes/zqk-identity.
	GitCarrierNotes = "notes"
	// GitCarrierKernel stores identity JSON under .zqk/state/commit_identities/<sha>.json.
	GitCarrierKernel = "kernel"

	// GitNotesRef is the git notes reference for agent commit identity records.
	GitNotesRef = "refs/notes/zqk-identity"

	commitIdentitiesDirName = "commit_identities"
)

// AgentGitIdentityConfig represents project-level designated agent git identity settings.
type AgentGitIdentityConfig struct {
	AuthorName       string   `yaml:"git_author_name" json:"git_author_name,omitempty"`
	AuthorEmail      string   `yaml:"git_author_email" json:"git_author_email,omitempty"`
	AllowedGitEmails []string `yaml:"allowed_git_emails" json:"allowed_git_emails,omitempty"`
	Carrier          string   `yaml:"git_carrier" json:"git_carrier,omitempty"`
}

// WhoamiRecord is the JSON-consumable identity record emitted by `zqk auth whoami -f json`.
type WhoamiRecord struct {
	pkgctx.IdentityRecord
	GitAuthorName    string   `json:"git_author_name,omitempty"`
	GitAuthorEmail   string   `json:"git_author_email,omitempty"`
	AllowedGitEmails []string `json:"allowed_git_emails,omitempty"`
	GitCarrier       string   `json:"git_carrier,omitempty"`
}

// CommitIdentityRecord is persisted under .zqk/state/commit_identities/<sha>.json for the kernel carrier.
type CommitIdentityRecord struct {
	Commit   string                `json:"commit"`
	Carrier  string                `json:"carrier"`
	Identity pkgctx.IdentityRecord `json:"identity"`
}

// LoadAgentGitIdentityConfig loads agent_identity settings from project.yaml with env overrides.
func LoadAgentGitIdentityConfig(projectRoot string) AgentGitIdentityConfig {
	cfg := AgentGitIdentityConfig{
		Carrier: GitCarrierTrailers,
	}
	if projectRoot != EmptyValue {
		candidates := append([]string{}, paths.ProjectYAMLConfigPaths(projectRoot)...)
		candidates = append(candidates, filepath.Join(projectRoot, paths.ProjectDataDir, "project.yaml"))
		for _, p := range candidates {
			data, err := fileutil.ReadFile(p)
			if err != nil {
				continue
			}
			var raw struct {
				AgentIdentity AgentGitIdentityConfig `yaml:"agent_identity"`
			}
			if err := yaml.Unmarshal(data, &raw); err != nil {
				continue
			}
			if strings.TrimSpace(raw.AgentIdentity.AuthorName) != EmptyValue {
				cfg.AuthorName = strings.TrimSpace(raw.AgentIdentity.AuthorName)
			}
			if strings.TrimSpace(raw.AgentIdentity.AuthorEmail) != EmptyValue {
				cfg.AuthorEmail = strings.TrimSpace(raw.AgentIdentity.AuthorEmail)
			}
			if len(raw.AgentIdentity.AllowedGitEmails) > 0 {
				for _, e := range raw.AgentIdentity.AllowedGitEmails {
					e = strings.TrimSpace(e)
					if e != EmptyValue && !slices.Contains(cfg.AllowedGitEmails, e) {
						cfg.AllowedGitEmails = append(cfg.AllowedGitEmails, e)
					}
				}
			}
			if c := normalizeGitCarrier(raw.AgentIdentity.Carrier); c != EmptyValue {
				cfg.Carrier = c
			}
		}
	}
	if envName := strings.TrimSpace(zqkenv.AgentGitName().Get()); envName != EmptyValue {
		cfg.AuthorName = envName
	}
	if envEmail := strings.TrimSpace(zqkenv.AgentGitEmail().Get()); envEmail != EmptyValue {
		cfg.AuthorEmail = envEmail
	}
	if envCarrier := normalizeGitCarrier(zqkenv.AgentGitCarrier().Get()); envCarrier != EmptyValue {
		cfg.Carrier = envCarrier
	}
	if cfg.AuthorEmail != EmptyValue && !slices.Contains(cfg.AllowedGitEmails, cfg.AuthorEmail) {
		cfg.AllowedGitEmails = append(cfg.AllowedGitEmails, cfg.AuthorEmail)
	}
	return cfg
}

func normalizeGitCarrier(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case GitCarrierTrailers:
		return GitCarrierTrailers
	case GitCarrierNotes:
		return GitCarrierNotes
	case GitCarrierKernel:
		return GitCarrierKernel
	default:
		return EmptyValue
	}
}

// ResolveWhoamiRecord builds the full WhoamiRecord including designated agent git identity
// (combining project settings, env overrides, and per-account email from kernel storage).
func ResolveWhoamiRecord(
	ctx context.Context,
	projectRoot string,
	sessionID string,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
) WhoamiRecord {
	idRec := HydrateIdentityFromSession(ctx, sessionID, secCtx, sp)
	gitCfg := LoadAgentGitIdentityConfig(projectRoot)

	// Per-account email fallback from stored account object.
	if sp != nil && idRec.AccountID != EmptyValue {
		if accObj, err := sp.Read(ctx, sessionStorageSecCtx(ctx), idRec.AccountID); err == nil && accObj != nil {
			if accEmail := strings.TrimSpace(objects.GetString(accObj, "email")); accEmail != EmptyValue {
				if gitCfg.AuthorEmail == EmptyValue {
					gitCfg.AuthorEmail = accEmail
				}
				if !slices.Contains(gitCfg.AllowedGitEmails, accEmail) {
					gitCfg.AllowedGitEmails = append(gitCfg.AllowedGitEmails, accEmail)
				}
			}
			if gitCfg.AuthorName == EmptyValue {
				if accName := strings.TrimSpace(objects.GetString(accObj, objects.FieldKeyTitle)); accName != EmptyValue {
					gitCfg.AuthorName = accName
				}
			}
		}
	}

	if gitCfg.AuthorName == EmptyValue && idRec.IsAgentSession {
		if idRec.AgentID != EmptyValue {
			gitCfg.AuthorName = "ZQK Agent (" + idRec.AgentID + ")"
		} else {
			gitCfg.AuthorName = "ZQK Agent"
		}
	}
	if gitCfg.AuthorEmail == EmptyValue && idRec.IsAgentSession {
		gitCfg.AuthorEmail = "agent@zqk.local"
		if !slices.Contains(gitCfg.AllowedGitEmails, gitCfg.AuthorEmail) {
			gitCfg.AllowedGitEmails = append(gitCfg.AllowedGitEmails, gitCfg.AuthorEmail)
		}
	}

	return WhoamiRecord{
		IdentityRecord:   idRec,
		GitAuthorName:    gitCfg.AuthorName,
		GitAuthorEmail:   gitCfg.AuthorEmail,
		AllowedGitEmails: gitCfg.AllowedGitEmails,
		GitCarrier:       gitCfg.Carrier,
	}
}

// FormatIdentityTrailers renders git commit trailers for the active identity record.
func FormatIdentityTrailers(rec pkgctx.IdentityRecord) string {
	var b strings.Builder
	if rec.AccountID != EmptyValue {
		fmt.Fprintf(&b, "ZQK-Account: %s\n", rec.AccountID)
	}
	if len(rec.Roles) > 0 {
		fmt.Fprintf(&b, "ZQK-Roles: %s\n", strings.Join(rec.Roles, ","))
	}
	if rec.PersonaID != EmptyValue {
		fmt.Fprintf(&b, "ZQK-Persona: %s\n", rec.PersonaID)
	}
	if rec.AgentID != EmptyValue {
		fmt.Fprintf(&b, "ZQK-Agent: %s\n", rec.AgentID)
	}
	if rec.SessionID != EmptyValue {
		fmt.Fprintf(&b, "ZQK-Session: %s\n", rec.SessionID)
	}
	if rec.HostSessionID != EmptyValue {
		fmt.Fprintf(&b, "ZQK-Host-Session: %s\n", rec.HostSessionID)
	}
	if rec.ParentSessionID != EmptyValue {
		fmt.Fprintf(&b, "ZQK-Parent-Session: %s\n", rec.ParentSessionID)
	}
	return b.String()
}

// ParseIdentityFromTrailers extracts a ZQK IdentityRecord from git commit trailers.
func ParseIdentityFromTrailers(commitMessage string) (*pkgctx.IdentityRecord, bool) {
	var rec pkgctx.IdentityRecord
	found := false
	for _, rawLine := range strings.Split(commitMessage, "\n") {
		line := strings.TrimSpace(rawLine)
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if v == EmptyValue {
			continue
		}
		switch strings.TrimSpace(k) {
		case "ZQK-Account":
			rec.AccountID = v
			found = true
		case "ZQK-Roles":
			for _, role := range strings.Split(v, ",") {
				role = strings.TrimSpace(role)
				if role != EmptyValue {
					rec.Roles = append(rec.Roles, role)
				}
			}
			found = true
		case "ZQK-Persona":
			rec.PersonaID = v
			found = true
		case "ZQK-Agent":
			rec.AgentID = v
			found = true
		case "ZQK-Session":
			rec.SessionID = v
			found = true
		case "ZQK-Host-Session":
			rec.HostSessionID = v
			found = true
		case "ZQK-Parent-Session":
			rec.ParentSessionID = v
			found = true
		}
	}
	if !found {
		return nil, false
	}
	rec.IsAgentSession = rec.AgentID != EmptyValue || rec.HostSessionID != EmptyValue || rec.ParentSessionID != EmptyValue
	return &rec, true
}

func commitIdentityPath(projectRoot, commitSHA string) string {
	cleanSHA := strings.ToLower(strings.TrimSpace(commitSHA))
	return filepath.Join(sessionStateDir(projectRoot), commitIdentitiesDirName, cleanSHA+".json")
}

// WriteKernelCommitIdentity persists a commit identity record keyed by commit hash under .zqk/state/commit_identities/.
func WriteKernelCommitIdentity(projectRoot, commitSHA string, rec pkgctx.IdentityRecord) error {
	if projectRoot == EmptyValue || strings.TrimSpace(commitSHA) == EmptyValue {
		return fmt.Errorf("project root and commit hash are required")
	}
	cleanSHA := strings.ToLower(strings.TrimSpace(commitSHA))
	for i := 0; i < len(cleanSHA); i++ {
		c := cleanSHA[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return fmt.Errorf("invalid commit hash %q", commitSHA)
		}
	}
	dir := filepath.Join(sessionStateDir(projectRoot), commitIdentitiesDirName)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return fmt.Errorf("create commit identities dir: %w", err)
	}
	payload := CommitIdentityRecord{
		Commit:   cleanSHA,
		Carrier:  GitCarrierKernel,
		Identity: rec,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal commit identity: %w", err)
	}
	return fileutil.WriteSecureFile(commitIdentityPath(projectRoot, cleanSHA), append(data, '\n'))
}

// ReadKernelCommitIdentity loads a persisted commit identity record by full or prefix commit hash.
func ReadKernelCommitIdentity(projectRoot, commitSHA string) (*pkgctx.IdentityRecord, bool) {
	if projectRoot == EmptyValue || strings.TrimSpace(commitSHA) == EmptyValue {
		return nil, false
	}
	cleanSHA := strings.ToLower(strings.TrimSpace(commitSHA))
	if data, err := fileutil.ReadFile(commitIdentityPath(projectRoot, cleanSHA)); err == nil {
		var payload CommitIdentityRecord
		if json.Unmarshal(data, &payload) == nil && payload.Identity.AccountID != EmptyValue {
			return &payload.Identity, true
		}
	}
	// Prefix lookup for short SHAs.
	dir := filepath.Join(sessionStateDir(projectRoot), commitIdentitiesDirName)
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, cleanSHA) && strings.HasSuffix(name, ".json") {
			data, readErr := fileutil.ReadFile(filepath.Join(dir, name))
			if readErr != nil {
				continue
			}
			var payload CommitIdentityRecord
			if json.Unmarshal(data, &payload) == nil && payload.Identity.AccountID != EmptyValue {
				return &payload.Identity, true
			}
		}
	}
	return nil, false
}
