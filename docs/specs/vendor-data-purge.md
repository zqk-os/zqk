Wiping coding-agent state automatically is safe **only if `zqk` separates disposable session artifacts from OAuth/MCP config files**—all three vendors co-locate auth tokens or MCP registrations in the same parent directories (or even inside the same SQLite database) as multi-gigabyte chat histories.

Below is the exact filesystem map across macOS and Linux for all three tools, followed by a 4-gate Go quiescence protocol for `zqk`'s cleanup daemon.

---

## 1. Google Antigravity (Hub, IDE v2, and `agy` CLI)

Antigravity splits data across **up to three `~/.gemini/` roots** depending on which binary ran the session (`~/.gemini/antigravity/`, `~/.gemini/antigravity-ide/`, and `~/.gemini/antigravity-cli/`), plus an Electron `state.vscdb` sidebar index.

* **Safe to Wipe (`rm -rf` contents between epochs):**
* `~/.gemini/antigravity*/brain/{conversation-uuid}/` — the primary bloat source (`transcript.jsonl` logs full pre/post file contents on every `write_to_file` and `replace_file_content` call, alongside `.system_generated/logs/`, `scratch/`, `task.md`, and `implementation_plan.md`).
* `~/.gemini/antigravity*/conversations/*` — `*.db` (SQLite) and `*.pb` (legacy protobuf) thread stores.
* `~/.gemini/antigravity*/implicit/*`, `context_state/*`, and `~/.gemini/antigravity-backup/*` (silent migration snapshots).
* `~/.gemini/antigravity*/knowledge/*` — clear generated Knowledge Item subfolders so stale KIs cannot contradict `.zqk/` *(verify `knowledge.lock` is not held first)*.
* **Log bloat (critical for SSD wear):** `~/.gemini/antigravity-cli/cli.log`, `~/.gemini/antigravity-cli/log/*`, and `~/Library/Logs/Antigravity/language_server.log` (macOS) or `~/.config/Antigravity/logs/language_server.log` (Linux). Antigravity's `language_server` has a full-buffer log rewrite bug on long sessions that can generate hundreds of gigabytes of writes if left unrotated.


* **NEVER Unlink:**
* `~/.gemini/antigravity*/mcp_config.json`, `onboarding.json`, `installation_id`, and `~/.gemini/config/projects/*.json` (holds your `zqk` MCP wiring and workspace bindings).
* `~/Library/Application Support/Antigravity{, IDE}/User/globalStorage/state.vscdb` (macOS) or `~/.config/Antigravity{, IDE}/User/globalStorage/state.vscdb` (Linux) — holds `antigravityUnifiedStateSync` Google OAuth state. If you open the IDE UI and want ghost threads out of the sidebar while the IDE is closed, scrub `ItemTable` via SQLite instead of deleting the file:
```sql
UPDATE ItemTable SET value = '{"version":1,"entries":{}}' WHERE key = 'chat.ChatSessionStore.index';
DELETE FROM ItemTable WHERE key LIKE '%trajectorySummaries%';
PRAGMA wal_checkpoint(TRUNCATE);
VACUUM;

```





---

## 2. Cursor (IDE + `cursor-agent` CLI)

Cursor maintains **three parallel storage layers**: per-session CLI/ACP SQLite stores, plaintext JSONL transcripts, and Electron `state.vscdb` key-value databases.

* **Safe to Wipe (`rm -rf` contents when quiescent):**
* `~/.cursor/chats/{workspace-hash}/{session-id}/` — `cursor-agent` CLI session databases (`store.db`, `store.db-wal`, `store.db-shm`).
* `~/.cursor/acp-sessions/{session-id}/` — ACP (Agent Client Protocol) `store.db` directories if `zqk` drives `cursor-agent` over ACP.
* `~/.cursor/projects/{project-slug}/agent-transcripts/` — `**/*.jsonl` transcripts and `agent-tools/*.txt` tool-output sidecars.


* **Scrub via SQLite (Do NOT `rm` the `.vscdb` files):**
* App data root is `~/Library/Application Support/Cursor/User/` (macOS) or `~/.config/Cursor/User/` (Linux).
* Match your target repo to `workspaceStorage/{md5-hash}/` by reading `workspace.json` (`{"folder": "file:///path/to/repo"}`). Deleting `globalStorage/state.vscdb` wipes `cursorAuth/*` and logs out your Ultra account. Instead, run SQLite deletes when Cursor is quiescent:
```sql
-- 1. Target workspaceStorage/{md5-hash}/state.vscdb:
DELETE FROM ItemTable WHERE key IN (
  'composer.composerData',
  'workbench.panel.aichat.view.aichat.chatdata',
  'workbench.backgroundComposer.workspacePersistentData',
  'aiService.prompts',
  'aiService.generations'
);
PRAGMA wal_checkpoint(TRUNCATE);
VACUUM;

-- 2. globalStorage/state.vscdb (where full Composer diffs & bubbles actually live):
DELETE FROM cursorDiskKV
WHERE key LIKE 'composerData:%'
   OR key LIKE 'bubbleId:%'
   OR key LIKE 'checkpointId:%'
   OR key LIKE 'codeBlockDiff:%';
PRAGMA wal_checkpoint(TRUNCATE);
VACUUM;

```


