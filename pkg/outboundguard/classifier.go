package outboundguard

import (
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DestinationClass categorizes where a command sends or queries content.
type DestinationClass string

const (
	// DestLocal indicates a purely local command that does not leave the machine.
	DestLocal DestinationClass = "local"
	// DestPrivate indicates an outbound command targeting a declared private destination.
	DestPrivate DestinationClass = "private"
	// DestPublic indicates an outbound command targeting a public or undeclared destination.
	DestPublic DestinationClass = "public"
)

// OutboundKind distinguishes write/publish calls from read/query outbound calls.
type OutboundKind string

const (
	KindNone    OutboundKind = "none"
	KindPublish OutboundKind = "publish"
	KindQuery   OutboundKind = "query"
)

type shellToken struct {
	raw                 string
	value               string
	singleQuoted        bool
	hasDynamicExpansion bool
}

type heredocBlock struct {
	delimiter string
	stripTabs bool
	quoted    bool
	body      string
}

type herestringBlock struct {
	value               string
	hasDynamicExpansion bool
}

type parsedSegment struct {
	tokens        []shellToken
	heredocs      []heredocBlock
	herestrings   []herestringBlock
	hasPipedStdin bool
}

// ClassifiedCommand describes a single unwrapped command segment after destination classification.
type ClassifiedCommand struct {
	CommandWord         string
	Subcommand          string
	DestinationClass    DestinationClass
	Destination         string
	Kind                OutboundKind
	Tokens              []shellToken
	Args                []string
	Heredocs            []heredocBlock
	Herestrings         []herestringBlock
	HasPipedStdin       bool
	EffectiveWorkingDir string
	Unparseable         bool
	UnparseableReason   string
	ReasonCode          string
}

// ClassifyCommandLine parses a shell command line (including chains, pipelines, wrappers, and heredocs)
// and returns the classification for each executable command segment.
func ClassifyCommandLine(commandLine, cwd, projectRoot string, denylist *Denylist) []ClassifiedCommand {
	trimmed := strings.TrimSpace(commandLine)
	if trimmed == "" {
		return nil
	}

	segments, errMsg := splitShellSegments(commandLine)
	if errMsg != "" {
		return []ClassifiedCommand{
			{
				CommandWord:       "shell",
				DestinationClass:  DestPublic,
				Kind:              KindPublish,
				Unparseable:       true,
				UnparseableReason: errMsg,
				ReasonCode:        ReasonUnparseableCommand,
			},
		}
	}

	var results []ClassifiedCommand
	for _, seg := range segments {
		classified := classifySegment(seg, cwd, projectRoot, denylist, 0)
		results = append(results, classified...)
	}
	return results
}

func classifySegment(seg parsedSegment, cwd, projectRoot string, denylist *Denylist, depth int) []ClassifiedCommand {
	if depth > 8 {
		return unparseableClassified("shell", "wrapper nesting depth exceeded", ReasonUnparseableCommand)
	}

	tokens := unwrapLeadingWrappers(seg.tokens)
	if len(tokens) == 0 {
		return nil
	}

	cmdWord := filepath.Base(tokens[0].value)

	// Unwrap shell -c wrappers (bash -c "...", sh -c "...", zsh -lc "...").
	if isShellInterpreter(cmdWord) {
		if unwrapped, ok := classifyShellDashC(cmdWord, seg, tokens, cwd, projectRoot, denylist, depth); ok {
			return unwrapped
		}
	}

	args := make([]string, len(tokens))
	for i, t := range tokens {
		args[i] = t.value
	}

	effectiveCwd := strings.TrimSpace(cwd)
	if effectiveCwd == "" {
		effectiveCwd = strings.TrimSpace(projectRoot)
	}

	cc := ClassifiedCommand{
		CommandWord:         cmdWord,
		DestinationClass:    DestLocal,
		Kind:                KindNone,
		Tokens:              tokens,
		Args:                args,
		Heredocs:            seg.heredocs,
		Herestrings:         seg.herestrings,
		HasPipedStdin:       seg.hasPipedStdin,
		EffectiveWorkingDir: effectiveCwd,
	}

	classifyExecutable(&cc, effectiveCwd, projectRoot)

	if cc.Kind == KindNone {
		cc.DestinationClass = DestLocal
		return []ClassifiedCommand{cc}
	}

	if denylist != nil && cc.Destination != "" && denylist.IsPrivateDestination(cc.Destination) {
		cc.DestinationClass = DestPrivate
	} else {
		cc.DestinationClass = DestPublic
	}

	return []ClassifiedCommand{cc}
}

func unparseableClassified(cmdWord, reason, reasonCode string) []ClassifiedCommand {
	return []ClassifiedCommand{
		{
			CommandWord:       cmdWord,
			DestinationClass:  DestPublic,
			Kind:              KindPublish,
			Unparseable:       true,
			UnparseableReason: reason,
			ReasonCode:        reasonCode,
		},
	}
}

func classifyShellDashC(cmdWord string, seg parsedSegment, tokens []shellToken, cwd, projectRoot string, denylist *Denylist, depth int) ([]ClassifiedCommand, bool) {
	inner, isDashC, dynamicErr := extractShellDashCScript(tokens)
	if !isDashC {
		return nil, false
	}
	if dynamicErr != "" {
		return unparseableClassified(cmdWord, dynamicErr, ReasonDynamicContent), true
	}
	innerSegs, parseErr := splitShellSegments(inner)
	if parseErr != "" {
		return unparseableClassified(cmdWord, parseErr, ReasonUnparseableCommand), true
	}
	var out []ClassifiedCommand
	for _, iseg := range innerSegs {
		if seg.hasPipedStdin {
			iseg.hasPipedStdin = true
		}
		if len(seg.heredocs) > 0 && len(iseg.heredocs) == 0 {
			iseg.heredocs = seg.heredocs
		}
		if len(seg.herestrings) > 0 && len(iseg.herestrings) == 0 {
			iseg.herestrings = seg.herestrings
		}
		out = append(out, classifySegment(iseg, cwd, projectRoot, denylist, depth+1)...)
	}
	return out, true
}

func classifyExecutable(cc *ClassifiedCommand, cwd, projectRoot string) {
	args := cc.Args
	switch cc.CommandWord {
	case "gh":
		classifyGH(cc, args, cwd, projectRoot)
	case "glab":
		classifyGLab(cc, args, cwd, projectRoot)
	case "git":
		classifyGit(cc, args, cwd, projectRoot)
	case "npm", "yarn", "pnpm":
		classifyNodeRegistry(cc, args)
	case "cargo":
		classifyCargo(cc, args)
	case "twine":
		classifyTwine(cc, args)
	case "docker", "podman", "nerdctl":
		classifyContainerPush(cc, args)
	case "gem":
		classifyGem(cc, args)
	case "curl":
		classifyCurl(cc, args)
	case "wget":
		classifyWget(cc, args)
	case "http", "https", "xh":
		classifyHTTPie(cc, args)
	case "web_search", "web_fetch", "fetch_url", "lynx", "w3m":
		cc.Kind = KindQuery
		cc.Destination = firstURLArg(args[1:])
		if cc.Destination == "" {
			cc.Destination = cc.CommandWord
		}
	}
}

func classifyGH(cc *ClassifiedCommand, args []string, cwd, projectRoot string) {
	sub, action, ok := forgeSubcommandAndAction(cc, args)
	if !ok {
		return
	}

	switch sub {
	case "issue":
		if action == "create" || action == "comment" || action == "edit" {
			cc.Kind = KindPublish
		}
	case "pr":
		if action == "create" || action == "comment" || action == "edit" || action == "review" {
			cc.Kind = KindPublish
		}
	case "release":
		if action == "create" || action == "edit" || action == "upload" {
			cc.Kind = KindPublish
		}
	case "gist":
		if action == "create" || action == "edit" {
			cc.Kind = KindPublish
		}
	case "api":
		if isForgeAPIWrite(args[2:]) {
			cc.Kind = KindPublish
		} else {
			cc.Kind = KindQuery
		}
	case "search":
		cc.Kind = KindQuery
	default:
		return
	}

	if cc.Kind == KindNone {
		return
	}

	repo := extractFlagValue(args[1:], "-R", "--repo")
	if repo != "" {
		if strings.Contains(repo, "://") || strings.Contains(repo, ".") {
			cc.Destination = repo
		} else {
			cc.Destination = "github.com/" + strings.TrimPrefix(repo, "/")
		}
		return
	}
	if remoteURL := resolveGitRemoteURL(cwd, projectRoot, "origin"); remoteURL != "" {
		cc.Destination = remoteURL
		return
	}
	cc.Destination = "github.com"
}

func classifyGLab(cc *ClassifiedCommand, args []string, cwd, projectRoot string) {
	sub, action, ok := forgeSubcommandAndAction(cc, args)
	if !ok {
		return
	}

	switch sub {
	case "issue", "mr":
		if action == "create" || action == "note" || action == "update" || action == "comment" {
			cc.Kind = KindPublish
		}
	case "release":
		if action == "create" || action == "upload" {
			cc.Kind = KindPublish
		}
	case "api":
		if isForgeAPIWrite(args[2:]) {
			cc.Kind = KindPublish
		} else {
			cc.Kind = KindQuery
		}
	default:
		return
	}

	if cc.Kind == KindNone {
		return
	}

	repo := extractFlagValue(args[1:], "-R", "--repo")
	if repo != "" {
		if strings.Contains(repo, "://") || strings.Contains(repo, ".") {
			cc.Destination = repo
		} else {
			cc.Destination = "gitlab.com/" + strings.TrimPrefix(repo, "/")
		}
		return
	}
	if remoteURL := resolveGitRemoteURL(cwd, projectRoot, "origin"); remoteURL != "" {
		cc.Destination = remoteURL
		return
	}
	cc.Destination = "gitlab.com"
}

func isForgeAPIWrite(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-X" || a == "--method":
			if i+1 < len(args) {
				m := strings.ToUpper(args[i+1])
				if m == "POST" || m == "PUT" || m == "PATCH" || m == "DELETE" {
					return true
				}
				i++
			}
		case strings.HasPrefix(a, "--method="):
			m := strings.ToUpper(strings.TrimPrefix(a, "--method="))
			if m == "POST" || m == "PUT" || m == "PATCH" || m == "DELETE" {
				return true
			}
		case a == "-f" || a == "-F" || a == "--field" || a == "--raw-field" || a == "--input" ||
			strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-F") ||
			strings.HasPrefix(a, "--field=") || strings.HasPrefix(a, "--raw-field=") ||
			strings.HasPrefix(a, "--input="):
			return true
		}
	}
	return false
}

