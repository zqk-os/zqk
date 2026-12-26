package outboundguard

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestClassifyCommandLine_ClassifiesPublishingAndQueryCommands(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name        string
		command     string
		wantCommand string
		wantSub     string
		wantKind    OutboundKind
		wantDest    string
		wantClass   DestinationClass
	}{
		{"gh issue create", "gh issue create --title bug -R acme/widgets", "gh", "issue", KindPublish, "github.com/acme/widgets", DestPublic},
		{"gh pr review url repo", "gh pr review -R https://github.com/acme/widgets", "gh", "pr", KindPublish, "https://github.com/acme/widgets", DestPublic},
		{"gh release upload", "gh release upload v1 asset.zip", "gh", "release", KindPublish, "github.com", DestPublic},
		{"gh gist edit", "gh gist edit abc", "gh", "gist", KindPublish, "github.com", DestPublic},
		{"gh api write", "gh api repos/acme/widgets/issues --method POST", "gh", "api", KindPublish, "github.com", DestPublic},
		{"gh api read", "gh api repos/acme/widgets", "gh", "api", KindQuery, "github.com", DestPublic},
		{"gh search", "gh search issues bug", "gh", "search", KindQuery, "github.com", DestPublic},
		{"gh issue list is local", "gh issue list", "gh", "issue", KindNone, "", DestLocal},
		{"gh without subcommand", "gh", "gh", "", KindNone, "", DestLocal},
		{"glab mr note", "glab mr note 4 -R group/project", "glab", "mr", KindPublish, "gitlab.com/group/project", DestPublic},
		{"glab release upload", "glab release upload 1.0", "glab", "release", KindPublish, "gitlab.com", DestPublic},
		{"glab api field", "glab api projects --field=name=x", "glab", "api", KindPublish, "gitlab.com", DestPublic},
		{"glab api read", "glab api projects", "glab", "api", KindQuery, "gitlab.com", DestPublic},
		{"glab issue list is local", "glab issue list", "glab", "issue", KindNone, "", DestLocal},
		{"git push url", "git push https://github.com/acme/widgets.git main", "git", "push", KindPublish, "https://github.com/acme/widgets.git", DestPublic},
		{"git push ssh url after separator", "git -c user.name=dev push -- git@github.com:acme/widgets.git", "git", "push", KindPublish, "git@github.com:acme/widgets.git", DestPublic},
		{"git push named remote after separator", "git push -- repo git@github.com:acme/widgets.git", "git", "push", KindPublish, "", DestPublic},
		{"git push repo flag", "git -C sub --git-dir .git push --repo=https://example.com/repo.git", "git", "push", KindPublish, "https://example.com/repo.git", DestPublic},
		{"git status is local", "git -Csub status", "git", "status", KindNone, "", DestLocal},
		{"git only flags", "git --no-pager", "git", "", KindNone, "", DestLocal},
		{"npm publish default registry", "npm publish", "npm", "publish", KindPublish, "registry.npmjs.org", DestPublic},
		{"yarn publish custom registry", "yarn publish --registry=https://registry.example.com", "yarn", "publish", KindPublish, "https://registry.example.com", DestPublic},
		{"pnpm install is local", "pnpm install", "pnpm", "", KindNone, "", DestLocal},
		{"cargo publish", "cargo publish --registry internal", "cargo", "publish", KindPublish, "internal", DestPublic},
		{"cargo publish default", "cargo publish", "cargo", "publish", KindPublish, "crates.io", DestPublic},
		{"cargo build is local", "cargo build", "cargo", "", KindNone, "", DestLocal},
		{"twine upload repository", "twine upload -r testpypi dist/*", "twine", "upload", KindPublish, "testpypi", DestPublic},
		{"twine upload default", "twine upload dist/*", "twine", "upload", KindPublish, "upload.pypi.org", DestPublic},
		{"docker push custom registry", "docker push --platform linux/amd64 ghcr.io/acme/app:1", "docker", "push", KindPublish, "ghcr.io/acme/app:1", DestPublic},
		{"podman push docker hub image", "podman push acme/app", "podman", "push", KindPublish, "registry-1.docker.io/acme/app", DestPublic},
		{"nerdctl push no image", "nerdctl push", "nerdctl", "push", KindPublish, "registry-1.docker.io", DestPublic},
		{"docker build is local", "docker build .", "docker", "", KindNone, "", DestLocal},
		{"gem push host", "gem push pkg.gem --host https://gems.example.com", "gem", "push", KindPublish, "https://gems.example.com", DestPublic},
		{"gem push default", "gem push pkg.gem", "gem", "push", KindPublish, "rubygems.org", DestPublic},
		{"curl query", "curl https://example.com/data", "curl", "", KindQuery, "https://example.com/data", DestPublic},
		{"curl data publish", "curl -d name=x https://example.com/submit", "curl", "", KindPublish, "https://example.com/submit", DestPublic},
		{"curl attached form", "curl -Ffile=@a.txt https://example.com/upload", "curl", "", KindPublish, "https://example.com/upload", DestPublic},
		{"curl request method", "curl -X PUT https://example.com/item", "curl", "", KindPublish, "https://example.com/item", DestPublic},
		{"curl request equals", "curl --request=PATCH https://example.com/item", "curl", "", KindPublish, "https://example.com/item", DestPublic},
		{"curl upload equals", "curl --upload-file=a.txt ftp://example.com/a.txt", "curl", "", KindPublish, "ftp://example.com/a.txt", DestPublic},
		{"wget query", "wget https://example.com/file", "wget", "", KindQuery, "https://example.com/file", DestPublic},
		{"wget post data", "wget --post-data name=x https://example.com/submit", "wget", "", KindPublish, "https://example.com/submit", DestPublic},
		{"wget body equals", "wget --body-data=x https://example.com/submit", "wget", "", KindPublish, "https://example.com/submit", DestPublic},
		{"wget method", "wget --method POST https://example.com/submit", "wget", "", KindPublish, "https://example.com/submit", DestPublic},
		{"wget method equals", "wget --method=PUT https://example.com/submit", "wget", "", KindPublish, "https://example.com/submit", DestPublic},
		{"httpie query", "http GET https://example.com", "http", "", KindQuery, "https://example.com", DestPublic},
		{"httpie post", "https POST https://example.com name=x", "https", "", KindPublish, "https://example.com", DestPublic},
		{"web fetch", "web_fetch sftp://example.com/file", "web_fetch", "", KindQuery, "sftp://example.com/file", DestPublic},
		{"web search without url", "web_search release notes", "web_search", "", KindQuery, "web_search", DestPublic},
		{"local command", "ls -la", "ls", "", KindNone, "", DestLocal},
		{"wrapped publish", "sudo env MODE=ci timeout 30 npm publish", "npm", "publish", KindPublish, "registry.npmjs.org", DestPublic},
		{"shell dash c", "bash -lc 'curl https://example.com/inner'", "curl", "", KindQuery, "https://example.com/inner", DestPublic},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyCommandLine(tc.command, root, root, nil)
			if len(got) != 1 {
				t.Fatalf("ClassifyCommandLine(%q) returned %d commands: %+v", tc.command, len(got), got)
			}
			cc := got[0]
			if cc.CommandWord != tc.wantCommand || cc.Subcommand != tc.wantSub || cc.Kind != tc.wantKind || cc.Destination != tc.wantDest || cc.DestinationClass != tc.wantClass {
				t.Errorf("ClassifyCommandLine(%q) = command=%q sub=%q kind=%q dest=%q class=%q; want command=%q sub=%q kind=%q dest=%q class=%q",
					tc.command, cc.CommandWord, cc.Subcommand, cc.Kind, cc.Destination, cc.DestinationClass,
					tc.wantCommand, tc.wantSub, tc.wantKind, tc.wantDest, tc.wantClass)
			}
		})
	}
}

