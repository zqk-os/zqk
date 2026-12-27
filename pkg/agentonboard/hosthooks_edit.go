package agentonboard

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Host hook edit actions.
const (
	HostHookActionAdd     = "add"
	HostHookActionRemove  = "remove"
	HostHookActionEnable  = "enable"
	HostHookActionDisable = "disable"
)

const defaultHostHookTimeout = 30

// HostHookEditRequest selects a handler by catalogue Name, or by Event plus an exact
// Command (and Matcher, when the handler has one).
type HostHookEditRequest struct {
	Action  string
	Vendor  string
	Scope   string
	Name    string
	Event   string
	Matcher string
	Command string
	Timeout float64
}

// HostHookFileChange is one file an edit rewrites. Diff is redacted.
type HostHookFileChange struct {
	File     string `json:"file"`
	Scope    string `json:"scope"`
	Settings bool   `json:"settings"`
	Diff     string `json:"diff"`
	path     string
	after    []byte
	mode     fileutil.FileMode
}

// Path is the absolute file path the change writes.
func (c HostHookFileChange) Path() string { return c.path }

// HostHookEditPlan describes what an edit would do; nothing is written until
// ApplyHostHookEdit runs it.
type HostHookEditPlan struct {
	Action  string               `json:"action"`
	Vendor  string               `json:"vendor"`
	Scope   string               `json:"scope"`
	Name    string               `json:"name,omitempty"`
	Event   string               `json:"event"`
	Matcher string               `json:"matcher,omitempty"`
	Summary string               `json:"summary,omitempty"`
	Matched int                  `json:"matched"`
	Changed bool                 `json:"changed"`
	Note    string               `json:"note,omitempty"`
	Changes []HostHookFileChange `json:"changes"`
}

type hostHookTarget struct {
	byName  bool
	event   string
	matcher string
	sub     string
	command string
	entry   HostHookCatalogEntry
}

func (t hostHookTarget) matches(event, matcher, command string) bool {
	if event != t.event {
		return false
	}
	if t.byName {
		return hostHookSubcommand(command) == t.sub
	}
	return matcher == t.matcher && command == t.command
}

type hostHookFile struct {
	layer   hostHookLayer
	before  []byte
	existed bool
	mode    fileutil.FileMode
	doc     *hjDocument
}

type hostHookEditor struct {
	paths  HostHookPaths
	req    HostHookEditRequest
	target hostHookTarget
	files  []*hostHookFile
	stash  *hostHookStashFile
	plan   *HostHookEditPlan
}

// PlanHostHookEdit computes an idempotent edit of one host settings scope.
func PlanHostHookEdit(p HostHookPaths, req HostHookEditRequest) (*HostHookEditPlan, error) {
	target, err := resolveHostHookTarget(req)
	if err != nil {
		return nil, err
	}
	e := &hostHookEditor{paths: p, req: req, target: target}
	if err := e.load(); err != nil {
		return nil, err
	}
	e.plan = &HostHookEditPlan{
		Action: req.Action, Vendor: req.Vendor, Scope: req.Scope, Name: req.Name,
		Event: target.event, Matcher: target.matcher, Changes: []HostHookFileChange{},
	}
	if err := e.run(); err != nil {
		return nil, err
	}
	if err := e.finish(); err != nil {
		return nil, err
	}
	return e.plan, nil
}