func classifyGit(cc *ClassifiedCommand, args []string, cwd, projectRoot string) {
	effectiveDir := cwd
	idx := 1
	for idx < len(args) {
		a := args[idx]
		if a == "-C" && idx+1 < len(args) {
			effectiveDir = resolveGitDir(effectiveDir, args[idx+1])
			idx += 2
			continue
		}
		if strings.HasPrefix(a, "-C") && len(a) > 2 {
			effectiveDir = resolveGitDir(effectiveDir, a[2:])
			idx++
			continue
		}
		if (a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace") && idx+1 < len(args) {
			idx += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			idx++
			continue
		}
		break
	}

	if idx >= len(args) {
		return
	}
	sub := args[idx]
	cc.Subcommand = sub
	if sub != "push" {
		return
	}

	cc.Kind = KindPublish
	cc.EffectiveWorkingDir = effectiveDir

	// Find remote argument after "push".
	remote := ""
	if repoFlag := extractFlagValue(args[idx+1:], "--repo"); repoFlag != "" {
		remote = repoFlag
	} else {
		for i := idx + 1; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				if i+1 < len(args) {
					remote = args[i+1]
				}
				break
			}
			if a == "-o" || a == "--push-option" || a == "--receive-pack" || a == "--exec" || a == "--repo" {
				i++
				continue
			}
			if strings.HasPrefix(a, "-") {
				continue
			}
			remote = a
			break
		}
	}

	if remote == "" {
		remote = "origin"
	}

	if looksLikeGitURL(remote) {
		cc.Destination = remote
		return
	}
	cc.Destination = resolveGitRemoteURL(effectiveDir, projectRoot, remote)
}

