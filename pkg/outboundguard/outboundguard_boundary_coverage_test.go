package outboundguard

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAudit_RecordDefaultsBlankRootAndDirFailure(t *testing.T) {
	t.Parallel()

	if err := RecordAudit("   ", AuditEntry{Decision: "allow"}); err != nil {
		t.Fatalf("expected nil error for blank project root, got %v", err)
	}

	root := t.TempDir()
	if err := RecordAudit(root, AuditEntry{Decision: "allow", DestinationClass: DestPublic}); err != nil {
		t.Fatalf("RecordAudit with defaults failed: %v", err)
	}
	data, err := fileutil.ReadFile(AuditLogPath(root))
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, DefaultPolicyID) || !strings.Contains(text, `"command_word":"unknown"`) {
		t.Fatalf("expected default policy ID and unknown command word, got: %s", text)
	}

	badRoot := t.TempDir()
	if err := fileutil.MkdirAll(AuditLogPath(badRoot), paths.DirPerm755); err != nil {
		t.Fatalf("create blocking dir at audit path: %v", err)
	}
	if err := RecordAudit(badRoot, AuditEntry{Decision: "block"}); err == nil {
		t.Fatal("expected error when audit log path is a directory")
	}
	// Trigger recordAuditDecision error-swallow branch via EvaluateWebTool.
	dl, err := ParseDenylist([]byte("rules:\n  - label: secret\n    pattern: forbidden\n    scope: any\n"))
	if err != nil {
		t.Fatalf("ParseDenylist: %v", err)
	}
	res := EvaluateWebTool("web_search", "https://example.com", "clean query", badRoot, dl, true)
	if !res.Allowed {
		t.Fatalf("expected clean web query to be allowed even if audit log fails, got %+v", res)
	}
}

func TestAudit_FormatBlockMessageAllReasonBranches(t *testing.T) {
	t.Parallel()

	nilMsg := FormatBlockMessage(nil)
	if !strings.Contains(nilMsg, DefaultPolicyID) || !strings.Contains(nilMsg, "fail-closed") {
		t.Fatalf("unexpected nil block message: %s", nilMsg)
	}

	cases := []struct {
		name     string
		res      *EvaluationResult
		wantPart string
	}{
		{
			name:     "denylist_invalid_default_policy",
			res:      &EvaluationResult{DestinationClass: DestPublic, CommandWord: "curl", ReasonCode: ReasonDenylistInvalid},
			wantPart: DenylistFileName,
		},
		{
			name:     "denylist_missing",
			res:      &EvaluationResult{DestinationClass: DestPublic, CommandWord: "curl", PolicyID: "POL-1", ReasonCode: ReasonDenylistMissing},
			wantPart: DenylistFileName,
		},
		{
			name:     "dynamic_content",
			res:      &EvaluationResult{DestinationClass: DestPublic, CommandWord: "gh", PolicyID: "POL-1", ReasonCode: ReasonDynamicContent},
			wantPart: "shell variables",
		},
		{
			name:     "unreadable_file",
			res:      &EvaluationResult{DestinationClass: DestPublic, CommandWord: "curl", PolicyID: "POL-1", ReasonCode: ReasonUnreadableFile},
			wantPart: "UTF-8 text body file",
		},
		{
			name:     "binary_file",
			res:      &EvaluationResult{DestinationClass: DestPublic, CommandWord: "curl", PolicyID: "POL-1", ReasonCode: ReasonBinaryFile},
			wantPart: "UTF-8 text body file",
		},
		{
			name:     "unparseable_command",
			res:      &EvaluationResult{DestinationClass: DestPublic, CommandWord: "shell", PolicyID: "POL-1", ReasonCode: ReasonUnparseableCommand},
			wantPart: "shell quoting/syntax",
		},
	}

	for _, tc := range cases {
		msg := FormatBlockMessage(tc.res)
		if !strings.Contains(msg, tc.wantPart) {
			t.Errorf("%s: expected %q in %q", tc.name, tc.wantPart, msg)
		}
	}
}