func resolveHostHookTarget(req HostHookEditRequest) (hostHookTarget, error) {
	switch req.Action {
	case HostHookActionAdd, HostHookActionRemove, HostHookActionEnable, HostHookActionDisable:
	default:
		return hostHookTarget{}, errfmt.Errorf("unknown hook action %q", req.Action)
	}
	if req.Scope == "" {
		return hostHookTarget{}, errfmt.Errorf("--scope is required (want %s)", strings.Join(HostHookScopes(req.Vendor), ", "))
	}
	if req.Name != "" {
		if req.Event != "" || req.Command != "" || req.Matcher != "" {
			return hostHookTarget{}, errfmt.Errorf("pass either a catalogue name or --event/--matcher/--command, not both")
		}
		entry, ok := LookupHostHookCatalog(req.Vendor, req.Name)
		if !ok {
			return hostHookTarget{}, errfmt.Errorf("%s has no catalogue hook %q (want %s)", req.Vendor, req.Name, catalogNames(req.Vendor))
		}
		return hostHookTarget{byName: true, event: entry.Event, matcher: entry.Matcher, sub: entry.Subcommand, entry: entry}, nil
	}
	if req.Event == "" || strings.TrimSpace(req.Command) == "" {
		return hostHookTarget{}, errfmt.Errorf("pass a catalogue name (%s) or both --event and --command", catalogNames(req.Vendor))
	}
	return hostHookTarget{event: req.Event, matcher: req.Matcher, command: req.Command}, nil
}

func catalogNames(vendor string) string {
	var names []string
	for _, e := range HostHookCatalog(vendor) {
		names = append(names, e.Name)
	}
	return strings.Join(names, ", ")
}

func (e *hostHookEditor) load() error {
	layers, err := hostHookLayers(e.req.Vendor, e.req.Scope, e.paths)
	if err != nil {
		return err
	}
	files, err := expandHostHookLayer(layers[0])
	if err != nil {
		return err
	}
	for _, l := range files {
		f, err := loadHostHookFile(l)
		if err != nil {
			return err
		}
		e.files = append(e.files, f)
	}
	e.stash, err = loadHostHookStash(e.paths, e.req.Scope)
	return err
}

func loadHostHookFile(l hostHookLayer) (*hostHookFile, error) {
	f := &hostHookFile{layer: l, mode: 0o644}
	data, err := fileutil.ReadFile(l.path)
	if err != nil && !fileutil.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		f.before, f.existed = data, true
		if info, statErr := fileutil.Stat(l.path); statErr == nil {
			f.mode = info.Mode().Perm()
		}
	}
	f.doc, err = parseHostSettingsJSON(f.before)
	if err != nil {
		return nil, errfmt.Errorf("refusing to edit %s: invalid JSON: %w", l.display, err)
	}
	if hooks := f.doc.root.get("hooks"); hooks != nil && hooks.kind != hjObject {
		return nil, errfmt.Errorf(`refusing to edit %s: "hooks" must be an object`, l.display)
	}
	return f, nil
}

func (e *hostHookEditor) run() error {
	switch e.req.Action {
	case HostHookActionAdd:
		return e.add()
	case HostHookActionRemove:
		e.remove()
		return nil
	case HostHookActionDisable:
		return e.disable()
	default:
		return e.enable()
	}
}

// hostHookHit is a handler located in a settings file.
type hostHookHit struct {
	file *hostHookFile
	node *hjNode
}

func (e *hostHookEditor) activeHits() []hostHookHit {
	var hits []hostHookHit
	for _, f := range e.files {
		walkHostHookHandlers(f.doc.root, f.layer.format, func(event, matcher string, h *hjNode) {
			if e.target.matches(event, matcher, h.get("command").str()) {
				hits = append(hits, hostHookHit{file: f, node: h})
			}
		})
	}
	return hits
}

func (e *hostHookEditor) stashedIndexes() []int {
	var idx []int
	for i, s := range e.stash.stash.Disabled {
		if s.Vendor != e.req.Vendor || s.Scope != e.req.Scope {
			continue
		}
		node, err := parseHostSettingsJSON(s.Handler)
		if err == nil && e.target.matches(s.Event, s.Matcher, node.root.get("command").str()) {
			idx = append(idx, i)
		}
	}
	return idx
}

