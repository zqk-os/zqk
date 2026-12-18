// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"path/filepath"
	"strings"
)

// PathClass classifies a vendor filesystem path for purge planning.
type PathClass string

const (
	// PathClassDisposable may be removed with rm-style wipe when quiescent.
	PathClassDisposable PathClass = "disposable"
	// PathClassScrubInPlace must not be unlinked; content is scrubbed in place.
	PathClassScrubInPlace PathClass = "scrub_in_place"
	// PathClassNeverUnlink must never be deleted under any purge mode.
	PathClassNeverUnlink PathClass = "never_unlink"
)

// Vendor identifies a coding-agent host whose local data is catalogued.
type Vendor string

const (
	VendorAntigravity Vendor = "antigravity"
	VendorCursor      Vendor = "cursor"
	VendorClaude      Vendor = "claude"
)

const (
	goosDarwin = "darwin"
	goosLinux  = "linux"

	relGemini               = ".gemini"
	relCursor               = ".cursor"
	relClaude               = ".claude"
	relClaudeJSON           = ".claude.json"
	relConfig               = ".config"
	relLibraryAppSupport    = "Library/Application Support"
	relLibraryLogs          = "Library/Logs"
	antigravityRoot         = "antigravity"
	antigravityIDERoot      = "antigravity-ide"
	antigravityCLIRoot      = "antigravity-cli"
	antigravityBackupRoot   = "antigravity-backup"
	pathMCPConfigJSON       = "mcp_config.json"
	pathOnboardingJSON      = "onboarding.json"
	pathInstallationID      = "installation_id"
	pathMCPJSON             = "mcp.json"
	pathCLIConfigJSON       = "cli-config.json"
	pathAuthJSON            = "auth.json"
	pathCredentialsJSON     = ".credentials.json"
	pathSettingsJSON        = "settings.json"
	pathClaudeMD            = "CLAUDE.md"
	pathStateVSCDB          = "state.vscdb"
	pathLanguageServerLog   = "language_server.log"
	subdirBrain             = "brain"
	subdirConversations     = "conversations"
	subdirImplicit          = "implicit"
	subdirContextState      = "context_state"
	subdirKnowledge         = "knowledge"
	subdirLog               = "log"
	subdirLogs              = "logs"
	subdirChats             = "chats"
	subdirACPSessions       = "acp-sessions"
	subdirProjects          = "projects"
	subdirFileHistory       = "file-history"
	subdirTodos             = "todos"
	subdirTasks             = "tasks"
	subdirPlans             = "plans"
	subdirSessionEnv        = "session-env"
	subdirShellSnapshots    = "shell-snapshots"
	subdirPasteCache        = "paste-cache"
	subdirDebug             = "debug"
	subdirSkills            = "skills"
	subdirAgents            = "agents"
	subdirPlugins           = "plugins"
	subdirConfigProjects    = "config/projects"
	subdirUserGlobalStorage = "User/globalStorage"
	subdirWorkspaceStorage  = "User/workspaceStorage"
	productAntigravity      = "Antigravity"
	productAntigravityIDE   = "Antigravity IDE"
	productCursor           = "Cursor"
	fileCLILog              = "cli.log"
	fileHistoryJSONL        = "history.jsonl"
)

// PathEntry is one catalogued vendor path with its purge classification.
type PathEntry struct {
	Vendor Vendor
	Class  PathClass
	Path   string
}

// VendorPathCatalog is an OS-aware allowlist of disposable, scrub-in-place, and
// never-unlink paths for Antigravity, Cursor, and Claude Code.
type VendorPathCatalog struct {
	home    string
	goos    string
	entries []PathEntry
}