* *(Optional)* `~/.cursor/ai-tracking/ai-code-tracking.db`: run `DELETE FROM ai_code_hashes; VACUUM;` periodically as attribution rows accumulate across millions of lines.


* **NEVER Unlink:**
* `~/.cursor/mcp.json`, `~/.cursor/cli-config.json`, `~/.cursor/auth.json`, and `globalStorage/state.vscdb`.



---

## 3. Claude Code (`claude` CLI)

*(Tip: For stateless headless `zqk` workers running `claude -p`, pass `--no-session-persistence` at spawn time to stop Claude Code from writing session transcripts to disk at all. For interactive/daemon cleanups, you can also invoke `claude purge /path/to/repo` or target the exact paths below under `~/.claude/` or `$CLAUDE_CONFIG_DIR`.)*

* **Safe to Wipe (`rm -rf` contents between epochs):**
* `~/.claude/projects/{encoded-cwd}/*.jsonl` and `~/.claude/projects/{encoded-cwd}/{session-uuid}/` — main and subagent JSONL transcripts plus `tool-results/` *(where `{encoded-cwd}` replaces `/` with `-`, e.g., `-Users-you-src-zqk`)*.
* `~/.claude/projects/{encoded-cwd}/memory/*` — **wipe this aggressively for `zqk`**. Claude Code writes autonomous cross-session notes (`MEMORY.md` and topic `.md` files) here that are exempt from Claude's 30-day retention sweep and will eventually conflict with `.zqk/`.
* `~/.claude/file-history/*` — full per-session checkpoint file backups (second largest disk consumer after `.jsonl` logs).
* `~/.claude/todos/*`, `tasks/*`, `plans/*`, `session-env/*`, `shell-snapshots/*`, `paste-cache/*`, `debug/*`, and `~/.claude/history.jsonl`.


* **NEVER Unlink:**
* `~/.claude/.credentials.json` (Linux OAuth; macOS uses Keychain entry `Claude Code-credentials`).
* `~/.claude.json` — stores account state, directory trust approvals, and personal `zqk` MCP server entries. **However**, `~/.claude.json` embeds a per-project prompt cache at `projects["/abs/path"].history` (plus up to five `~/.claude.json.backup.*` snapshots). Parse `~/.claude.json`, reset `projects[repoPath].history = []`, write back via temp-file + atomic `os.Rename`, and delete `.claude.json.backup.*`.
* `~/.claude/settings.json`, `~/.claude/CLAUDE.md`, `skills/`, `agents/`, and `plugins/`.



---

## 4. Process-Quiescence Checks for `zqk`'s Go Daemon

Waiting on `cmd.Wait()` for the parent CLI PID is not sufficient—three failure modes corrupt agent state if `zqk` wipes immediately after worker exit:

1. **Orphaned sidecar daemons:** Antigravity's `language_server_*` binary and Cursor's background helpers stay alive for several seconds after CLI termination with open descriptors on `conversations/*.db`, `language_server.log`, and `store.db-wal`.
2. **The SQLite WAL `mtime` trap:** In WAL mode (`cursor-agent` `store.db` and `state.vscdb`), active writes only advance the `mtime` of **`store.db-wal`**, leaving `store.db`'s `mtime` frozen at session creation time. Checking `os.Stat("store.db").ModTime()` alone will misclassify a live database as idle.
3. **Slow macOS `lsof +D` scans:** Running `lsof +D ~/.gemini` over 40,000 `brain/` files stalls for seconds on APFS. Instead, resolve running agent PIDs first and inspect *only* those PIDs' file tables (`sub-10ms` on macOS; `sub-3ms` via `/proc/{pid}/fd` on Linux).

### Drop-in 4-Gate Quiescence + Atomic Purge Implementation (Go)

1. **Gate 1 (Process-group drain):** Spawn CLI workers with `Setpgid: true` and verify `syscall.Kill(-pgid, 0) == syscall.ESRCH`.
2. **Gate 2 (Targeted agent FD scan):** Confirm no running `agy`, `language_server`, `Antigravity`, `cursor-agent`, `Cursor`, or `claude` PID holds an open FD inside the target tree.
3. **Gate 3 (WAL-aware stability poll):** Confirm zero byte-size delta across 500ms *and* latest `mtime` (including `-wal`, `-shm`, `.lock`, `.jsonl`) older than your quiet window (`>= 3s`).
4. **Gate 4 (`BEGIN IMMEDIATE` lock probe / Atomic rename-then-unlink):** Use `_busy_timeout=0` + `BEGIN IMMEDIATE` before scrubbing shared SQLite files, and atomically `os.Rename` disposable directories to a staging path on the same volume before `os.RemoveAll`.

