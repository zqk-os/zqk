package system

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

var (
	validGitCommitRefRe = regexp.MustCompile(`^[a-zA-Z0-9._~^/@-]+$`)
	kernelObjectRefRe   = regexp.MustCompile(`\b(?:BLI|REQ|CRIT|TC|MIL|GOAL|WS|PP|PER|ACC|ROL|ZQK)-[A-Za-z0-9_-]+\b`)
)

// CommitIdentityQueryResult is the structured output of `zqk system git query --commit <sha>`.
type CommitIdentityQueryResult struct {
	Commit        string                 `json:"commit"`
	Carrier       string                 `json:"carrier,omitempty"`
	Identity      *pkgctx.IdentityRecord `json:"identity,omitempty"`
	LinkedObjects []string               `json:"linked_objects"`
}

func runGitQueryCommit(cmd *cobra.Command, proc *cli.Processor, commitRef string) error {
	commitRef = strings.TrimSpace(commitRef)
	if commitRef == emptyValue || strings.HasPrefix(commitRef, "-") || !validGitCommitRefRe.MatchString(commitRef) {
		return errfmt.Errorf("invalid commit reference %q", commitRef)
	}

	projectRoot := proc.ProjectRoot()
	if projectRoot == emptyValue {
		projectRoot = cli.ResolveProjectRoot(".")
	}

	ctx, cancel := context.WithTimeout(proc.OperationContext(), 10*time.Second)
	defer cancel()

	resolvedSHA := commitRef
	if out, err := execwrap.CommandContext(ctx, "git", "-C", projectRoot, "rev-parse", "--verify", commitRef+"^{commit}").Output(); err == nil {
		if sha := strings.TrimSpace(string(out)); sha != emptyValue {
			resolvedSHA = sha
		}
	}

	identity, carrier, commitMsg := resolveCommitIdentity(ctx, projectRoot, commitRef, resolvedSHA)
	linked := collectLinkedObjectsForCommit(proc, resolvedSHA, commitRef, commitMsg)

	result := CommitIdentityQueryResult{
		Commit:        resolvedSHA,
		Carrier:       carrier,
		Identity:      identity,
		LinkedObjects: linked,
	}

	switch proc.Format() {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, result)
	default:
		return cli.WriteOutput(cmd, formatCommitIdentityText(result))
	}
}

func resolveCommitIdentity(ctx context.Context, projectRoot, commitRef, resolvedSHA string) (*pkgctx.IdentityRecord, string, string) {
	var (
		identity *pkgctx.IdentityRecord
		carrier  string
	)

	// 1. Check kernel state record (.zqk/state/commit_identities/<sha>.json).
	if rec, ok := zqksession.ReadKernelCommitIdentity(projectRoot, resolvedSHA); ok {
		identity = rec
		carrier = zqksession.GitCarrierKernel
	} else if resolvedSHA != commitRef {
		if rec, ok := zqksession.ReadKernelCommitIdentity(projectRoot, commitRef); ok {
			identity = rec
			carrier = zqksession.GitCarrierKernel
		}
	}

	// 2. Check git notes (refs/notes/zqk-identity).
	if identity == nil {
		if noteOut, err := execwrap.CommandContext(ctx, "git", "-C", projectRoot, "notes", "--ref="+zqksession.GitNotesRef, "show", resolvedSHA).Output(); err == nil {
			var rec pkgctx.IdentityRecord
			if json.Unmarshal(bytes.TrimSpace(noteOut), &rec) == nil && (rec.AccountID != emptyValue || rec.SessionID != emptyValue) {
				identity = &rec
				carrier = zqksession.GitCarrierNotes
			}
		}
	}

	// 3. Check git commit trailers (ZQK-*).
	commitMsg := ""
	if msgOut, err := execwrap.CommandContext(ctx, "git", "-C", projectRoot, "show", "-s", "--format=%B", resolvedSHA).Output(); err == nil {
		commitMsg = string(msgOut)
		if identity == nil {
			if rec, ok := zqksession.ParseIdentityFromTrailers(commitMsg); ok {
				identity = rec
				carrier = zqksession.GitCarrierTrailers
			}
		}
	}
	return identity, carrier, commitMsg
}

func formatCommitIdentityText(result CommitIdentityQueryResult) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Commit: %s\n", result.Commit)
	if result.Carrier != emptyValue {
		fmt.Fprintf(&buf, "Carrier: %s\n", result.Carrier)
	}
	if result.Identity != nil {
		fmt.Fprintf(&buf, "Account: %s\n", result.Identity.AccountID)
		if len(result.Identity.Roles) > 0 {
			fmt.Fprintf(&buf, "Roles: %s\n", strings.Join(result.Identity.Roles, ", "))
		}
		if result.Identity.PersonaID != emptyValue {
			fmt.Fprintf(&buf, "Persona: %s\n", result.Identity.PersonaID)
		}
		if result.Identity.AgentID != emptyValue {
			fmt.Fprintf(&buf, "Agent: %s\n", result.Identity.AgentID)
		}
		if result.Identity.SessionID != emptyValue {
			fmt.Fprintf(&buf, "Session: %s\n", result.Identity.SessionID)
		}
		if result.Identity.HostSessionID != emptyValue {
			fmt.Fprintf(&buf, "Host Session: %s\n", result.Identity.HostSessionID)
		}
		if result.Identity.ParentSessionID != emptyValue {
			fmt.Fprintf(&buf, "Parent Session: %s\n", result.Identity.ParentSessionID)
		}
	} else {
		fmt.Fprintf(&buf, "Identity: (none recorded)\n")
	}
	fmt.Fprintf(&buf, "Linked Objects: %d\n", len(result.LinkedObjects))
	for _, id := range result.LinkedObjects {
		fmt.Fprintf(&buf, "  - %s\n", id)
	}
	return buf.Bytes()
}

func collectLinkedObjectsForCommit(proc *cli.Processor, resolvedSHA, rawRef, commitMsg string) []string {
	seen := make(map[string]struct{})
	addID := func(id string) {
		id = strings.TrimSpace(id)
		if id != emptyValue {
			seen[id] = struct{}{}
		}
	}

	// Extract object IDs referenced in commit message (excluding trailer lines).
	for _, line := range strings.Split(commitMsg, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "ZQK-") {
			continue
		}
		for _, match := range kernelObjectRefRe.FindAllString(line, -1) {
			addID(match)
		}
	}

	// Query code_reference objects matching this commit SHA.
	if sp := proc.Storage(); sp != nil {
		if res, err := sp.List(proc.OperationContext(), proc.SecurityContext(), proc.StorageContext(), storage.ListFilter{
			Kind: objects.KindCodeReference,
		}); err == nil && res != nil {
			for _, obj := range res.Objects {
				ch := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyCommitHash))
				if ch == emptyValue {
					continue
				}
				if ch == resolvedSHA || ch == rawRef || strings.HasPrefix(resolvedSHA, ch) || strings.HasPrefix(ch, rawRef) {
					addID(objects.GetString(obj, objects.FieldKeyID))
					for _, refField := range []string{objects.FieldKeyBacklogItemRefs, objects.FieldKeyMilestoneRefs, objects.FieldKeyGoalRefs} {
						for _, id := range extractStringSlice(obj[refField]) {
							addID(id)
						}
					}
				}
			}
		}
	}

	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return slices.Clip(out)
}