// NewVendorPathCatalog builds the vendor path catalog for home and GOOS.
// Unsupported GOOS values yield an empty catalog (fail closed for wipe planners).
func NewVendorPathCatalog(home, goos string) *VendorPathCatalog {
	c := &VendorPathCatalog{
		home: filepath.Clean(strings.TrimSpace(home)),
		goos: strings.TrimSpace(goos),
	}
	if c.home == "" || c.home == "." {
		return c
	}
	switch c.goos {
	case goosDarwin, goosLinux:
		c.entries = append(c.entries, c.antigravityEntries()...)
		c.entries = append(c.entries, c.cursorEntries()...)
		c.entries = append(c.entries, c.claudeEntries()...)
	}
	return c
}

// Entries returns a copy of all catalogued path entries.
func (c *VendorPathCatalog) Entries() []PathEntry {
	if c == nil {
		return nil
	}
	out := make([]PathEntry, len(c.entries))
	copy(out, c.entries)
	return out
}

// EntriesFor returns catalog entries for a single vendor.
func (c *VendorPathCatalog) EntriesFor(vendor Vendor) []PathEntry {
	if c == nil {
		return nil
	}
	var out []PathEntry
	for _, e := range c.entries {
		if e.Vendor == vendor {
			out = append(out, e)
		}
	}
	return out
}

// Classify returns the most protective class for path.
// Priority: never-unlink > scrub-in-place > disposable.
// Directory roots also classify nested children unless a more protective entry matches.
func (c *VendorPathCatalog) Classify(path string) (PathClass, bool) {
	if c == nil {
		return "", false
	}
	clean := filepath.Clean(path)
	var (
		found bool
		best  PathClass
	)
	for _, e := range c.entries {
		if !pathMatchesEntry(clean, e.Path, e.Class) {
			continue
		}
		if !found || classRank(e.Class) > classRank(best) {
			best = e.Class
			found = true
		}
	}
	return best, found
}

func classRank(c PathClass) int {
	switch c {
	case PathClassNeverUnlink:
		return 3
	case PathClassScrubInPlace:
		return 2
	case PathClassDisposable:
		return 1
	default:
		return 0
	}
}

func pathMatchesEntry(candidate, entry string, class PathClass) bool {
	if candidate == entry {
		return true
	}
	// Disposable directory roots classify descendants; protected files are exact-only
	// unless the entry itself is a directory prefix used as a protected tree
	// (skills/, agents/, plugins/).
	prefix := entry + string(filepath.Separator)
	if !strings.HasPrefix(candidate, prefix) {
		return false
	}
	switch class {
	case PathClassDisposable, PathClassNeverUnlink, PathClassScrubInPlace:
		return true
	default:
		return false
	}
}

func (c *VendorPathCatalog) join(parts ...string) string {
	all := make([]string, 0, len(parts)+1)
	all = append(all, c.home)
	all = append(all, parts...)
	return filepath.Join(all...)
}

func (c *VendorPathCatalog) antigravityEntries() []PathEntry {
	roots := []string{antigravityRoot, antigravityIDERoot, antigravityCLIRoot}
	var out []PathEntry
	for _, root := range roots {
		base := c.join(relGemini, root)
		out = append(out,
			PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: filepath.Join(base, subdirBrain)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: filepath.Join(base, subdirConversations)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: filepath.Join(base, subdirImplicit)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: filepath.Join(base, subdirContextState)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: filepath.Join(base, subdirKnowledge)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassNeverUnlink, Path: filepath.Join(base, pathMCPConfigJSON)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassNeverUnlink, Path: filepath.Join(base, pathOnboardingJSON)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassNeverUnlink, Path: filepath.Join(base, pathInstallationID)},
		)
	}
	out = append(out,
		PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: c.join(relGemini, antigravityBackupRoot)},
		PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: c.join(relGemini, antigravityCLIRoot, fileCLILog)},
		PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: c.join(relGemini, antigravityCLIRoot, subdirLog)},
		PathEntry{Vendor: VendorAntigravity, Class: PathClassNeverUnlink, Path: c.join(relGemini, subdirConfigProjects)},
	)

	switch c.goos {
	case goosDarwin:
		out = append(out,
			PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: c.join(relLibraryLogs, productAntigravity, pathLanguageServerLog)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassScrubInPlace, Path: c.join(relLibraryAppSupport, productAntigravity, subdirUserGlobalStorage, pathStateVSCDB)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassScrubInPlace, Path: c.join(relLibraryAppSupport, productAntigravityIDE, subdirUserGlobalStorage, pathStateVSCDB)},
		)
	case goosLinux:
		out = append(out,
			PathEntry{Vendor: VendorAntigravity, Class: PathClassDisposable, Path: c.join(relConfig, productAntigravity, subdirLogs, pathLanguageServerLog)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassScrubInPlace, Path: c.join(relConfig, productAntigravity, subdirUserGlobalStorage, pathStateVSCDB)},
			PathEntry{Vendor: VendorAntigravity, Class: PathClassScrubInPlace, Path: c.join(relConfig, productAntigravityIDE, subdirUserGlobalStorage, pathStateVSCDB)},
		)
	}
	return out
}