func (e *hostHookEditor) add() error {
	if hits := e.activeHits(); len(hits) > 0 {
		e.plan.Matched = len(hits)
		e.plan.Note = "already present in " + hits[0].file.layer.display
		e.plan.Summary = hostHookSummary(hits[0].node.get("command").str())
		return nil
	}
	if idx := e.stashedIndexes(); len(idx) > 0 {
		e.plan.Matched = len(idx)
		e.plan.Note = "present but disabled; run `agent hook enable` to restore it"
		return nil
	}
	handler, err := e.newHandler()
	if err != nil {
		return err
	}
	f := e.writeTarget()
	insertHostHookHandler(f.doc.root, f.layer, e.target.event, e.target.matcher, handler)
	e.plan.Summary = hostHookSummary(handler.get("command").str())
	return nil
}

// writeTarget is the file new handlers go to: the only file, or Grok's zqk.json.
func (e *hostHookEditor) writeTarget() *hostHookFile {
	for _, f := range e.files {
		if filepath.Base(f.layer.path) == grokHostHookWriteFile || f.layer.vendor != HostHookVendorGrokBuild {
			return f
		}
	}
	l := e.files[0].layer
	l.path = filepath.Join(filepath.Dir(l.path), grokHostHookWriteFile)
	l.display = strings.TrimSuffix(l.display, filepath.Base(e.files[0].layer.path)) + grokHostHookWriteFile
	f := &hostHookFile{layer: l, mode: 0o644, doc: &hjDocument{root: newHJObject(), indent: "  ", trailingNewline: true}}
	e.files = append(e.files, f)
	return f
}

func (e *hostHookEditor) newHandler() (*hjNode, error) {
	var handler map[string]any
	if e.target.byName {
		root := e.paths.ProjectRoot
		if e.req.Scope == HostHookScopeUser {
			root = ""
		}
		handler = e.target.entry.handler(root)
		if handler == nil {
			return nil, errfmt.Errorf("catalogue hook %q has no handler", e.req.Name)
		}
	} else {
		handler = map[string]any{"command": e.target.command, "timeout": float64(defaultHostHookTimeout)}
		if e.req.Vendor == HostHookVendorCursor {
			if e.target.matcher != "" {
				handler["matcher"] = e.target.matcher
			}
		} else {
			handler["type"] = "command"
		}
	}
	if e.req.Timeout > 0 {
		handler["timeout"] = e.req.Timeout
	}
	return hjFromAny(handler)
}

func (e *hostHookEditor) remove() {
	removed := e.removeActive()
	idx := e.stashedIndexes()
	e.dropStashed(idx)
	e.plan.Matched = removed + len(idx)
	if e.plan.Matched == 0 {
		e.plan.Note = "not present"
	}
}

func (e *hostHookEditor) removeActive() int {
	n := 0
	for _, f := range e.files {
		n += len(removeHostHookHandlers(f.doc.root, f.layer.format, e.matchAndNote))
	}
	return n
}

func (e *hostHookEditor) notePlanSummary(h *hjNode) {
	if e.plan.Summary == "" {
		e.plan.Summary = hostHookSummary(h.get("command").str())
	}
}

func (e *hostHookEditor) dropStashed(idx []int) {
	for i := len(idx) - 1; i >= 0; i-- {
		d := e.stash.stash.Disabled
		e.stash.stash.Disabled = append(d[:idx[i]], d[idx[i]+1:]...)
	}
}

func (e *hostHookEditor) disable() error {
	var parked []hostHookStashEntry
	for _, f := range e.files {
		for _, r := range removeHostHookHandlers(f.doc.root, f.layer.format, e.matchAndNote) {
			raw, err := encodeHostHookNode(r.node)
			if err != nil {
				return err
			}
			parked = append(parked, hostHookStashEntry{
				Vendor: e.req.Vendor, Scope: e.req.Scope, File: f.layer.display,
				Event: r.event, Matcher: r.matcher, Handler: raw,
			})
		}
	}
	e.stash.stash.Disabled = append(e.stash.stash.Disabled, parked...)
	e.plan.Matched = len(parked)
	if len(parked) > 0 {
		return nil
	}
	if len(e.stashedIndexes()) > 0 {
		e.plan.Note = "already disabled"
		return nil
	}
	return errfmt.Errorf("no %s %s-scope handler matches; nothing to disable", e.req.Vendor, e.req.Scope)
}