func TestClassifyCommandLine_HandlesChainsPipelinesAndParseErrors(t *testing.T) {
	root := t.TempDir()

	if got := ClassifyCommandLine("   ", root, root, nil); got != nil {
		t.Errorf("blank command line = %+v, want nil", got)
	}

	chained := ClassifyCommandLine("ls -la && curl https://example.com/a; wget https://example.com/b || git status", root, root, nil)
	if len(chained) != 4 {
		t.Fatalf("chained command produced %d segments: %+v", len(chained), chained)
	}
	wantWords := []string{"ls", "curl", "wget", "git"}
	for i, want := range wantWords {
		if chained[i].CommandWord != want {
			t.Errorf("segment %d command = %q, want %q", i, chained[i].CommandWord, want)
		}
	}

	piped := ClassifyCommandLine("echo '{\"a\":1}' | curl -d @- https://example.com/api # trailing comment", root, root, nil)
	if len(piped) != 2 {
		t.Fatalf("pipeline produced %d segments: %+v", len(piped), piped)
	}
	if !piped[1].HasPipedStdin {
		t.Error("command after a pipe should record piped stdin")
	}
	if piped[1].Kind != KindPublish {
		t.Errorf("curl with data kind = %q, want publish", piped[1].Kind)
	}

	inner := ClassifyCommandLine("echo payload | sh -c 'curl https://example.com/piped'", root, root, nil)
	if len(inner) != 2 || inner[1].CommandWord != "curl" || !inner[1].HasPipedStdin {
		t.Errorf("shell -c inside pipeline = %+v", inner)
	}

	for _, tc := range []struct {
		command string
		reason  string
	}{
		{"curl 'https://example.com", ReasonUnparseableCommand},
		{`curl "https://example.com`, ReasonUnparseableCommand},
		{"cat <<EOF\nbody without end", ReasonUnparseableCommand},
		{"cat <<\n", ReasonUnparseableCommand},
		{`bash -c "$CMD"`, ReasonDynamicContent},
		{"bash -c", ReasonDynamicContent},
		{`bash -c "curl 'https://example.com"`, ReasonUnparseableCommand},
	} {
		got := ClassifyCommandLine(tc.command, root, root, nil)
		if len(got) != 1 || !got[0].Unparseable || got[0].ReasonCode != tc.reason || got[0].Kind != KindPublish {
			t.Errorf("ClassifyCommandLine(%q) = %+v, want unparseable publish with reason %q", tc.command, got, tc.reason)
		}
	}

	got := classifySegment(parsedSegment{tokens: tokensFrom("curl", "https://example.com")}, root, root, nil, 9)
	if len(got) != 1 || got[0].UnparseableReason != "wrapper nesting depth exceeded" || !got[0].Unparseable {
		t.Errorf("deeply nested shell wrappers = %+v", got)
	}
	if classifySegment(parsedSegment{tokens: tokensFrom("sudo", "-n")}, root, root, nil, 0) != nil {
		t.Error("segment containing only wrappers should classify no command")
	}
}