func (c *VendorPathCatalog) cursorEntries() []PathEntry {
	out := []PathEntry{
		{Vendor: VendorCursor, Class: PathClassDisposable, Path: c.join(relCursor, subdirChats)},
		{Vendor: VendorCursor, Class: PathClassDisposable, Path: c.join(relCursor, subdirACPSessions)},
		{Vendor: VendorCursor, Class: PathClassDisposable, Path: c.join(relCursor, subdirProjects)},
		{Vendor: VendorCursor, Class: PathClassNeverUnlink, Path: c.join(relCursor, pathMCPJSON)},
		{Vendor: VendorCursor, Class: PathClassNeverUnlink, Path: c.join(relCursor, pathCLIConfigJSON)},
		{Vendor: VendorCursor, Class: PathClassNeverUnlink, Path: c.join(relCursor, pathAuthJSON)},
	}

	var appRoot string
	switch c.goos {
	case goosDarwin:
		appRoot = c.join(relLibraryAppSupport, productCursor)
	case goosLinux:
		appRoot = c.join(relConfig, productCursor)
	}
	if appRoot != "" {
		// globalStorage/state.vscdb holds OAuth; scrub chat keys in place — never unlink.
		out = append(out,
			PathEntry{Vendor: VendorCursor, Class: PathClassNeverUnlink, Path: filepath.Join(appRoot, subdirUserGlobalStorage, pathStateVSCDB)},
			PathEntry{Vendor: VendorCursor, Class: PathClassScrubInPlace, Path: filepath.Join(appRoot, subdirWorkspaceStorage)},
		)
	}
	return out
}

func (c *VendorPathCatalog) claudeEntries() []PathEntry {
	out := []PathEntry{
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, subdirProjects)},
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, subdirFileHistory)},
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, subdirTodos)},
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, subdirTasks)},
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, subdirPlans)},
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, subdirSessionEnv)},
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, subdirShellSnapshots)},
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, subdirPasteCache)},
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, subdirDebug)},
		{Vendor: VendorClaude, Class: PathClassDisposable, Path: c.join(relClaude, fileHistoryJSONL)},
		{Vendor: VendorClaude, Class: PathClassNeverUnlink, Path: c.join(relClaude, pathCredentialsJSON)},
		{Vendor: VendorClaude, Class: PathClassNeverUnlink, Path: c.join(relClaudeJSON)},
		{Vendor: VendorClaude, Class: PathClassNeverUnlink, Path: c.join(relClaude, pathSettingsJSON)},
		{Vendor: VendorClaude, Class: PathClassNeverUnlink, Path: c.join(relClaude, pathClaudeMD)},
		{Vendor: VendorClaude, Class: PathClassNeverUnlink, Path: c.join(relClaude, subdirSkills)},
		{Vendor: VendorClaude, Class: PathClassNeverUnlink, Path: c.join(relClaude, subdirAgents)},
		{Vendor: VendorClaude, Class: PathClassNeverUnlink, Path: c.join(relClaude, subdirPlugins)},
	}
	return out
}
