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
	raw           string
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
		return []ClassifiedCommand{
			{
				CommandWord:       "shell",
				DestinationClass:  DestPublic,
				Kind:              KindPublish,
				Unparseable:       true,
				UnparseableReason: "wrapper nesting depth exceeded",
				ReasonCode:        ReasonUnparseableCommand,
			},
		}
	}

	tokens := unwrapLeadingWrappers(seg.tokens)
	if len(tokens) == 0 {
		return nil
	}

	cmdWord := filepath.Base(tokens[0].value)

	// Unwrap shell -c wrappers (bash -c "...", sh -c "...", zsh -lc "...").
	if isShellInterpreter(cmdWord) {
		if inner, isDashC, dynamicErr := extractShellDashCScript(tokens); isDashC {
			if dynamicErr != "" {
				return []ClassifiedCommand{
					{
						CommandWord:       cmdWord,
						DestinationClass:  DestPublic,
						Kind:              KindPublish,
						Unparseable:       true,
						UnparseableReason: dynamicErr,
						ReasonCode:        ReasonDynamicContent,
					},
				}
			}
			innerSegs, parseErr := splitShellSegments(inner)
			if parseErr != "" {
				return []ClassifiedCommand{
					{
						CommandWord:       cmdWord,
						DestinationClass:  DestPublic,
						Kind:              KindPublish,
						Unparseable:       true,
						UnparseableReason: parseErr,
						ReasonCode:        ReasonUnparseableCommand,
					},
				}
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
			return out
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
	if len(args) < 2 {
		return
	}
	sub := args[1]
	cc.Subcommand = sub
	action := ""
	if len(args) >= 3 && !strings.HasPrefix(args[2], "-") {
		action = args[2]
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
	if len(args) < 2 {
		return
	}
	sub := args[1]
	cc.Subcommand = sub
	action := ""
	if len(args) >= 3 && !strings.HasPrefix(args[2], "-") {
		action = args[2]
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
			dir := args[idx+1]
			if filepath.IsAbs(dir) {
				effectiveDir = dir
			} else if effectiveDir != "" {
				effectiveDir = filepath.Join(effectiveDir, dir)
			} else {
				effectiveDir = dir
			}
			idx += 2
			continue
		}
		if strings.HasPrefix(a, "-C") && len(a) > 2 {
			dir := a[2:]
			if filepath.IsAbs(dir) {
				effectiveDir = dir
			} else if effectiveDir != "" {
				effectiveDir = filepath.Join(effectiveDir, dir)
			} else {
				effectiveDir = dir
			}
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
	cc.Subcommand = "publish"
	cc.Kind = KindPublish
	reg := extractFlagValue(args[2:], "--registry")
	if reg != "" {
		cc.Destination = reg
	} else {
		cc.Destination = "registry.npmjs.org"
	}
}

func classifyCargo(cc *ClassifiedCommand, args []string) {
	if len(args) < 2 || args[1] != "publish" {
		return
	}
	cc.Subcommand = "publish"
	cc.Kind = KindPublish
	reg := extractFlagValue(args[2:], "--registry")
	if reg != "" {
		cc.Destination = reg
	} else {
		cc.Destination = "crates.io"
	}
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
	if len(args) < 2 || args[1] != "push" {
		return
	}
	cc.Subcommand = "push"
	cc.Kind = KindPublish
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
	if len(args) < 2 || args[1] != "push" {
		return
	}
	cc.Subcommand = "push"
	cc.Kind = KindPublish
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
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_') {
				return false
			}
		} else {
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_') {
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
	var segments []parsedSegment
	var cur parsedSegment
	var pendingHeredocs []*heredocBlock

	n := len(input)
	i := 0
	nextHasPipedStdin := false

	flushSegment := func() {
		if len(cur.tokens) > 0 || len(cur.heredocs) > 0 || len(cur.herestrings) > 0 {
			segments = append(segments, cur)
		}
		cur = parsedSegment{hasPipedStdin: nextHasPipedStdin}
		nextHasPipedStdin = false
	}

	readPendingHeredocBodies := func() string {
		for _, hd := range pendingHeredocs {
			var bodyLines []string
			foundEnd := false
			for i < n {
				lineEnd := strings.IndexByte(input[i:], '\n')
				var line string
				if lineEnd < 0 {
					line = input[i:]
					i = n
				} else {
					line = input[i : i+lineEnd]
					i += lineEnd + 1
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
			cur.heredocs = append(cur.heredocs, *hd)
		}
		pendingHeredocs = nil
		return ""
	}

	for i < n {
		ch := input[i]

		// Skip horizontal whitespace.
		if ch == ' ' || ch == '\t' || ch == '\r' {
			i++
			continue
		}

		// Newline terminates command segment and consumes any pending heredoc bodies.
		if ch == '\n' {
			i++
			if len(pendingHeredocs) > 0 {
				if errMsg := readPendingHeredocBodies(); errMsg != "" {
					return nil, errMsg
				}
			}
			flushSegment()
			continue
		}

		// Comment until newline.
		if ch == '#' {
			for i < n && input[i] != '\n' {
				i++
			}
			continue
		}

		// List & pipeline operators.
		if ch == ';' {
			i++
			flushSegment()
			continue
		}
		if ch == '&' && i+1 < n && input[i+1] == '&' {
			i += 2
			flushSegment()
			continue
		}
		if ch == '|' {
			if i+1 < n && input[i+1] == '|' {
				i += 2
				flushSegment()
				continue
			}
			i++
			nextHasPipedStdin = true
			flushSegment()
			continue
		}

		// Herestring (<<<) and Heredoc (<< / <<-).
		if ch == '<' && i+1 < n && input[i+1] == '<' {
			if i+2 < n && input[i+2] == '<' {
				i += 3
				for i < n && (input[i] == ' ' || input[i] == '\t') {
					i++
				}
				tok, nextIdx, errMsg := readShellToken(input, i)
				if errMsg != "" {
					return nil, errMsg
				}
				i = nextIdx
				cur.herestrings = append(cur.herestrings, herestringBlock{
					value:               tok.value,
					hasDynamicExpansion: tok.hasDynamicExpansion,
				})
				continue
			}

			i += 2
			stripTabs := false
			if i < n && input[i] == '-' {
				stripTabs = true
				i++
			}
			for i < n && (input[i] == ' ' || input[i] == '\t') {
				i++
			}
			delimTok, nextIdx, errMsg := readShellToken(input, i)
			if errMsg != "" {
				return nil, errMsg
			}
			if delimTok.value == "" {
				return nil, "missing heredoc delimiter"
			}
			i = nextIdx
			quoted := strings.ContainsAny(delimTok.raw, `'"\`)
			pendingHeredocs = append(pendingHeredocs, &heredocBlock{
				delimiter: delimTok.value,
				stripTabs: stripTabs,
				quoted:    quoted,
			})
			continue
		}

		tok, nextIdx, errMsg := readShellToken(input, i)
		if errMsg != "" {
			return nil, errMsg
		}
		i = nextIdx
		cur.tokens = append(cur.tokens, tok)
	}

	if len(pendingHeredocs) > 0 {
		return nil, "unterminated heredoc delimiter: " + pendingHeredocs[0].delimiter
	}
	flushSegment()
	return segments, ""
}

func readShellToken(input string, start int) (shellToken, int, string) {
	n := len(input)
	i := start
	var val strings.Builder
	var raw strings.Builder
	inSingle := false
	inDouble := false
	sawSingle := false
	sawOther := false
	hasDynamic := false

	for i < n {
		ch := input[i]

		if inSingle {
			raw.WriteByte(ch)
			if ch == '\'' {
				inSingle = false
				i++
				continue
			}
			val.WriteByte(ch)
			i++
			continue
		}

		if inDouble {
			raw.WriteByte(ch)
			if ch == '"' {
				inDouble = false
				i++
				continue
			}
			if ch == '\\' && i+1 < n {
				next := input[i+1]
				raw.WriteByte(next)
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					val.WriteByte(next)
				} else {
					val.WriteByte(ch)
					val.WriteByte(next)
				}
				i += 2
				continue
			}
			if ch == '$' && isShellExpansionStart(input, i) {
				hasDynamic = true
			}
			if ch == '`' {
				hasDynamic = true
			}
			val.WriteByte(ch)
			i++
			continue
		}

		// Outside quotes: token terminators.
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == ';' || ch == '|' {
			break
		}
		if ch == '&' && i+1 < n && input[i+1] == '&' {
			break
		}
		if ch == '<' && i+1 < n && input[i+1] == '<' {
			break
		}

		if ch == '\'' {
			sawSingle = true
			inSingle = true
			raw.WriteByte(ch)
			i++
			continue
		}
		if ch == '"' {
			sawOther = true
			inDouble = true
			raw.WriteByte(ch)
			i++
			continue
		}
		if ch == '\\' {
			sawOther = true
			raw.WriteByte(ch)
			if i+1 < n {
				raw.WriteByte(input[i+1])
				val.WriteByte(input[i+1])
				i += 2
				continue
			}
			i++
			continue
		}

		sawOther = true
		if ch == '$' && isShellExpansionStart(input, i) {
			hasDynamic = true
		}
		if ch == '`' {
			hasDynamic = true
		}
		raw.WriteByte(ch)
		val.WriteByte(ch)
		i++
	}

	if inSingle {
		return shellToken{}, i, "unclosed single quote"
	}
	if inDouble {
		return shellToken{}, i, "unclosed double quote"
	}

	return shellToken{
		raw:                 raw.String(),
		value:               val.String(),
		singleQuoted:        sawSingle && !sawOther,
		hasDynamicExpansion: hasDynamic,
	}, i, ""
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