func resolveGitDir(effectiveDir, dir string) string {
	switch {
	case filepath.IsAbs(dir), effectiveDir == "":
		return dir
	default:
		return filepath.Join(effectiveDir, dir)
	}
}

func looksLikeGitURL(s string) bool {
	return strings.Contains(s, "://") || (strings.Contains(s, "@") && strings.Contains(s, ":"))
}

func classifyNodeRegistry(cc *ClassifiedCommand, args []string) {
	if len(args) < 2 {
		return
	}
	if args[1] != "publish" {
		return
	}
	markRegistryPublish(cc, args, "registry.npmjs.org")
}

func classifyCargo(cc *ClassifiedCommand, args []string) {
	if len(args) < 2 || args[1] != "publish" {
		return
	}
	markRegistryPublish(cc, args, "crates.io")
}

func classifyTwine(cc *ClassifiedCommand, args []string) {
	if len(args) < 2 || args[1] != "upload" {
		return
	}
	cc.Subcommand = "upload"
	cc.Kind = KindPublish
	reg := extractFlagValue(args[2:], "--repository-url", "--repository", "-r")
	if reg != "" {
		cc.Destination = reg
	} else {
		cc.Destination = "upload.pypi.org"
	}
}

func classifyContainerPush(cc *ClassifiedCommand, args []string) {
	if !markPushPublish(cc, args) {
		return
	}
	image := firstPositionalArg(args[2:], map[string]bool{"--platform": true})
	cc.Destination = containerImageRegistry(image)
}

