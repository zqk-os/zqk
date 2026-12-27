package agentonboard

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Host hook scopes accepted by `agent hook list|show|add|remove|enable|disable|doctor`.
const (
	HostHookScopeUser    = "user"
	HostHookScopeProject = "project"
	HostHookScopeLocal   = "local"
)

// Agent hosts whose lifecycle hook settings the CLI inspects and edits.
const (
	HostHookVendorClaudeCode = "claude_code"
	HostHookVendorCursor     = "cursor"
	HostHookVendorGrokBuild  = "grok_build"
)

const grokHostHookWriteFile = "zqk.json"

// HostHookVendors returns the managed hosts in report order.
func HostHookVendors() []string {
	return []string{HostHookVendorClaudeCode, HostHookVendorCursor, HostHookVendorGrokBuild}
}

// HostHookScopes returns the scopes vendor supports, broadest first.
func HostHookScopes(vendor string) []string {
	if vendor == HostHookVendorClaudeCode {
		return []string{HostHookScopeUser, HostHookScopeProject, HostHookScopeLocal}
	}
	return []string{HostHookScopeUser, HostHookScopeProject}
}

// HostHookPaths anchors project and user settings files.
type HostHookPaths struct {
	ProjectRoot string
	HomeDir     string
}

// HostHookHandler is one command handler wired to a host lifecycle event. Command is
// redacted; literal environment values never leave this package.
type HostHookHandler struct {
	Event    string   `json:"event"`
	Matcher  string   `json:"matcher,omitempty"`
	Type     string   `json:"type,omitempty"`
	Name     string   `json:"name,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Command  string   `json:"command"`
	Timeout  *float64 `json:"timeout,omitempty"`
	Disabled bool     `json:"disabled,omitempty"`
	raw      string
}

// HostHookSource is one settings file a host loads hooks from.
type HostHookSource struct {
	Vendor          string            `json:"vendor"`
	Scope           string            `json:"scope"`
	File            string            `json:"file"`
	CompatOf        string            `json:"compat_of,omitempty"`
	Exists          bool              `json:"exists"`
	Error           string            `json:"error,omitempty"`
	DisableAllHooks bool              `json:"disable_all_hooks,omitempty"`
	EnvKeys         []string          `json:"env_keys,omitempty"`
	Handlers        []HostHookHandler `json:"handlers"`
	path            string
	format          string
}

const (
	hostHookFormatGroups = "groups"
	hostHookFormatFlat   = "flat"
)

type hostHookLayer struct {
	vendor   string
	scope    string
	path     string
	display  string
	format   string
	compatOf string
	dir      bool
}

func (p HostHookPaths) resolve(scope, rel string) (abs, display string) {
	if scope == HostHookScopeUser {
		return filepath.Join(p.HomeDir, filepath.FromSlash(rel)), "~/" + rel
	}
	return filepath.Join(p.ProjectRoot, filepath.FromSlash(rel)), rel
}

func (p HostHookPaths) layer(vendor, scope, rel, format string) hostHookLayer {
	abs, display := p.resolve(scope, rel)
	return hostHookLayer{vendor: vendor, scope: scope, path: abs, display: display, format: format}
}

// hostHookLayers lists the native settings layers for vendor; scope "" means all.
func hostHookLayers(vendor, scope string, p HostHookPaths) ([]hostHookLayer, error) {
	var layers []hostHookLayer
	switch vendor {
	case HostHookVendorClaudeCode:
		layers = []hostHookLayer{
			p.layer(vendor, HostHookScopeUser, ".claude/settings.json", hostHookFormatGroups),
			p.layer(vendor, HostHookScopeProject, ".claude/settings.json", hostHookFormatGroups),
			p.layer(vendor, HostHookScopeLocal, ".claude/settings.local.json", hostHookFormatGroups),
		}
	case HostHookVendorCursor:
		layers = []hostHookLayer{
			p.layer(vendor, HostHookScopeUser, ".cursor/hooks.json", hostHookFormatFlat),
			p.layer(vendor, HostHookScopeProject, ".cursor/hooks.json", hostHookFormatFlat),
		}
	case HostHookVendorGrokBuild:
		for _, s := range []string{HostHookScopeUser, HostHookScopeProject} {
			l := p.layer(vendor, s, ".grok/hooks", hostHookFormatGroups)
			l.dir = true
			layers = append(layers, l)
		}
	default:
		return nil, errfmt.Errorf("unsupported agent host %q (want %s)", vendor, strings.Join(HostHookVendors(), ", "))
	}
	if scope == "" {
		return layers, nil
	}
	for _, l := range layers {
		if l.scope == scope {
			return []hostHookLayer{l}, nil
		}
	}
	return nil, errfmt.Errorf("%s has no %q hook scope (want %s)", vendor, scope, strings.Join(HostHookScopes(vendor), ", "))
}

// grokCompatLayers are the Claude Code and Cursor files Grok Build also loads.
func grokCompatLayers(scope string, p HostHookPaths) []hostHookLayer {
	var out []hostHookLayer
	for _, vendor := range []string{HostHookVendorClaudeCode, HostHookVendorCursor} {
		layers, err := hostHookLayers(vendor, scope, p)
		if err != nil {
			continue
		}
		for _, l := range layers {
			l.vendor = HostHookVendorGrokBuild
			l.compatOf = vendor
			out = append(out, l)
		}
	}
	return out
}

// expandHostHookLayer turns a Grok hooks directory into one layer per *.json file, or
// the zqk-owned write target when the directory holds none.
func expandHostHookLayer(l hostHookLayer) ([]hostHookLayer, error) {
	if !l.dir {
		return []hostHookLayer{l}, nil
	}
	entries, err := fileutil.ReadDir(l.path)
	if err != nil && !fileutil.IsNotExist(err) {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		names = []string{grokHostHookWriteFile}
	}
	sort.Strings(names)
	out := make([]hostHookLayer, 0, len(names))
	for _, name := range names {
		f := l
		f.dir = false
		f.path = filepath.Join(l.path, name)
		f.display = l.display + "/" + name
		out = append(out, f)
	}
	return out, nil
}

// LoadHostHooks reads every hook source for vendors (all managed hosts when empty).
// Grok Build sources include the Claude Code and Cursor files it loads for compatibility.
// Disabled handlers parked by `agent hook disable` are attached to their source.
func LoadHostHooks(p HostHookPaths, vendors []string) ([]HostHookSource, error) {
	if len(vendors) == 0 {
		vendors = HostHookVendors()
	}
	stashed, err := loadHostHookStashes(p)
	if err != nil {
		return nil, err
	}
	var out []HostHookSource
	for _, vendor := range vendors {
		layers, err := hostHookLayers(vendor, "", p)
		if err != nil {
			return nil, err
		}
		if vendor == HostHookVendorGrokBuild {
			layers = append(layers, grokCompatLayers("", p)...)
		}
		for _, dirLayer := range layers {
			files, err := expandHostHookLayer(dirLayer)
			if err != nil {
				return nil, err
			}
			for _, l := range files {
				src := readHostHookSource(l)
				if l.compatOf == "" {
					src.Handlers = append(src.Handlers, stashed.handlersFor(l)...)
				}
				out = append(out, src)
			}
		}
	}
	return out, nil
}

func readHostHookSource(l hostHookLayer) HostHookSource {
	src := HostHookSource{
		Vendor: l.vendor, Scope: l.scope, File: l.display, CompatOf: l.compatOf,
		Handlers: []HostHookHandler{}, path: l.path, format: l.format,
	}
	data, err := fileutil.ReadFile(l.path)
	if err != nil {
		if !fileutil.IsNotExist(err) {
			src.Exists = true
			src.Error = err.Error()
		}
		return src
	}
	src.Exists = true
	doc, err := parseHostSettingsJSON(data)
	if err != nil {
		src.Error = "invalid JSON: " + err.Error()
		return src
	}
	if disabled, ok := doc.root.get("disableAllHooks").boolean(); ok {
		src.DisableAllHooks = disabled
	}
	if env := doc.root.get("env"); env != nil && env.kind == hjObject {
		src.EnvKeys = append([]string(nil), env.keys...)
	}
	handlers, err := parseHostHookHandlers(doc.root, l.format)
	if err != nil {
		src.Error = err.Error()
	}
	src.Handlers = append(src.Handlers, handlers...)
	annotateHostHookHandlers(l.vendorForCatalog(), src.Handlers)
	return src
}

func (l hostHookLayer) vendorForCatalog() string {
	if l.compatOf != "" {
		return l.compatOf
	}
	return l.vendor
}

func parseHostHookHandlers(root *hjNode, format string) ([]HostHookHandler, error) {
	hooks := root.get("hooks")
	if hooks == nil {
		return nil, nil
	}
	if hooks.kind != hjObject {
		return nil, errfmt.Errorf(`"hooks" must be an object`)
	}
	var out []HostHookHandler
	for i, event := range hooks.keys {
		list := hooks.vals[i]
		if list.kind != hjArray {
			return out, errfmt.Errorf("hooks.%s must be an array", event)
		}
		for _, item := range list.vals {
			if item.kind != hjObject {
				return out, errfmt.Errorf("hooks.%s entries must be objects", event)
			}
			if format == hostHookFormatFlat {
				out = append(out, hostHookHandlerFromNode(event, item.get("matcher").str(), item))
				continue
			}
			inner := item.get("hooks")
			if inner == nil || inner.kind != hjArray {
				return out, errfmt.Errorf("hooks.%s matcher groups need a \"hooks\" array", event)
			}
			for _, h := range inner.vals {
				out = append(out, hostHookHandlerFromNode(event, item.get("matcher").str(), h))
			}
		}
	}
	return out, nil
}

func hostHookHandlerFromNode(event, matcher string, n *hjNode) HostHookHandler {
	raw := n.get("command").str()
	h := HostHookHandler{
		Event: event, Matcher: matcher, Type: n.get("type").str(),
		Command: RedactHostHookCommand(raw), Summary: hostHookSummary(raw), raw: raw,
	}
	if t, ok := n.get("timeout").number(); ok {
		h.Timeout = &t
	}
	return h
}

var (
	reHostHookAssign  = regexp.MustCompile(`(^|[\s;&|("])([A-Za-z_][A-Za-z0-9_]*)=(\\"(?:[^"\\]|\\[^"])*\\"|"(?:[^"\\]|\\.)*"|'[^']*'|[^\s;&|)"]+)`)
	reHostHookSummary = regexp.MustCompile(`agent hook [a-z][a-z-]*[^;&|\n]*`)
)

// RedactHostHookCommand hides literal values assigned in a hook command line
// (NAME=value becomes NAME=[REDACTED]) plus anything secretpatterns recognises. Values
// that only expand other variables ($VAR, "${VAR:-...}", $(...)) are kept so the
// command stays readable.
func RedactHostHookCommand(cmd string) string {
	out := reHostHookAssign.ReplaceAllStringFunc(cmd, func(m string) string {
		parts := reHostHookAssign.FindStringSubmatch(m)
		value := strings.TrimLeft(parts[3], `"'\`)
		if strings.HasPrefix(value, "$") {
			return m
		}
		return parts[1] + parts[2] + "=" + secretpatterns.RedactedValue
	})
	return secretpatterns.RedactText(out)
}

// hostHookSummary extracts the `agent hook <sub> ...` invocation from a zqk handler.
func hostHookSummary(cmd string) string {
	return strings.TrimSpace(reHostHookSummary.FindString(cmd))
}

// hostHookSubcommand returns the zqk hook subcommand a handler runs, or "".
func hostHookSubcommand(cmd string) string {
	fields := strings.Fields(hostHookSummary(cmd))
	if len(fields) < 3 {
		return ""
	}
	return fields[2]
}

// hostHookVendorArg returns the --vendor value passed to a zqk hook handler.
func hostHookVendorArg(cmd string) string {
	fields := strings.Fields(hostHookSummary(cmd))
	for i, f := range fields {
		if f == "--vendor" && i+1 < len(fields) {
			return strings.Trim(fields[i+1], `"'`)
		}
		if v, ok := strings.CutPrefix(f, "--vendor="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

func annotateHostHookHandlers(vendor string, handlers []HostHookHandler) {
	for i := range handlers {
		if entry, ok := hostHookCatalogMatch(vendor, handlers[i].Event, handlers[i].raw); ok {
			handlers[i].Name = entry.Name
		}
	}
}