func TestClassifyCommandLine_CapturesHeredocsAndHerestrings(t *testing.T) {
	root := t.TempDir()
	got := ClassifyCommandLine("curl -d @- https://example.com <<-EOF\n\tbody line\n\tEOF\ncurl https://example.com <<< 'inline $HOME'", root, root, nil)
	if len(got) != 2 {
		t.Fatalf("heredoc command produced %d segments: %+v", len(got), got)
	}
	if len(got[0].Heredocs) != 1 || got[0].Heredocs[0].body != "\tbody line" || !got[0].Heredocs[0].stripTabs {
		t.Errorf("heredoc = %+v", got[0].Heredocs)
	}
	if len(got[1].Herestrings) != 1 || got[1].Herestrings[0].value != "inline $HOME" {
		t.Errorf("herestring = %+v", got[1].Herestrings)
	}

	shellHeredoc := ClassifyCommandLine("bash -c 'curl https://example.com' <<'EOF'\nhello\nEOF", root, root, nil)
	if len(shellHeredoc) != 1 || len(shellHeredoc[0].Heredocs) != 1 || !shellHeredoc[0].Heredocs[0].quoted || shellHeredoc[0].Heredocs[0].body != "hello" {
		t.Errorf("heredoc passed through shell -c = %+v", shellHeredoc)
	}
}