func containerImageRegistry(image string) string {
	if image == "" {
		return "registry-1.docker.io"
	}
	parts := strings.SplitN(image, "/", 2)
	if len(parts) == 2 && (strings.Contains(parts[0], ".") || strings.Contains(parts[0], ":") || parts[0] == "localhost") {
		return image
	}
	return "registry-1.docker.io/" + image
}

func classifyGem(cc *ClassifiedCommand, args []string) {
	if !markPushPublish(cc, args) {
		return
	}
	host := extractFlagValue(args[2:], "--host")
	if host != "" {
		cc.Destination = host
	} else {
		cc.Destination = "rubygems.org"
	}
}

func classifyCurl(cc *ClassifiedCommand, args []string) {
	cc.Kind = KindQuery
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-d" || a == "--data" || a == "--data-raw" || a == "--data-binary" ||
			a == "--data-urlencode" || a == "--data-ascii" || a == "--json" ||
			a == "-F" || a == "--form" || a == "--form-string" ||
			a == "-T" || a == "--upload-file":
			cc.Kind = KindPublish
			i++
		case strings.HasPrefix(a, "-d") && len(a) > 2 && !strings.HasPrefix(a, "--"),
			strings.HasPrefix(a, "-F") && len(a) > 2 && !strings.HasPrefix(a, "--"),
			strings.HasPrefix(a, "-T") && len(a) > 2 && !strings.HasPrefix(a, "--"),
			strings.HasPrefix(a, "--data="), strings.HasPrefix(a, "--data-raw="),
			strings.HasPrefix(a, "--data-binary="), strings.HasPrefix(a, "--data-urlencode="),
			strings.HasPrefix(a, "--data-ascii="), strings.HasPrefix(a, "--json="),
			strings.HasPrefix(a, "--form="), strings.HasPrefix(a, "--form-string="),
			strings.HasPrefix(a, "--upload-file="):
			cc.Kind = KindPublish
		case a == "-X" || a == "--request":
			if i+1 < len(args) {
				m := strings.ToUpper(args[i+1])
				if m == "POST" || m == "PUT" || m == "PATCH" {
					cc.Kind = KindPublish
				}
				i++
			}
		case strings.HasPrefix(a, "--request="):
			m := strings.ToUpper(strings.TrimPrefix(a, "--request="))
			if m == "POST" || m == "PUT" || m == "PATCH" {
				cc.Kind = KindPublish
			}
		}
	}
	cc.Destination = firstURLArg(args[1:])
}