func TestDenylist_EdgeCasesAndNormalization(t *testing.T) {
	t.Parallel()

	if DenylistExists("   ") {
		t.Fatal("expected DenylistExists to return false for blank root")
	}
	if _, err := LoadDenylist("   "); err == nil {
		t.Fatal("expected LoadDenylist error for blank root")
	}

	var nilDL *Denylist
	if got := nilDL.MatchLabels("anything", KindPublish); got != nil {
		t.Fatalf("expected nil MatchLabels on nil denylist, got %v", got)
	}
	if nilDL.IsPrivateDestination("git.corp.local") {
		t.Fatal("expected false IsPrivateDestination on nil denylist")
	}
	if ruleAppliesToKind(ScopeAny, KindNone) {
		t.Fatal("expected KindNone not to match any rule")
	}

	dl, err := ParseDenylist([]byte(`
private_destinations:
  - "my-private-org/secret-repo"
  - "git.corp.local/team/*"
rules:
  - label: internal
    pattern: codename
    scope: any
`))
	if err != nil {
		t.Fatalf("ParseDenylist: %v", err)
	}
	if got := dl.MatchLabels("", KindPublish); got != nil {
		t.Fatalf("expected nil for empty content, got %v", got)
	}
	if !dl.IsPrivateDestination("my-private-org/secret-repo") {
		t.Fatal("expected org/repo shorthand to match private destination")
	}
	if !dl.IsPrivateDestination("https://git.corp.local/team/project") {
		t.Fatal("expected destHostPath wildcard match to succeed")
	}
	if h, p := normalizeDestination("   "); h != "" || p != "" {
		t.Fatalf("expected blank destination to normalize to empty, got %q %q", h, p)
	}
	if h, p := normalizeDestination("host:80.1/org/repo.git"); h != "host" || p != "org/repo" {
		t.Fatalf("unexpected bare host:port normalization: host=%q path=%q", h, p)
	}
	if matchesPrivatePattern("example.com", "example.com", "", "example.com", "   ") {
		t.Fatal("expected blank private pattern to return false")
	}
	if matchesPrivatePattern("example.com", "example.com", "", "example.com", "/") {
		t.Fatal("expected slash-only private pattern to return false")
	}
	if pathMatchesPrefix("org/repo", "*") {
		t.Fatal("expected empty trimmed pattern path to return false")
	}
}

func TestClassifier_ShellAndForgeEdgeBranches(t *testing.T) {
	t.Parallel()

	// Non--c shell invocations and dash-c flag parsing edges.
	for _, cmd := range []string{
		"bash script.sh",
		"bash -- script.sh",
		"bash -e",
		`bash -e -c 'echo ok'`,
	} {
		segs := ClassifyCommandLine(cmd, "", "", nil)
		if len(segs) == 0 {
			t.Fatalf("expected segments for %q", cmd)
		}
	}

	// Shell -c inheriting outer herestring.
	segs := ClassifyCommandLine(`bash -c 'curl https://example.com' <<< 'hello-payload'`, "", "", nil)
	if len(segs) != 1 || len(segs[0].Herestrings) != 1 || segs[0].Herestrings[0].value != "hello-payload" {
		t.Fatalf("expected inherited herestring on inner command, got %+v", segs)
	}

	// Forge & registry fallback/non-publish branches.
	for _, cmd := range []string{
		"gh auth status",
		"glab",
		"glab auth status",
		"glab issue create -R https://gitlab.corp.local/org/repo --title hi",
		"gh api repos/o/r -X GET",
		"gh api repos/o/r --method=POST",
		"gh api repos/o/r --method=GET",
		"git push --force origin main",
		"git -C /abs/repo push origin main",
		"npm",
		"twine check dist/*",
		"gem list",
	} {
		if got := ClassifyCommandLine(cmd, "", "", nil); len(got) == 0 {
			t.Fatalf("expected classified segment for %q", cmd)
		}
	}

	if d := resolveGitDir("", "rel/path"); d != "rel/path" {
		t.Fatalf("expected rel/path when effectiveDir is empty, got %q", d)
	}
	if got := parseGitConfigRemoteURL("[remote \"upstream\"]\n\turl = https://example.com/a/b.git\n", "origin"); got != "" {
		t.Fatalf("expected empty remote URL when remote missing, got %q", got)
	}
}