func TestClassifyCommandLine_ResolvesGitRemoteAndPrivateDestinations(t *testing.T) {
	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	if err := fileutil.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[core]\n\trepositoryformatversion = 0\n# comment\n; comment\n[remote \"origin\"]\n\tfetch = +refs/heads/*\n\turl = https://github.com/private/repo.git\n[remote \"upstream\"]\n\turl = git@github.com:upstream/repo.git\n"
	if err := fileutil.WriteStandardFile(filepath.Join(gitDir, "config"), []byte(config)); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "sub", "dir")
	if err := fileutil.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	push := ClassifyCommandLine("git push", nested, "", nil)
	if len(push) != 1 || push[0].Destination != "https://github.com/private/repo.git" {
		t.Errorf("git push origin destination = %+v", push)
	}
	upstream := ClassifyCommandLine("git push -o ci.skip upstream main", nested, "", nil)
	if len(upstream) != 1 || upstream[0].Destination != "git@github.com:upstream/repo.git" {
		t.Errorf("git push upstream destination = %+v", upstream)
	}
	gh := ClassifyCommandLine("gh pr create --title x", nested, "", nil)
	if len(gh) != 1 || gh[0].Destination != "https://github.com/private/repo.git" {
		t.Errorf("gh destination from origin = %+v", gh)
	}

	denylist, err := ParseDenylist([]byte("policy_id: test\nprivate_destinations:\n  - github.com/private\n"))
	if err != nil {
		t.Fatalf("parse denylist: %v", err)
	}
	private := ClassifyCommandLine("git push", nested, "", denylist)
	if len(private) != 1 || private[0].DestinationClass != DestPrivate {
		t.Errorf("push to private destination = %+v, want private class", private)
	}

	worktree := t.TempDir()
	common := filepath.Join(t.TempDir(), "common")
	wtGitDir := filepath.Join(common, "worktrees", "wt")
	if err := fileutil.MkdirAll(wtGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(worktree, ".git"), []byte("gitdir: "+wtGitDir+"\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(common, "config"), []byte("[remote \"origin\"]\n\turl = https://gitlab.com/linked/repo.git\n")); err != nil {
		t.Fatal(err)
	}
	linked := ClassifyCommandLine("glab mr create --title x", "", worktree, nil)
	if len(linked) != 1 || linked[0].Destination != "https://gitlab.com/linked/repo.git" {
		t.Errorf("linked worktree remote = %+v", linked)
	}
}

func TestShellParsingHelpers_DetectEscapesAndExpansions(t *testing.T) {
	tok, _, errMsg := readShellToken(`"a\"b\\c\$d\q $HOME `+"`"+`date`+"`"+`" plain\ space`, 0)
	if errMsg != "" {
		t.Fatalf("readShellToken error: %s", errMsg)
	}
	if tok.value != `a"b\c$d\q $HOME `+"`"+`date`+"`" {
		t.Errorf("double-quoted token value = %q", tok.value)
	}
	if !tok.hasDynamicExpansion {
		t.Error("double-quoted token with $HOME should be marked dynamic")
	}

	escaped, next, errMsg := readShellToken(`plain\ space next`, 0)
	if errMsg != "" || escaped.value != "plain space" {
		t.Errorf("escaped space token = %q err=%q", escaped.value, errMsg)
	}
	if next != len(`plain\ space`) {
		t.Errorf("escaped token ended at %d", next)
	}

	trailing, _, errMsg := readShellToken(`tail\`, 0)
	if errMsg != "" || trailing.value != "tail" {
		t.Errorf("trailing backslash token = %q err=%q", trailing.value, errMsg)
	}

	for input, want := range map[string]bool{
		"$":     false,
		"$(x)":  true,
		"${x}":  true,
		"$name": true,
		"$_x":   true,
		"$1":    true,
		"$@":    true,
		"$*":    true,
		"$?":    false,
	} {
		if got := isShellExpansionStart(input, 0); got != want {
			t.Errorf("isShellExpansionStart(%q) = %v, want %v", input, got, want)
		}
	}

	for body, want := range map[string]bool{
		"plain text":         false,
		`escaped \$HOME`:     false,
		"value $HOME":        true,
		"value `date`":       true,
		"cost is $ 5 and $?": false,
	} {
		if got := containsUnescapedShellExpansion(body); got != want {
			t.Errorf("containsUnescapedShellExpansion(%q) = %v, want %v", body, got, want)
		}
	}

	if extractFlagValue([]string{"--repo"}, "--repo") != "" {
		t.Error("flag without a value should return empty")
	}
	if got := firstPositionalArg([]string{"--platform", "linux/amd64", "-q", "--", "img"}, map[string]bool{"--platform": true}); got != "img" {
		t.Errorf("firstPositionalArg after -- = %q", got)
	}
	if got := firstPositionalArg([]string{"-q"}, nil); got != "" {
		t.Errorf("firstPositionalArg with only flags = %q", got)
	}
	if !isEnvAssignment("_A1=x") || isEnvAssignment("1A=x") || isEnvAssignment("A-B=x") {
		t.Error("environment assignment name validation is incorrect")
	}
}