func classifyWget(cc *ClassifiedCommand, args []string) {
	cc.Kind = KindQuery
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--post-data" || a == "--post-file" || a == "--body-data" || a == "--body-file":
			cc.Kind = KindPublish
			i++
		case strings.HasPrefix(a, "--post-data="), strings.HasPrefix(a, "--post-file="),
			strings.HasPrefix(a, "--body-data="), strings.HasPrefix(a, "--body-file="):
			cc.Kind = KindPublish
		case a == "--method":
			if i+1 < len(args) {
				m := strings.ToUpper(args[i+1])
				if m == "POST" || m == "PUT" || m == "PATCH" {
					cc.Kind = KindPublish
				}
				i++
			}
		case strings.HasPrefix(a, "--method="):
			m := strings.ToUpper(strings.TrimPrefix(a, "--method="))
			if m == "POST" || m == "PUT" || m == "PATCH" {
				cc.Kind = KindPublish
			}
		}
	}
	cc.Destination = firstURLArg(args[1:])
}

func classifyHTTPie(cc *ClassifiedCommand, args []string) {
	cc.Kind = KindQuery
	for _, a := range args[1:] {
		upper := strings.ToUpper(a)
		if upper == "POST" || upper == "PUT" || upper == "PATCH" {
			cc.Kind = KindPublish
			break
		}
	}
	cc.Destination = firstURLArg(args[1:])
}

func firstURLArg(args []string) string {
	for _, a := range args {
		if strings.HasPrefix(a, "http://") || strings.HasPrefix(a, "https://") ||
			strings.HasPrefix(a, "ftp://") || strings.HasPrefix(a, "sftp://") {
			return a
		}
	}
	return ""
}

func firstPositionalArg(args []string, valueFlags map[string]bool) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" && i+1 < len(args) {
			return args[i+1]
		}
		if valueFlags[a] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return ""
}

func extractFlagValue(args []string, names ...string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		for _, name := range names {
			if a == name && i+1 < len(args) {
				return args[i+1]
			}
			if strings.HasPrefix(a, name+"=") {
				return strings.TrimPrefix(a, name+"=")
			}
		}
	}
	return ""
}

// resolveGitRemoteURL reads `.git/config` (supporting linked worktrees) to resolve remoteName to its URL.
func resolveGitRemoteURL(cwd, projectRoot, remoteName string) string {
	candidates := make([]string, 0, 2)
	if strings.TrimSpace(cwd) != "" {
		candidates = append(candidates, cwd)
	}
	if strings.TrimSpace(projectRoot) != "" && projectRoot != cwd {
		candidates = append(candidates, projectRoot)
	}

	for _, start := range candidates {
		configPaths := findGitConfigPaths(start)
		for _, cfgPath := range configPaths {
			data, err := fileutil.ReadFile(cfgPath)
			if err != nil {
				continue
			}
			if urlVal := parseGitConfigRemoteURL(string(data), remoteName); urlVal != "" {
				return urlVal
			}
		}
	}
	return ""
}

func findGitConfigPaths(startDir string) []string {
	dir := filepath.Clean(startDir)
	for {
		dotGit := filepath.Join(dir, ".git")
		info, err := fileutil.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				return []string{filepath.Join(dotGit, "config")}
			}
			// Linked worktree: `.git` is a file containing `gitdir: <path>`.
			if content, readErr := fileutil.ReadFile(dotGit); readErr == nil {
				line := strings.TrimSpace(string(content))
				if strings.HasPrefix(line, "gitdir:") {
					gitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
					if !filepath.IsAbs(gitDir) {
						gitDir = filepath.Join(dir, gitDir)
					}
					var pathsOut []string
					pathsOut = append(pathsOut, filepath.Join(gitDir, "config"))
					if commonBytes, cErr := fileutil.ReadFile(filepath.Join(gitDir, "commondir")); cErr == nil {
						common := strings.TrimSpace(string(commonBytes))
						if !filepath.IsAbs(common) {
							common = filepath.Join(gitDir, common)
						}
						pathsOut = append(pathsOut, filepath.Join(common, "config"))
					}
					return pathsOut
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil
}

func parseGitConfigRemoteURL(content, remoteName string) string {
	targetHeader := strings.ToLower(`[remote "` + remoteName + `"]`)
	inSection := false
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inSection = strings.ToLower(line) == targetHeader
			continue
		}
		if !inSection {
			continue
		}
		if eq := strings.Index(line, "="); eq > 0 {
			key := strings.ToLower(strings.TrimSpace(line[:eq]))
			val := strings.TrimSpace(line[eq+1:])
			if key == "url" && val != "" {
				return val
			}
		}
	}
	return ""
}