func (e *hostHookEditor) matchAndNote(event, matcher string, h *hjNode) bool {
	if e.target.matches(event, matcher, h.get("command").str()) {
		e.notePlanSummary(h)
		return true
	}
	return false
}

func (e *hostHookEditor) enable() error {
	idx := e.stashedIndexes()
	if len(idx) == 0 {
		if len(e.activeHits()) > 0 {
			e.plan.Note = "already enabled"
			return nil
		}
		return errfmt.Errorf("no disabled %s %s-scope handler matches; use `agent hook add`", e.req.Vendor, e.req.Scope)
	}
	for _, i := range idx {
		s := e.stash.stash.Disabled[i]
		node, err := parseHostSettingsJSON(s.Handler)
		if err != nil {
			return err
		}
		f := e.fileFor(s.File)
		insertHostHookHandler(f.doc.root, f.layer, s.Event, s.Matcher, node.root.detach())
		e.notePlanSummary(node.root)
	}
	e.dropStashed(idx)
	e.plan.Matched = len(idx)
	return nil
}

func (e *hostHookEditor) fileFor(display string) *hostHookFile {
	for _, f := range e.files {
		if f.layer.display == display {
			return f
		}
	}
	return e.writeTarget()
}

// finish renders every file whose bytes changed into the plan.
func (e *hostHookEditor) finish() error {
	for _, f := range e.files {
		after, err := f.doc.encode()
		if err != nil {
			return err
		}
		if !f.existed && len(bytes.TrimSpace(f.before)) == 0 && isEmptyHostHookDoc(f.doc) {
			continue
		}
		e.addChange(f.layer.display, f.layer.path, true, f.before, after, f.mode)
	}
	after, err := e.stash.encode()
	if err != nil {
		return err
	}
	if !e.stash.existed && len(e.stash.stash.Disabled) == 0 {
		return nil
	}
	e.addChange(e.stash.display, e.stash.path, false, e.stash.before, after, 0o600)
	return nil
}

func isEmptyHostHookDoc(d *hjDocument) bool { return len(d.root.keys) == 0 }

func (e *hostHookEditor) addChange(display, path string, settings bool, before, after []byte, mode fileutil.FileMode) {
	if bytes.Equal(before, after) {
		return
	}
	e.plan.Changed = true
	e.plan.Changes = append(e.plan.Changes, HostHookFileChange{
		File: display, Scope: e.req.Scope, Settings: settings,
		Diff: unifiedLineDiff(display, redactHostHookText(before), redactHostHookText(after)),
		path: path, after: after, mode: mode,
	})
}

// ApplyHostHookEdit writes every planned change atomically, keeping file modes.
func ApplyHostHookEdit(plan *HostHookEditPlan) error {
	for _, c := range plan.Changes {
		if err := fileutil.EnsureDir(filepath.Dir(c.path)); err != nil {
			return err
		}
		if err := fileutil.WriteFileAtomic(c.path, c.after, c.mode); err != nil {
			return errfmt.Errorf("write %s: %w", c.File, err)
		}
	}
	return nil
}

var reHostHookEnvLine = regexp.MustCompile(`^(\s*"[A-Z_][A-Z0-9_]*"\s*:\s*)"(?:[^"\\]|\\.)*"`)

// redactHostHookText masks environment values in settings text before it is shown:
// upper-case JSON string members (env blocks), shell assignments inside commands,
// and anything secretpatterns recognises.
func redactHostHookText(data []byte) []byte {
	lines := strings.SplitAfter(string(data), "\n")
	for i, line := range lines {
		line = reHostHookEnvLine.ReplaceAllString(line, `${1}"`+secretpatterns.RedactedValue+`"`)
		lines[i] = RedactHostHookCommand(line)
	}
	return []byte(strings.Join(lines, ""))
}

