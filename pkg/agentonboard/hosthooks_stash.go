package agentonboard

import (
	"bytes"
	"encoding/json"
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// hostHookStashRel is where `agent hook disable` parks handlers. Host settings
// formats have no per-handler off switch, so a disabled handler is moved out of the
// settings file verbatim and restored by `agent hook enable`.
var hostHookStashRel = filepath.ToSlash(paths.AgentRuntimeRel("host_hooks_disabled.json"))

type hostHookStashEntry struct {
	Vendor  string          `json:"vendor"`
	Scope   string          `json:"scope"`
	File    string          `json:"file"`
	Event   string          `json:"event"`
	Matcher string          `json:"matcher,omitempty"`
	Handler json.RawMessage `json:"handler"`
}

type hostHookStash struct {
	Version  int                  `json:"version"`
	Disabled []hostHookStashEntry `json:"disabled"`
}

type hostHookStashFile struct {
	path    string
	display string
	before  []byte
	existed bool
	stash   hostHookStash
}

// stashScopeRoot maps a settings scope to the stash that records it: user-scope
// handlers park under the home directory, project and local ones in the project.
func stashScopeRoot(scope string) string {
	if scope == HostHookScopeUser {
		return HostHookScopeUser
	}
	return HostHookScopeProject
}

func loadHostHookStash(p HostHookPaths, scope string) (*hostHookStashFile, error) {
	abs, display := p.resolve(stashScopeRoot(scope), hostHookStashRel)
	f := &hostHookStashFile{path: abs, display: display, stash: hostHookStash{Version: 1}}
	data, err := fileutil.ReadFile(abs)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return f, nil
		}
		return nil, err
	}
	f.before, f.existed = data, true
	if len(bytes.TrimSpace(data)) == 0 {
		return f, nil
	}
	if err := json.Unmarshal(data, &f.stash); err != nil {
		return nil, errfmt.Errorf("read %s: %w", display, err)
	}
	return f, nil
}

func (f *hostHookStashFile) encode() ([]byte, error) {
	if f.stash.Disabled == nil {
		f.stash.Disabled = []hostHookStashEntry{}
	}
	return marshalIndentedJSONLine(f.stash)
}

type hostHookStashes struct {
	user, project *hostHookStashFile
}

func loadHostHookStashes(p HostHookPaths) (*hostHookStashes, error) {
	user, err := loadHostHookStash(p, HostHookScopeUser)
	if err != nil {
		return nil, err
	}
	project, err := loadHostHookStash(p, HostHookScopeProject)
	if err != nil {
		return nil, err
	}
	return &hostHookStashes{user: user, project: project}, nil
}

// handlersFor returns the parked handlers that belong to layer l.
func (s *hostHookStashes) handlersFor(l hostHookLayer) []HostHookHandler {
	f := s.project
	if l.scope == HostHookScopeUser {
		f = s.user
	}
	var out []HostHookHandler
	for _, e := range f.stash.Disabled {
		if e.Vendor != l.vendor || e.Scope != l.scope || e.File != l.display {
			continue
		}
		node, err := parseHostSettingsJSON(e.Handler)
		if err != nil {
			continue
		}
		h := hostHookHandlerFromNode(e.Event, e.Matcher, node.root)
		h.Disabled = true
		out = append(out, h)
	}
	annotateHostHookHandlers(l.vendor, out)
	return out
}

// encodeHostHookNode renders n compactly with its key order intact.
func encodeHostHookNode(n *hjNode) (json.RawMessage, error) {
	doc := &hjDocument{root: n.detach()}
	return doc.encode()
}