// unwrapLeadingWrappers strips leading env assignments, env, sudo, command, nohup, exec, time, nice, and timeout wrappers.
func unwrapLeadingWrappers(tokens []shellToken) []shellToken {
	i := 0
	for i < len(tokens) {
		val := tokens[i].value
		if val == "" {
			i++
			continue
		}
		if isEnvAssignment(val) {
			i++
			continue
		}
		base := filepath.Base(val)
		switch base {
		case "env":
			i++
			for i < len(tokens) {
				t := tokens[i].value
				if t == "--" {
					i++
					break
				}
				if t == "-u" || t == "-C" || t == "-S" {
					i += 2
					continue
				}
				if strings.HasPrefix(t, "-") || isEnvAssignment(t) {
					i++
					continue
				}
				break
			}
		case "sudo":
			i++
			for i < len(tokens) {
				t := tokens[i].value
				if t == "--" {
					i++
					break
				}
				if t == "-u" || t == "-g" || t == "-C" || t == "-h" || t == "-p" || t == "-r" || t == "-t" || t == "-U" {
					i += 2
					continue
				}
				if strings.HasPrefix(t, "-") {
					i++
					continue
				}
				break
			}
		case "command", "nohup", "exec", "time":
			i++
			for i < len(tokens) && strings.HasPrefix(tokens[i].value, "-") {
				i++
			}
		case "nice":
			i++
			for i < len(tokens) {
				t := tokens[i].value
				if t == "-n" {
					i += 2
					continue
				}
				if strings.HasPrefix(t, "-") {
					i++
					continue
				}
				break
			}
		case "timeout":
			i++
			for i < len(tokens) && strings.HasPrefix(tokens[i].value, "-") {
				t := tokens[i].value
				if t == "-k" || t == "-s" {
					i += 2
					continue
				}
				i++
			}
			// Skip duration positional arg.
			if i < len(tokens) {
				i++
			}
		default:
			return tokens[i:]
		}
	}
	return nil
}

func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for idx, ch := range name {
		if idx == 0 {
			if (ch < 'a' || ch > 'z') && (ch < 'A' || ch > 'Z') && ch != '_' {
				return false
			}
		} else {
			if (ch < 'a' || ch > 'z') && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && ch != '_' {
				return false
			}
		}
	}
	return true
}

func isShellInterpreter(cmdWord string) bool {
	switch cmdWord {
	case "sh", "bash", "zsh", "dash", "ksh":
		return true
	default:
		return false
	}
}