func TestClassifier_ParserAndGitWorktreeEdges(t *testing.T) {
	t.Parallel()

	// Linked worktree with relative gitdir + fallback from cwd to projectRoot.
	base := t.TempDir()
	realGitDir := filepath.Join(base, "realgit")
	wtDir := filepath.Join(base, "wt")
	otherDir := filepath.Join(base, "other")
	for _, d := range []string{realGitDir, wtDir, otherDir} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	cfg := "[remote \"origin\"]\n\turl = https://github.com/org/rel-worktree.git\n"
	if err := fileutil.WriteFile(filepath.Join(realGitDir, "config"), []byte(cfg), paths.FilePerm644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: ../realgit\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write .git file: %v", err)
	}
	if got := resolveGitRemoteURL(otherDir, wtDir, "origin"); got != "https://github.com/org/rel-worktree.git" {
		t.Fatalf("expected fallback remote URL from projectRoot linked worktree, got %q", got)
	}

	// Parser edge cases: unclosed herestring quote, space before heredoc delim, unclosed heredoc delim quote,
	// pending heredoc without trailing newline, attached && terminator, unquoted $VAR expansion.
	for _, bad := range []string{
		`cat <<< "unclosed`,
		`cat << "EOF`,
		`cat << EOF`,
	} {
		segs := ClassifyCommandLine(bad, "", "", nil)
		if len(segs) != 1 || !segs[0].Unparseable {
			t.Fatalf("expected unparseable for %q, got %+v", bad, segs)
		}
	}

	if segs := ClassifyCommandLine("cat << EOF\nbody\nEOF\n", "", "", nil); len(segs) != 1 || len(segs[0].Heredocs) != 1 {
		t.Fatalf("expected spaced heredoc delimiter to parse, got %+v", segs)
	}
	if segs := ClassifyCommandLine("echo hi&&echo bye", "", "", nil); len(segs) != 2 {
		t.Fatalf("expected 2 segments for attached &&, got %+v", segs)
	}
	if segs := ClassifyCommandLine("curl https://example.com -d $SECRET", "", "", nil); len(segs) != 1 || !hasDynamicExpansion(segs[0]) {
		t.Fatalf("expected unquoted $SECRET to flag dynamic expansion, got %+v", segs)
	}
}

func TestInspector_EmptyWebToolAndHerestringEdges(t *testing.T) {
	t.Parallel()

	dl, err := ParseDenylist([]byte(`
private_destinations:
  - "internal.corp.local"
rules:
  - label: secret_word
    pattern: topsecret
    scope: any
`))
	if err != nil {
		t.Fatalf("ParseDenylist: %v", err)
	}

	// Empty command line returns local allowed with command word "none".
	res := EvaluateCommand(EvaluationRequest{CommandLine: "   ", Denylist: dl})
	if !res.Allowed || res.CommandWord != "none" {
		t.Fatalf("expected empty command to be allowed local none, got %+v", res)
	}

	// Missing denylist on outbound command fails closed with ReasonDenylistMissing.
	emptyRoot := t.TempDir()
	res = EvaluateCommand(EvaluationRequest{CommandLine: "curl https://example.com", ProjectRoot: emptyRoot})
	if res.Allowed || res.ReasonCode != ReasonDenylistMissing {
		t.Fatalf("expected ReasonDenylistMissing, got %+v", res)
	}

	// EvaluateWebTool: missing denylist, private destination, public destination with match.
	res = EvaluateWebTool("web_fetch", "https://example.com", "hi", emptyRoot, nil, false)
	if res.Allowed || res.ReasonCode != ReasonDenylistMissing {
		t.Fatalf("expected web tool denylist missing, got %+v", res)
	}
	res = EvaluateWebTool("web_fetch", "https://internal.corp.local/api", "topsecret", emptyRoot, dl, false)
	if !res.Allowed || res.ReasonCode != ReasonAllowedPrivate {
		t.Fatalf("expected private web tool allow, got %+v", res)
	}
	res = EvaluateWebTool("web_fetch", "https://example.com/topsecret", "clean", emptyRoot, dl, false)
	if res.Allowed || res.ReasonCode != ReasonDenylistMatch {
		t.Fatalf("expected public web destination match to block, got %+v", res)
	}

	// Herestring static match + dynamic block + empty file ref + firstOutboundSegment fallback.
	res = EvaluateCommand(EvaluationRequest{CommandLine: `curl https://example.com <<< "topsecret"`, Denylist: dl})
	if res.Allowed || res.ReasonCode != ReasonDenylistMatch {
		t.Fatalf("expected static herestring match to block, got %+v", res)
	}
	res = EvaluateCommand(EvaluationRequest{CommandLine: `curl https://example.com <<< "$SECRET"`, Denylist: dl})
	if res.Allowed || res.ReasonCode != ReasonDynamicContent {
		t.Fatalf("expected dynamic herestring to block, got %+v", res)
	}
	files, stdin := extractPayloadFileRefs("curl", []string{"curl", "--data=@   ", "https://example.com"})
	if len(files) != 0 || stdin {
		t.Fatalf("expected empty ref ignored, got files=%v stdin=%v", files, stdin)
	}
	localOnly := []ClassifiedCommand{{CommandWord: "echo", DestinationClass: DestLocal}}
	if seg := firstOutboundSegment(localOnly); seg.CommandWord != "echo" {
		t.Fatalf("expected firstOutboundSegment fallback to first segment, got %+v", seg)
	}
}
