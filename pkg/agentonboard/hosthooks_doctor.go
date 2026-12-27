package agentonboard

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Host hook doctor finding codes.
const (
	HostHookFindingInvalidConfig     = "invalid_config"
	HostHookFindingUnknownEvent      = "unknown_event"
	HostHookFindingMissingExecutable = "missing_executable"
	HostHookFindingDuplicate         = "duplicate_handler"
	HostHookFindingStacked           = "stacked_handlers"
	HostHookFindingNoTimeout         = "no_timeout"
	HostHookFindingAbsolutePath      = "absolute_path"
	HostHookFindingMisrouted         = "misrouted_output"
)

// HostHookFinding is one problem doctor reports.
type HostHookFinding struct {
	Code     string   `json:"code"`
	Severity string   `json:"severity"`
	Vendor   string   `json:"vendor"`
	Files    []string `json:"files"`
	Event    string   `json:"event,omitempty"`
	Matcher  string   `json:"matcher,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Message  string   `json:"message"`
}

// HostHookDoctorReport is the result of DiagnoseHostHooks.
type HostHookDoctorReport struct {
	Vendors  []string          `json:"vendors"`
	Sources  int               `json:"sources_checked"`
	Handlers int               `json:"handlers_checked"`
	Findings []HostHookFinding `json:"findings"`
}

// HostHookDoctorOptions configures DiagnoseHostHooks; LookPath defaults to exec.LookPath.
type HostHookDoctorOptions struct {
	Paths    HostHookPaths
	Vendors  []string
	LookPath func(string) (string, error)
}

type doctorHandler struct {
	src HostHookSource
	h   HostHookHandler
}

// DiagnoseHostHooks checks every hook source for vendors and reports problems.
func DiagnoseHostHooks(opts HostHookDoctorOptions) (*HostHookDoctorReport, error) {
	if opts.LookPath == nil {
		opts.LookPath = exec.LookPath
	}
	vendors := opts.Vendors
	if len(vendors) == 0 {
		vendors = HostHookVendors()
	}
	sources, err := LoadHostHooks(opts.Paths, vendors)
	if err != nil {
		return nil, err
	}
	report := &HostHookDoctorReport{Vendors: vendors, Findings: []HostHookFinding{}}
	for _, vendor := range vendors {
		report.diagnoseVendor(opts, vendor, sources)
	}
	return report, nil
}

func (r *HostHookDoctorReport) add(f HostHookFinding) {
	r.Findings = append(r.Findings, f)
}

func (r *HostHookDoctorReport) diagnoseVendor(opts HostHookDoctorOptions, vendor string, sources []HostHookSource) {
	var merged []doctorHandler
	for _, src := range sources {
		if src.Vendor != vendor || !src.Exists {
			continue
		}
		r.Sources++
		if src.Error != "" {
			r.add(HostHookFinding{Code: HostHookFindingInvalidConfig, Severity: "error", Vendor: vendor,
				Files: []string{src.File}, Message: src.Error})
		}
		for _, h := range src.Handlers {
			if h.Disabled {
				continue
			}
			merged = append(merged, doctorHandler{src: src, h: h})
			if src.CompatOf == "" {
				r.Handlers++
				r.checkHandler(opts, vendor, src, h)
			}
		}
	}
	r.checkRouting(vendor, merged)
	r.checkGrouping(vendor, merged, HostHookFindingDuplicate, duplicateKey)
	r.checkGrouping(vendor, merged, HostHookFindingStacked, stackedKey)
}

func (r *HostHookDoctorReport) handlerFinding(code, severity, vendor string, src HostHookSource, h HostHookHandler, msg string) {
	r.add(HostHookFinding{Code: code, Severity: severity, Vendor: vendor, Files: []string{src.File},
		Event: h.Event, Matcher: h.Matcher, Summary: h.Summary, Message: msg})
}

func (r *HostHookDoctorReport) checkHandler(opts HostHookDoctorOptions, vendor string, src HostHookSource, h HostHookHandler) {
	if !isKnownHostHookEvent(vendor, h.Event) {
		r.handlerFinding(HostHookFindingUnknownEvent, "warning", vendor, src, h,
			fmt.Sprintf("%s does not fire %q; known events: %s", vendor, h.Event, strings.Join(HostHookKnownEvents(vendor), ", ")))
	}
	if h.Type != "" && h.Type != "command" {
		return
	}
	if h.Timeout == nil {
		r.handlerFinding(HostHookFindingNoTimeout, "warning", vendor, src, h, "handler has no timeout; the host default may cut it off or let it hang")
	}
	if missing := missingHostHookExecutable(opts, h.raw); missing != "" {
		r.handlerFinding(HostHookFindingMissingExecutable, "error", vendor, src, h, missing)
	}
	if abs := hardcodedAbsolutePath(h.raw); abs != "" {
		r.handlerFinding(HostHookFindingAbsolutePath, "warning", vendor, src, h,
			fmt.Sprintf("command hard-codes %s; prefer a project-dir variable (a ${VAR:-/path} fallback is fine)", abs))
	}
	if want := expectedHookVendors(vendor); hostHookSubcommand(h.raw) != "" {
		if got := hostHookVendorArg(h.raw); got != "" && !containsString(want, got) {
			r.handlerFinding(HostHookFindingMisrouted, "error", vendor, src, h,
				fmt.Sprintf("handler emits the %s envelope but %s expects --vendor %s", got, vendor, strings.Join(want, " or ")))
		}
	}
}

func expectedHookVendors(vendor string) []string {
	if vendor == HostHookVendorGrokBuild {
		return []string{HostHookVendorGrokBuild, HostHookVendorClaudeCode}
	}
	return []string{vendor}
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// checkRouting flags pre-subagent handlers whose context never reaches the subagent.
func (r *HostHookDoctorReport) checkRouting(vendor string, merged []doctorHandler) {
	if vendor == HostHookVendorCursor {
		return
	}
	hasSubagentStart := false
	for _, d := range merged {
		if d.h.Event == "SubagentStart" && hostHookSubcommand(d.h.raw) == "pre-subagent" {
			hasSubagentStart = true
		}
	}
	for _, d := range merged {
		if d.src.CompatOf != "" || d.h.Event != "PreToolUse" || hostHookSubcommand(d.h.raw) != "pre-subagent" {
			continue
		}
		switch {
		case vendor == HostHookVendorGrokBuild:
			r.handlerFinding(HostHookFindingMisrouted, "error", vendor, d.src, d.h,
				"Grok Build's Task tool (spawn_subagent) never matches this PreToolUse hook; use the subagent-start hook")
		case !hasSubagentStart && !strings.Contains(d.h.raw, "--updated-input"):
			r.handlerFinding(HostHookFindingMisrouted, "error", vendor, d.src, d.h,
				"PreToolUse additionalContext reaches the launching agent, not the subagent; add the subagent-start hook or pass --updated-input")
		}
	}
}

func duplicateKey(d doctorHandler) string {
	if sub := hostHookSubcommand(d.h.raw); sub != "" {
		return d.h.Event + "\x00" + sub
	}
	return ""
}

func stackedKey(d doctorHandler) string {
	return d.h.Event + "\x00" + d.h.Matcher
}

// checkGrouping reports keys shared by more than one distinct command; hosts
// de-duplicate identical command strings, so those are not counted twice.
func (r *HostHookDoctorReport) checkGrouping(vendor string, merged []doctorHandler, code string, key func(doctorHandler) string) {
	groups := map[string][]doctorHandler{}
	var order []string
	for _, d := range merged {
		k := key(d)
		if k == "" {
			continue
		}
		if _, seen := groups[k]; !seen {
			order = append(order, k)
		}
		groups[k] = append(groups[k], d)
	}
	for _, k := range order {
		ds := groups[k]
		files, commands := distinctHandlerSources(ds)
		if commands < 2 {
			continue
		}
		f := HostHookFinding{Code: code, Severity: "warning", Vendor: vendor, Files: files,
			Event: ds[0].h.Event, Matcher: ds[0].h.Matcher}
		if code == HostHookFindingDuplicate {
			f.Summary = "agent hook " + hostHookSubcommand(ds[0].h.raw)
			f.Message = fmt.Sprintf("the same zqk hook is wired %d times on %s and runs once per entry", commands, f.Event)
		} else {
			f.Message = fmt.Sprintf("%d handlers run on %s %q; their outputs and decisions are merged", commands, f.Event, f.Matcher)
		}
		r.add(f)
	}
}

func distinctHandlerSources(ds []doctorHandler) (files []string, commands int) {
	seenCmd := map[string]bool{}
	seenFile := map[string]bool{}
	for _, d := range ds {
		if !seenCmd[d.h.raw] {
			seenCmd[d.h.raw] = true
			commands++
		}
		label := d.src.Scope + ":" + d.src.File
		if !seenFile[label] {
			seenFile[label] = true
			files = append(files, label)
		}
	}
	sort.Strings(files)
	return files, commands
}

// missingHostHookExecutable explains why a handler's program cannot run, or "".
func missingHostHookExecutable(opts HostHookDoctorOptions, cmd string) string {
	if hostHookSubcommand(cmd) != "" {
		if zqkBinaryResolvable(opts) {
			return ""
		}
		return fmt.Sprintf("no executable bin/%s in the project or its main git checkout, and %s is not on PATH", brand.ExecutableName(), brand.ExecutableName())
	}
	prog := leadingProgram(cmd)
	if prog == "" {
		return ""
	}
	if strings.Contains(prog, "/") {
		path := prog
		if !filepath.IsAbs(path) {
			path = filepath.Join(opts.Paths.ProjectRoot, path)
		}
		if isExecutableFile(path) {
			return ""
		}
		return fmt.Sprintf("%s is not an executable file", prog)
	}
	if _, err := opts.LookPath(prog); err != nil {
		return fmt.Sprintf("%s is not on PATH", prog)
	}
	return ""
}

func zqkBinaryResolvable(opts HostHookDoctorOptions) bool {
	exe := brand.ExecutableName()
	root := opts.Paths.ProjectRoot
	if isExecutableFile(filepath.Join(root, "bin", exe)) {
		return true
	}
	if main := mainCheckoutRoot(root); main != "" && isExecutableFile(filepath.Join(main, "bin", exe)) {
		return true
	}
	_, err := opts.LookPath(exe)
	return err == nil
}

// mainCheckoutRoot returns the primary checkout of a linked git worktree, or "".
func mainCheckoutRoot(root string) string {
	data, err := fileutil.ReadFile(filepath.Join(root, ".git"))
	if err != nil {
		return ""
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return ""
	}
	gitdir = filepath.Clean(strings.TrimSpace(gitdir))
	if idx := strings.Index(gitdir, string(filepath.Separator)+filepath.Join(".git", "worktrees")); idx >= 0 {
		return gitdir[:idx]
	}
	return ""
}

func isExecutableFile(path string) bool {
	info, err := fileutil.Stat(path)
	return err == nil && !info.IsDir() && info.Mode().Perm()&0o111 != 0
}

var hostHookShellWords = map[string]bool{
	"if": true, "then": true, "else": true, "fi": true, "exec": true, "env": true, "command": true,
	"[": true, "!": true, "{": true, "(": true, "do": true, "for": true, "while": true, "time": true,
}

// leadingProgram returns the first program a simple command runs, or "" when it is
// computed at run time ($VAR, $(...)) and cannot be checked statically.
func leadingProgram(cmd string) string {
	for _, tok := range strings.Fields(cmd) {
		tok = strings.TrimRight(tok, ";")
		if tok == "" || hostHookShellWords[tok] || reHostHookAssignToken.MatchString(tok) {
			continue
		}
		tok = strings.Trim(tok, `"'`)
		if strings.ContainsAny(tok, "$`") {
			return ""
		}
		return tok
	}
	return ""
}

var (
	reHostHookAssignToken = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	reHostHookVarDefault  = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*):?[-=+?][^{}]*\}`)
	reHostHookAbsPath     = regexp.MustCompile(`(?:^|[\s"'=:])(/[A-Za-z0-9._-][^\s"';|&)]*)`)
)

var hostHookSystemDirs = []string{"/bin/", "/usr/", "/dev/", "/etc/", "/sbin/", "/opt/", "/tmp/"}

// hardcodedAbsolutePath returns the first absolute path a command depends on outside
// ${VAR:-/fallback} defaults and system directories, or "".
func hardcodedAbsolutePath(cmd string) string {
	for {
		next := reHostHookVarDefault.ReplaceAllString(cmd, "$$$1")
		if next == cmd {
			break
		}
		cmd = next
	}
	for _, m := range reHostHookAbsPath.FindAllStringSubmatch(cmd, -1) {
		p := m[1]
		system := false
		for _, dir := range hostHookSystemDirs {
			if strings.HasPrefix(p+"/", dir) {
				system = true
				break
			}
		}
		if !system {
			return p
		}
	}
	return ""
}