```go
package cleanup

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var agentProcPattern = "agy|language_server|Antigravity|cursor-agent|Cursor|claude"

// Gate 1: Verify spawned subagent process group has completely exited.
func IsProcessGroupDead(pgid int) bool {
	if pgid <= 0 {
		return true
	}
	err := syscall.Kill(-pgid, 0)
	return errors.Is(err, syscall.ESRCH)
}

// Gate 2: Check if any coding-agent process holds an open FD under targetRoot.
func HasOpenAgentFDs(ctx context.Context, targetRoot string) (bool, error) {
	cleanRoot, err := filepath.EvalSymlinks(targetRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		cleanRoot = filepath.Clean(targetRoot)
	}
	prefix := cleanRoot + string(os.PathSeparator)

	if runtime.GOOS == "linux" {
		return hasOpenFDsLinux(cleanRoot, prefix)
	}
	return hasOpenFDsDarwin(ctx, cleanRoot, prefix)
}

func hasOpenFDsLinux(cleanRoot, prefix string) (bool, error) {
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	selfPID := fmt.Sprintf("%d", os.Getpid())
	for _, p := range procs {
		if !p.IsDir() || p.Name() == selfPID || p.Name()[0] < '0' || p.Name()[0] > '9' {
			continue
		}
		fdDir := filepath.Join("/proc", p.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue // Process exited or belongs to another UID
		}
		for _, fd := range fds {
			dest, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err == nil && (dest == cleanRoot || strings.HasPrefix(dest, prefix)) {
				return true, nil
			}
		}
	}
	return false, nil
}

// On macOS, avoid slow `lsof +D`; inspect ONLY matching agent PIDs via `pgrep` + `lsof -p`.
func hasOpenFDsDarwin(ctx context.Context, cleanRoot, prefix string) (bool, error) {
	pgrepOut, err := exec.CommandContext(ctx, "pgrep", "-f", agentProcPattern).Output()
	if err != nil || len(bytes.TrimSpace(pgrepOut)) == 0 {
		return false, nil // No matching agent processes running
	}
	pidsCSV := strings.Join(strings.Fields(string(pgrepOut)), ",")

	// -a ANDs selections; -n -P skips DNS/port lookups; -F n outputs raw filenames prefixed with 'n'.
	lsofOut, _ := exec.CommandContext(ctx, "lsof", "-n", "-P", "-a", "-p", pidsCSV, "-F", "n").Output()
	for _, line := range strings.Split(string(lsofOut), "\n") {
		if !strings.HasPrefix(line, "n") {
			continue
		}
		openPath := line[1:]
		if openPath == cleanRoot || strings.HasPrefix(openPath, prefix) {
			return true, nil
		}
	}
	return false, nil
}

type treeSnapshot struct {
	totalBytes int64
	latestMod  time.Time
}

func snapshotTree(root string) (treeSnapshot, error) {
	var snap treeSnapshot
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		// Explicitly captures -wal, -shm, .lock, and .jsonl mtime updates!
		if info.ModTime().After(snap.latestMod) {
			snap.latestMod = info.ModTime()
		}
		if !d.IsDir() {
			snap.totalBytes += info.Size()
		}
		return nil
	})
	return snap, err
}

// Gate 3: WAL-aware byte-delta + quiet-window verification.
func WaitPathQuiescent(ctx context.Context, root string, quietWindow time.Duration) (bool, error) {
	s1, err := snapshotTree(root)
	if err != nil || s1.latestMod.IsZero() {
		return true, err
	}
	if time.Since(s1.latestMod) < quietWindow {
		return false, nil
	}
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-time.After(500 * time.Millisecond):
	}
	s2, err := snapshotTree(root)
	if err != nil {
		return false, err
	}
	if s1.totalBytes != s2.totalBytes || !s1.latestMod.Equal(s2.latestMod) {
		return false, nil
	}
	busy, err := HasOpenAgentFDs(ctx, root)
	return !busy, err
}

// Gate 4A: Atomic directory purge (rename on same filesystem first, then unlink).
func AtomicPurgeChildren(ctx context.Context, dir string, preserve map[string]bool, quiet time.Duration) error {
	ok, err := WaitPathQuiescent(ctx, dir, quiet)
	if err != nil || !ok {
		return fmt.Errorf("directory %s not quiescent (err=%v)", dir, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	stagingRoot := filepath.Join(dir, fmt.Sprintf(".zqk-trash-%d", time.Now().UnixNano()))
	if err := os.MkdirAll(stagingRoot, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if preserve[name] || strings.HasPrefix(name, ".zqk-trash-") {
			continue
		}
		_ = os.Rename(filepath.Join(dir, name), filepath.Join(stagingRoot, name))
	}
	return os.RemoveAll(stagingRoot)
}

// Gate 4B: Non-blocking SQLite scrub for shared state.vscdb files (requires sqlite driver).
func ScrubSQLiteIfUnlocked(ctx context.Context, db *sql.DB, deleteStmts []string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Fail immediately if Electron/daemon holds a write lock; never block or force-unlink.
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout = 0; BEGIN IMMEDIATE;"); err != nil {
		return fmt.Errorf("sqlite busy, deferring scrub: %w", err)
	}
	for _, stmt := range deleteStmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			_, _ = conn.ExecContext(ctx, "ROLLBACK;")
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT; PRAGMA wal_checkpoint(TRUNCATE); VACUUM;"); err != nil {
		return err
	}
	return nil
}

```
