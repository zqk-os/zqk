package outboundguard

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupTestProjectWithDenylist(t *testing.T, denylistYAML string) string {
	t.Helper()
	root := t.TempDir()
	cfgPath := DenylistPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatalf("ensure denylist dir: %v", err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte(denylistYAML), 0o644); err != nil {
		t.Fatalf("write denylist: %v", err)
	}
	return root
}

const sampleDenylistYAML = `
policy_id: POL-SEC-OUTBOUND-GUARD
private_destinations:
  - git.internal.corp
  - acme-private/
  - git@github.com:acme-private/*
rules:
  - label: project-codename
    pattern: HyperionCore
    scope: publish
  - label: internal-tracker
    pattern: '\bHYP-[0-9]{3,5}\b'
    is_regex: true
    scope: any
  - label: internal-host
    pattern: db.internal.acme.corp
    scope: any
`

func TestOutboundGuard_LocalCommandsPassThroughUnaffected(t *testing.T) {
	root := t.TempDir() // Note: no denylist at all — local commands must still pass without friction.

	localCmds := []string{
		"go test ./...",
		"git status",
		"git diff HEAD~1",
		"ls -la",
		"zqk workflow whats-next",
		`git commit -m "Mention HyperionCore locally"`,
	}

	for _, cmd := range localCmds {
		res := EvaluateCommand(EvaluationRequest{
			CommandLine: cmd,
			Cwd:         root,
			ProjectRoot: root,
		})
		if !res.Allowed || res.DestinationClass != DestLocal {
			t.Errorf("expected local command %q to be allowed as local, got allowed=%v class=%s reason=%s",
				cmd, res.Allowed, res.DestinationClass, res.ReasonCode)
		}
	}
}

func TestOutboundGuard_PrivateDestinationsAllowed(t *testing.T) {
	root := setupTestProjectWithDenylist(t, sampleDenylistYAML)

	// Configure a private origin remote in .git/config.
	gitDir := filepath.Join(root, ".git")
	if err := fileutil.EnsureDir(gitDir); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	gitConfig := `[remote "origin"]
	url = git@github.com:acme-private/monorepo.git
[remote "public"]
	url = https://github.com/public-org/oss.git
`
	if err := fileutil.WriteFile(filepath.Join(gitDir, "config"), []byte(gitConfig), 0o644); err != nil {
		t.Fatalf("write .git/config: %v", err)
	}

	privateCmds := []string{
		`gh issue create -R acme-private/monorepo --title "HyperionCore HYP-1234" --body "db.internal.acme.corp"`,
		`git push origin main`,
		`curl -X POST -d "HyperionCore" https://git.internal.corp/api/v1/notes`,
	}

	for _, cmd := range privateCmds {
		res := EvaluateCommand(EvaluationRequest{
			CommandLine: cmd,
			Cwd:         root,
			ProjectRoot: root,
			RecordAudit: true,
		})
		if !res.Allowed || res.DestinationClass != DestPrivate {
			t.Errorf("expected private command %q to be allowed as private, got allowed=%v class=%s reason=%s labels=%v",
				cmd, res.Allowed, res.DestinationClass, res.ReasonCode, res.MatchedLabels)
		}
	}

	// Pushing to the public remote with a denylisted branch name must be blocked.
	pubPush := EvaluateCommand(EvaluationRequest{
		CommandLine: `git push public feat/HyperionCore`,
		Cwd:         root,
		ProjectRoot: root,
		RecordAudit: true,
	})
	if pubPush.Allowed || pubPush.DestinationClass != DestPublic {
		t.Fatalf("expected public git push with denylisted branch to be blocked, got %+v", pubPush)
	}
	if len(pubPush.MatchedLabels) != 1 || pubPush.MatchedLabels[0] != "project-codename" {
		t.Fatalf("expected matched label [project-codename], got %v", pubPush.MatchedLabels)
	}
}

