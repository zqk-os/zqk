package paths

import (
	"fmt"
	"path/filepath"
)

const (
	AgentGitIdentityFile        = "agent_git_identity.env"
	AgentGitIdentityExampleFile = "agent_git_identity.env.example"
	AgentWorkspaceSyncFile      = "agent_workspace_sync.json"
	WakeLeasesSubdir            = "wake_leases"
)

// AgentRuntimeRel is a path relative to project root under .zqk/agent-runtime/.
func AgentRuntimeRel(name string) string {
	return filepath.Join(ProjectDataDir, AgentRuntimeDir, name)
}

// AgentRuntimeFile is the lite-file path under .zqk/agent-runtime/.
func AgentRuntimeFile(projectRoot, name string) string {
	return filepath.Join(projectRoot, AgentRuntimeRel(name))
}

// WakeLeasesDir returns the project-scoped wake lease directory (.zqk/agent-runtime/wake_leases).
func WakeLeasesDir(projectRoot string) string {
	return AgentRuntimeFile(projectRoot, WakeLeasesSubdir)
}

// WakeLeasePath returns the project-scoped wake lease file path (.zqk/agent-runtime/wake_leases/<pid>.json).
func WakeLeasePath(projectRoot string, pid int) string {
	return filepath.Join(WakeLeasesDir(projectRoot), fmt.Sprintf("%d.json", pid))
}

// ResolveAgentRuntimePath honors a path alias; otherwise AgentRuntimeRel.
func ResolveAgentRuntimePath(projectRoot, alias, name string) string {
	return ResolvePathFromCacheOrConstant(projectRoot, alias, AgentRuntimeRel(name))
}