func extractShellDashCScript(tokens []shellToken) (script string, isDashC bool, dynamicErr string) {
	for i := 1; i < len(tokens); i++ {
		t := tokens[i].value
		if t == "--" {
			return "", false, ""
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 && !strings.HasPrefix(t, "--") {
			if strings.ContainsRune(t[1:], 'c') {
				if i+1 >= len(tokens) {
					return "", true, "shell -c missing script argument"
				}
				next := tokens[i+1]
				if next.hasDynamicExpansion {
					return "", true, "shell -c script contains dynamic expansion"
				}
				return next.value, true, ""
			}
			continue
		}
		return "", false, ""
	}
	return "", false, ""
}

// splitShellSegments splits a shell command line into pipeline/list segments while tracking
// quotes, dynamic expansions, heredocs, and herestrings.
func splitShellSegments(input string) ([]parsedSegment, string) {
	p := &shellSegmentParser{input: input, n: len(input)}
	return p.parse()
}

type shellSegmentParser struct {
	input             string
	n                 int
	i                 int
	segments          []parsedSegment
	cur               parsedSegment
	pendingHeredocs   []*heredocBlock
	nextHasPipedStdin bool
}

func (p *shellSegmentParser) flushSegment() {
	if len(p.cur.tokens) > 0 || len(p.cur.heredocs) > 0 || len(p.cur.herestrings) > 0 {
		p.segments = append(p.segments, p.cur)
	}
	p.cur = parsedSegment{hasPipedStdin: p.nextHasPipedStdin}
	p.nextHasPipedStdin = false
}

func (p *shellSegmentParser) readPendingHeredocBodies() string {
	for _, hd := range p.pendingHeredocs {
		var bodyLines []string
		foundEnd := false
		for p.i < p.n {
			lineEnd := strings.IndexByte(p.input[p.i:], '\n')
			var line string
			if lineEnd < 0 {
				line = p.input[p.i:]
				p.i = p.n
			} else {
				line = p.input[p.i : p.i+lineEnd]
				p.i += lineEnd + 1
			}
			cmpLine := line
			if hd.stripTabs {
				cmpLine = strings.TrimLeft(line, "\t")
			}
			if strings.TrimRight(cmpLine, "\r") == hd.delimiter {
				foundEnd = true
				break
			}
			bodyLines = append(bodyLines, line)
		}
		if !foundEnd {
			return "unterminated heredoc delimiter: " + hd.delimiter
		}
		hd.body = strings.Join(bodyLines, "\n")
		p.cur.heredocs = append(p.cur.heredocs, *hd)
	}
	p.pendingHeredocs = nil
	return ""
}

func (p *shellSegmentParser) consumeHereRedirect() string {
	if p.i+2 < p.n && p.input[p.i+2] == '<' {
		p.i += 3
		for p.i < p.n && (p.input[p.i] == ' ' || p.input[p.i] == '\t') {
			p.i++
		}
		tok, nextIdx, errMsg := readShellToken(p.input, p.i)
		if errMsg != "" {
			return errMsg
		}
		p.i = nextIdx
		p.cur.herestrings = append(p.cur.herestrings, herestringBlock{
			value:               tok.value,
			hasDynamicExpansion: tok.hasDynamicExpansion,
		})
		return ""
	}

	p.i += 2
	stripTabs := false
	if p.i < p.n && p.input[p.i] == '-' {
		stripTabs = true
		p.i++
	}
	for p.i < p.n && (p.input[p.i] == ' ' || p.input[p.i] == '\t') {
		p.i++
	}
	delimTok, nextIdx, errMsg := readShellToken(p.input, p.i)
	if errMsg != "" {
		return errMsg
	}
	if delimTok.value == "" {
		return "missing heredoc delimiter"
	}
	p.i = nextIdx
	quoted := strings.ContainsAny(delimTok.raw, `'"\`)
	p.pendingHeredocs = append(p.pendingHeredocs, &heredocBlock{
		delimiter: delimTok.value,
		stripTabs: stripTabs,
		quoted:    quoted,
	})
	return ""
}

func (p *shellSegmentParser) parse() ([]parsedSegment, string) {
	for p.i < p.n {
		ch := p.input[p.i]

		switch {
		case ch == ' ' || ch == '\t' || ch == '\r':
			p.i++
		case ch == '\n':
			p.i++
			if len(p.pendingHeredocs) > 0 {
				if errMsg := p.readPendingHeredocBodies(); errMsg != "" {
					return nil, errMsg
				}
			}
			p.flushSegment()
		case ch == '#':
			for p.i < p.n && p.input[p.i] != '\n' {
				p.i++
			}
		case ch == ';':
			p.i++
			p.flushSegment()
		case ch == '&' && p.i+1 < p.n && p.input[p.i+1] == '&':
			p.i += 2
			p.flushSegment()
		case ch == '|':
			if p.i+1 < p.n && p.input[p.i+1] == '|' {
				p.i += 2
				p.flushSegment()
				continue
			}
			p.i++
			p.nextHasPipedStdin = true
			p.flushSegment()
		case ch == '<' && p.i+1 < p.n && p.input[p.i+1] == '<':
			if errMsg := p.consumeHereRedirect(); errMsg != "" {
				return nil, errMsg
			}
		default:
			tok, nextIdx, errMsg := readShellToken(p.input, p.i)
			if errMsg != "" {
				return nil, errMsg
			}
			p.i = nextIdx
			p.cur.tokens = append(p.cur.tokens, tok)
		}
	}

	if len(p.pendingHeredocs) > 0 {
		return nil, "unterminated heredoc delimiter: " + p.pendingHeredocs[0].delimiter
	}
	p.flushSegment()
	return p.segments, ""
}

type shellTokenReader struct {
	input      string
	n          int
	i          int
	val        strings.Builder
	raw        strings.Builder
	inSingle   bool
	inDouble   bool
	sawSingle  bool
	sawOther   bool
	hasDynamic bool
}

func readShellToken(input string, start int) (shellToken, int, string) {
	r := &shellTokenReader{input: input, n: len(input), i: start}
	return r.read()
}

func (r *shellTokenReader) read() (shellToken, int, string) {
	for r.i < r.n {
		switch {
		case r.inSingle:
			r.stepSingleQuote()
		case r.inDouble:
			r.stepDoubleQuote()
		default:
			if r.isTerminator() {
				return r.finish()
			}
			r.stepUnquoted()
		}
	}
	return r.finish()
}

func (r *shellTokenReader) stepSingleQuote() {
	ch := r.input[r.i]
	r.raw.WriteByte(ch)
	if ch == '\'' {
		r.inSingle = false
		r.i++
		return
	}
	r.val.WriteByte(ch)
	r.i++
}

func (r *shellTokenReader) stepDoubleQuote() {
	ch := r.input[r.i]
	r.raw.WriteByte(ch)
	if ch == '"' {
		r.inDouble = false
		r.i++
		return
	}
	if ch == '\\' && r.i+1 < r.n {
		next := r.input[r.i+1]
		r.raw.WriteByte(next)
		if next == '"' || next == '\\' || next == '$' || next == '`' {
			r.val.WriteByte(next)
		} else {
			r.val.WriteByte(ch)
			r.val.WriteByte(next)
		}
		r.i += 2
		return
	}
	if (ch == '$' && isShellExpansionStart(r.input, r.i)) || ch == '`' {
		r.hasDynamic = true
	}
	r.val.WriteByte(ch)
	r.i++
}