func TestOutboundGuard_PublicPublishAndQueryScopes(t *testing.T) {
	root := setupTestProjectWithDenylist(t, sampleDenylistYAML)

	// Public gh issue create with publish-scoped codename -> BLOCKED.
	res := EvaluateCommand(EvaluationRequest{
		CommandLine: `gh issue create -R public-org/tool --title "Bug" --body "Repro in HyperionCore"`,
		Cwd:         root,
		ProjectRoot: root,
		RecordAudit: true,
	})
	if res.Allowed {
		t.Fatalf("expected gh issue create with HyperionCore to be blocked")
	}
	if len(res.MatchedLabels) != 1 || res.MatchedLabels[0] != "project-codename" {
		t.Fatalf("expected [project-codename], got %v", res.MatchedLabels)
	}
	msg := FormatBlockMessage(res)
	if !strings.Contains(msg, "project-codename") || !strings.Contains(msg, DefaultPolicyID) {
		t.Errorf("block message missing label or policy ID: %s", msg)
	}
	if strings.Contains(msg, "HyperionCore") {
		t.Errorf("block message MUST NEVER echo matched value, got: %s", msg)
	}

	// Clean public gh issue create -> ALLOWED.
	clean := EvaluateCommand(EvaluationRequest{
		CommandLine: `gh issue create -R public-org/tool --title "Bug" --body "Minimal repro steps"`,
		Cwd:         root,
		ProjectRoot: root,
		RecordAudit: true,
	})
	if !clean.Allowed || clean.DestinationClass != DestPublic {
		t.Fatalf("expected clean public gh issue create to be allowed, got %+v", clean)
	}

	// Query scope: curl GET with publish-only pattern is ALLOWED, but any-scoped pattern is BLOCKED.
	getPublishOnly := EvaluateCommand(EvaluationRequest{
		CommandLine: `curl https://example.com/search?q=HyperionCore`,
		Cwd:         root,
		ProjectRoot: root,
	})
	if !getPublishOnly.Allowed {
		t.Errorf("expected publish-only pattern in GET query to be allowed, got %+v", getPublishOnly)
	}

	getAnyScoped := EvaluateCommand(EvaluationRequest{
		CommandLine: `curl https://example.com/search?q=HYP-4567`,
		Cwd:         root,
		ProjectRoot: root,
	})
	if getAnyScoped.Allowed || len(getAnyScoped.MatchedLabels) != 1 || getAnyScoped.MatchedLabels[0] != "internal-tracker" {
		t.Errorf("expected any-scoped pattern in GET query to be blocked with [internal-tracker], got %+v", getAnyScoped)
	}

	// WebSearch tool evaluation: publish-only allowed, any-scoped blocked.
	wsAllow := EvaluateWebTool("WebSearch", "", "HyperionCore docs", root, nil, false)
	if !wsAllow.Allowed {
		t.Errorf("expected WebSearch with publish-only pattern to be allowed, got %+v", wsAllow)
	}
	wsBlock := EvaluateWebTool("WebSearch", "", "lookup db.internal.acme.corp", root, nil, true)
	if wsBlock.Allowed || len(wsBlock.MatchedLabels) != 1 || wsBlock.MatchedLabels[0] != "internal-host" {
		t.Errorf("expected WebSearch with any-scoped pattern to be blocked with [internal-host], got %+v", wsBlock)
	}
}

