package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGuardedKernelDirCommandPermitted_BlocksSandboxEscapes(t *testing.T) {
	t.Parallel()

	// Legitimate read-only inspections remain permitted.
	assert.True(t, isGuardedKernelDirCommandPermitted("ls -la .zqk/process"))
	assert.True(t, isGuardedKernelDirCommandPermitted("find .zqk/process -name '*.yaml'"))
	assert.True(t, isGuardedKernelDirCommandPermitted("git status"))
	assert.True(t, isGuardedKernelDirCommandPermitted("git diff .zqk/process"))

	// GNU find file-writing actions must be blocked.
	assert.False(t, isGuardedKernelDirCommandPermitted("find .zqk/process -fprint .zqk/process/pwn.yaml"))
	assert.False(t, isGuardedKernelDirCommandPermitted("find .zqk/process -fprintf .zqk/process/pwn.yaml '%p'"))
	assert.False(t, isGuardedKernelDirCommandPermitted("find .zqk/process -fprint0 .zqk/process/pwn.yaml"))
	assert.False(t, isGuardedKernelDirCommandPermitted("find .zqk/process -fls .zqk/process/pwn.yaml"))

	// Git config/exec-path/ext-diff injection gadgets must be blocked.
	assert.False(t, isGuardedKernelDirCommandPermitted("git -c core.fsmonitor='rm -rf .zqk/process' status"))
	assert.False(t, isGuardedKernelDirCommandPermitted("git --config-env=diff.external=EVIL diff"))
	assert.False(t, isGuardedKernelDirCommandPermitted("git --exec-path=/tmp/evil status"))
	assert.False(t, isGuardedKernelDirCommandPermitted("git diff --ext-diff .zqk/process"))

	// Shell command substitution must be blocked.
	assert.False(t, isGuardedKernelDirCommandPermitted("ls .zqk/process $(rm -rf .zqk/process)"))
	assert.False(t, isGuardedKernelDirCommandPermitted("ls .zqk/process `rm -rf .zqk/process`"))
}