// walkHostHookHandlers visits every handler in a settings tree.
func walkHostHookHandlers(root *hjNode, format string, visit func(event, matcher string, h *hjNode)) {
	hooks := root.get("hooks")
	if hooks == nil || hooks.kind != hjObject {
		return
	}
	for i, event := range hooks.keys {
		for _, item := range hooks.vals[i].vals {
			if format == hostHookFormatFlat {
				visit(event, item.get("matcher").str(), item)
				continue
			}
			if inner := item.get("hooks"); inner != nil {
				for _, h := range inner.vals {
					visit(event, item.get("matcher").str(), h)
				}
			}
		}
	}
}

type removedHostHook struct {
	event   string
	matcher string
	node    *hjNode
}

// removeHostHookHandlers deletes handlers pred selects, pruning matcher groups,
// event keys and the hooks object they leave empty.
func removeHostHookHandlers(root *hjNode, format string, pred func(event, matcher string, h *hjNode) bool) []removedHostHook {
	hooks := root.get("hooks")
	if hooks == nil || hooks.kind != hjObject {
		return nil
	}
	var removed []removedHostHook
	for i := len(hooks.keys) - 1; i >= 0; i-- {
		event, list := hooks.keys[i], hooks.vals[i]
		got := removeFromEventList(list, format, event, pred)
		if len(got) > 0 && len(list.vals) == 0 {
			hooks.del(event)
		}
		removed = append(got, removed...)
	}
	if len(removed) > 0 && len(hooks.keys) == 0 {
		root.del("hooks")
	}
	return removed
}

func removeFromEventList(list *hjNode, format, event string, pred func(event, matcher string, h *hjNode) bool) []removedHostHook {
	var removed []removedHostHook
	if list.kind != hjArray {
		return nil
	}
	for j := len(list.vals) - 1; j >= 0; j-- {
		item := list.vals[j]
		matcher := item.get("matcher").str()
		if format == hostHookFormatFlat {
			if pred(event, matcher, item) {
				list.removeAt(j)
				removed = append([]removedHostHook{{event, matcher, item}}, removed...)
			}
			continue
		}
		inner := item.get("hooks")
		if inner == nil || inner.kind != hjArray {
			continue
		}
		for k := len(inner.vals) - 1; k >= 0; k-- {
			if h := inner.vals[k]; pred(event, matcher, h) {
				inner.removeAt(k)
				removed = append([]removedHostHook{{event, matcher, h}}, removed...)
			}
		}
		if len(inner.vals) == 0 {
			list.removeAt(j)
		}
	}
	return removed
}

// insertHostHookHandler files handler under event (and matcher). Matcher-group hosts
// reuse the first group with the same matcher; Cursor appends a flat entry.
func insertHostHookHandler(root *hjNode, l hostHookLayer, event, matcher string, handler *hjNode) {
	if l.format == hostHookFormatFlat && root.get("version") == nil {
		root.prepend("version", &hjNode{kind: hjScalar, raw: []byte("1")})
	}
	hooks := root.get("hooks")
	if hooks == nil {
		hooks = newHJObject()
		root.set("hooks", hooks)
	}
	list := hooks.get(event)
	if list == nil || list.kind != hjArray {
		list = &hjNode{kind: hjArray}
		hooks.set(event, list)
	}
	if l.format == hostHookFormatFlat {
		list.push(handler)
		return
	}
	for _, group := range list.vals {
		if inner := group.get("hooks"); inner != nil && inner.kind == hjArray && group.get("matcher").str() == matcher {
			inner.push(handler)
			return
		}
	}
	group := newHJObject()
	group.set("hooks", &hjNode{kind: hjArray, vals: []*hjNode{handler}})
	if matcher != "" {
		group.set("matcher", &hjNode{kind: hjScalar, raw: mustEncodeJSONString(matcher)})
	}
	list.push(group)
}

func mustEncodeJSONString(s string) []byte {
	raw, err := encodeJSONScalar(s)
	if err != nil {
		return []byte(fmt.Sprintf("%q", s))
	}
	return raw
}