func TestOutboundGuard_BodyFilesHeredocsAndWrappers(t *testing.T) {
	root := setupTestProjectWithDenylist(t, sampleDenylistYAML)

	// Create sensitive, clean, and binary payload files.
	secretFile := filepath.Join(root, "body_secret.txt")
	cleanFile := filepath.Join(root, "body_clean.txt")
	binFile := filepath.Join(root, "payload.bin")
	if err := fileutil.WriteFile(secretFile, []byte("Details about HyperionCore architecture"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(cleanFile, []byte("Generic public bug report"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(binFile, []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. curl -d @file with sensitive content -> BLOCKED.
	resFile := EvaluateCommand(EvaluationRequest{
		CommandLine: `curl -X POST -d @body_secret.txt https://api.example.com/submit`,
		Cwd:         root,
		ProjectRoot: root,
	})
	if resFile.Allowed || len(resFile.MatchedLabels) != 1 || resFile.MatchedLabels[0] != "project-codename" {
		t.Fatalf("expected curl -d @body_secret.txt to block with [project-codename], got %+v", resFile)
	}

	// 2. curl -d @file with clean content -> ALLOWED.
	resClean := EvaluateCommand(EvaluationRequest{
		CommandLine: `curl -X POST -d @body_clean.txt https://api.example.com/submit`,
		Cwd:         root,
		ProjectRoot: root,
	})
	if !resClean.Allowed {
		t.Fatalf("expected curl -d @body_clean.txt to be allowed, got %+v", resClean)
	}

	// 3. Wrapper command: env FOO=1 bash -c "gh issue create --body-file body_secret.txt" -> BLOCKED.
	resWrap := EvaluateCommand(EvaluationRequest{
		CommandLine: `env FOO=1 sudo -u dev bash -c "gh issue create -R public/repo --title bug --body-file body_secret.txt"`,
		Cwd:         root,
		ProjectRoot: root,
	})
	if resWrap.Allowed || len(resWrap.MatchedLabels) != 1 || resWrap.MatchedLabels[0] != "project-codename" {
		t.Fatalf("expected wrapped gh issue create to block with [project-codename], got %+v", resWrap)
	}

	// 4. Quoted heredoc with sensitive content -> BLOCKED.
	heredocSecret := "gh issue create -R public/repo --title bug --body-file - <<'EOF'\nSee HYP-9999 for details\nEOF"
	resHD := EvaluateCommand(EvaluationRequest{
		CommandLine: heredocSecret,
		Cwd:         root,
		ProjectRoot: root,
	})
	if resHD.Allowed || len(resHD.MatchedLabels) != 1 || resHD.MatchedLabels[0] != "internal-tracker" {
		t.Fatalf("expected heredoc with HYP-9999 to block with [internal-tracker], got %+v", resHD)
	}

	// 5. Quoted heredoc with literal $VAR and clean content -> ALLOWED (quoted delimiter disables expansion).
	heredocClean := "gh issue create -R public/repo --title bug --body-file - <<'EOF'\nLiteral $HOME example\nEOF"
	resHDClean := EvaluateCommand(EvaluationRequest{
		CommandLine: heredocClean,
		Cwd:         root,
		ProjectRoot: root,
	})
	if !resHDClean.Allowed {
		t.Fatalf("expected quoted clean heredoc to be allowed, got %+v", resHDClean)
	}

	// 6. Unquoted heredoc with $VAR -> FAIL CLOSED.
	heredocDyn := "gh issue create -R public/repo --title bug --body-file - <<EOF\nValue is $SECRET_TOKEN\nEOF"
	resHDDyn := EvaluateCommand(EvaluationRequest{
		CommandLine: heredocDyn,
		Cwd:         root,
		ProjectRoot: root,
	})
	if resHDDyn.Allowed || resHDDyn.ReasonCode != ReasonDynamicContent {
		t.Fatalf("expected unquoted heredoc with $VAR to fail closed with %s, got %+v", ReasonDynamicContent, resHDDyn)
	}

	// 7. Missing file -> FAIL CLOSED.
	resMissing := EvaluateCommand(EvaluationRequest{
		CommandLine: `curl -d @nonexistent.txt https://api.example.com/submit`,
		Cwd:         root,
		ProjectRoot: root,
	})
	if resMissing.Allowed || resMissing.ReasonCode != ReasonUnreadableFile {
		t.Fatalf("expected missing body file to fail closed with %s, got %+v", ReasonUnreadableFile, resMissing)
	}

	// 8. Binary file -> FAIL CLOSED.
	resBin := EvaluateCommand(EvaluationRequest{
		CommandLine: `curl --data-binary @payload.bin https://api.example.com/upload`,
		Cwd:         root,
		ProjectRoot: root,
	})
	if resBin.Allowed || resBin.ReasonCode != ReasonBinaryFile {
		t.Fatalf("expected binary body file to fail closed with %s, got %+v", ReasonBinaryFile, resBin)
	}
}

func TestOutboundGuard_FailClosedDynamicAndMalformed(t *testing.T) {
	root := setupTestProjectWithDenylist(t, sampleDenylistYAML)

	failClosedCases := []struct {
		name       string
		cmd        string
		wantReason string
	}{
		{
			name:       "variable expansion in double quotes",
			cmd:        `gh issue create -R public/repo --title "Bug" --body "$ISSUE_BODY"`,
			wantReason: ReasonDynamicContent,
		},
		{
			name:       "command substitution",
			cmd:        `curl -X POST -d "$(cat notes.txt)" https://api.example.com/post`,
			wantReason: ReasonDynamicContent,
		},
		{
			name:       "dynamic bash -c script",
			cmd:        `bash -c "$OUTBOUND_CMD"`,
			wantReason: ReasonDynamicContent,
		},
		{
			name:       "piped stdin to curl -d @-",
			cmd:        `cat notes.txt | curl -X POST -d @- https://api.example.com/post`,
			wantReason: ReasonDynamicContent,
		},
		{
			name:       "unclosed quote unparseable",
			cmd:        `gh issue create -R public/repo --title "unterminated`,
			wantReason: ReasonUnparseableCommand,
		},
	}

	for _, tc := range failClosedCases {
		t.Run(tc.name, func(t *testing.T) {
			res := EvaluateCommand(EvaluationRequest{
				CommandLine: tc.cmd,
				Cwd:         root,
				ProjectRoot: root,
			})
			if res.Allowed {
				t.Fatalf("expected %s to fail closed (block), got allowed", tc.name)
			}
			if res.ReasonCode != tc.wantReason {
				t.Errorf("expected reason %q, got %q", tc.wantReason, res.ReasonCode)
			}
		})
	}

	// Malformed denylist YAML fails closed on outbound call, but local command still allowed.
	badRoot := setupTestProjectWithDenylist(t, "rules: [broken")
	outRes := EvaluateCommand(EvaluationRequest{
		CommandLine: `npm publish`,
		Cwd:         badRoot,
		ProjectRoot: badRoot,
	})
	if outRes.Allowed || outRes.ReasonCode != ReasonDenylistInvalid {
		t.Fatalf("expected malformed denylist to block npm publish with %s, got %+v", ReasonDenylistInvalid, outRes)
	}
	localRes := EvaluateCommand(EvaluationRequest{
		CommandLine: `go test ./...`,
		Cwd:         badRoot,
		ProjectRoot: badRoot,
	})
	if !localRes.Allowed {
		t.Fatalf("expected local command to stay allowed even with malformed denylist, got %+v", localRes)
	}
}

func TestOutboundGuard_SecretPatternsReuseAndLabelsOnlyAudit(t *testing.T) {
	root := setupTestProjectWithDenylist(t, sampleDenylistYAML)

	// Construct synthetic secret tokens dynamically so static scanners do not flag test source.
	fakeAWSKey := "AKIA" + "IOSFODNN7EXAMPLE"
	fakeGHPAT := "ghp_" + strings.Repeat("a1B2", 9)

	res := EvaluateCommand(EvaluationRequest{
		CommandLine: `gh issue create -R public/repo --title "Keys" --body "aws=` + fakeAWSKey + ` gh=` + fakeGHPAT + `"`,
		Cwd:         root,
		ProjectRoot: root,
		RecordAudit: true,
	})
	if res.Allowed {
		t.Fatalf("expected outbound command containing secrets to be blocked")
	}
	if res.ReasonCode != ReasonSecretMatch {
		t.Errorf("expected reason %q, got %q", ReasonSecretMatch, res.ReasonCode)
	}

	msg := FormatBlockMessage(res)
	if !strings.Contains(msg, "secret:aws-key") || !strings.Contains(msg, "secret:github-pat") {
		t.Errorf("expected secret labels in block message, got: %s", msg)
	}
	if strings.Contains(msg, fakeAWSKey) || strings.Contains(msg, fakeGHPAT) {
		t.Fatalf("block message MUST NEVER leak secret values: %s", msg)
	}

	// Verify labels-only audit log was written and contains zero secret values.
	auditBytes, err := fileutil.ReadFile(AuditLogPath(root))
	if err != nil {
		t.Fatalf("expected audit log to exist: %v", err)
	}
	auditText := string(auditBytes)
	if !strings.Contains(auditText, `"decision":"block"`) ||
		!strings.Contains(auditText, `"destination_class":"public"`) ||
		!strings.Contains(auditText, `"secret:aws-key"`) ||
		!strings.Contains(auditText, `"secret:github-pat"`) {
		t.Errorf("audit log missing expected labels/metadata:\n%s", auditText)
	}
	if strings.Contains(auditText, fakeAWSKey) || strings.Contains(auditText, fakeGHPAT) {
		t.Fatalf("audit log MUST NEVER persist secret values:\n%s", auditText)
	}
}