func (r *shellTokenReader) isTerminator() bool {
	ch := r.input[r.i]
	if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == ';' || ch == '|' {
		return true
	}
	if ch == '&' && r.i+1 < r.n && r.input[r.i+1] == '&' {
		return true
	}
	return ch == '<' && r.i+1 < r.n && r.input[r.i+1] == '<'
}

func (r *shellTokenReader) stepUnquoted() {
	ch := r.input[r.i]
	switch ch {
	case '\'':
		r.sawSingle = true
		r.inSingle = true
		r.raw.WriteByte(ch)
		r.i++
	case '"':
		r.sawOther = true
		r.inDouble = true
		r.raw.WriteByte(ch)
		r.i++
	case '\\':
		r.sawOther = true
		r.raw.WriteByte(ch)
		if r.i+1 < r.n {
			r.raw.WriteByte(r.input[r.i+1])
			r.val.WriteByte(r.input[r.i+1])
			r.i += 2
			return
		}
		r.i++
	default:
		r.sawOther = true
		if (ch == '$' && isShellExpansionStart(r.input, r.i)) || ch == '`' {
			r.hasDynamic = true
		}
		r.raw.WriteByte(ch)
		r.val.WriteByte(ch)
		r.i++
	}
}

func (r *shellTokenReader) finish() (shellToken, int, string) {
	if r.inSingle {
		return shellToken{}, r.i, "unclosed single quote"
	}
	if r.inDouble {
		return shellToken{}, r.i, "unclosed double quote"
	}
	return shellToken{
		raw:                 r.raw.String(),
		value:               r.val.String(),
		singleQuoted:        r.sawSingle && !r.sawOther,
		hasDynamicExpansion: r.hasDynamic,
	}, r.i, ""
}

// isShellExpansionStart reports whether input[pos] == '$' initiates a shell variable or command substitution.
func isShellExpansionStart(input string, pos int) bool {
	if pos+1 >= len(input) {
		return false
	}
	next := input[pos+1]
	if next == '(' || next == '{' {
		return true
	}
	if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || next == '_' {
		return true
	}
	// Positional / special shell parameters ($1, $@, $*, $?, $!).
	if (next >= '0' && next <= '9') || next == '@' || next == '*' {
		return true
	}
	return false
}

// containsUnescapedShellExpansion checks an unquoted heredoc body for dynamic shell expansions.
func containsUnescapedShellExpansion(body string) bool {
	for i := 0; i < len(body); i++ {
		if body[i] == '\\' {
			i++
			continue
		}
		if body[i] == '`' {
			return true
		}
		if body[i] == '$' && isShellExpansionStart(body, i) {
			return true
		}
	}
	return false
}
