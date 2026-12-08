# ADR: Symlink-Ancestor, Dangling-Symlink, Sibling-Prefix, and Private Log Containment

## Status
Accepted

## Context
Filesystem containment checks that call `filepath.EvalSymlinks(target)` only when `target` already exists—or only check `filepath.Dir(target)` one level up—leave two classic write-path escape vectors:

1. **Non-existent targets under symlinked ancestor directories:** Calling `EvalSymlinks("root/escape_symlink/new_dir/file.txt")` returns `ENOENT`, bypassing containment if the check only runs when `err == nil`. Worse, if `EnsureDir(filepath.Dir(target))` runs before symlink verification, the write path creates directories outside the workspace root before failing.
2. **Dangling symlinks pointing outside root:** Calling `EvalSymlinks("root/dangling_link")` where `dangling_link -> /outside/pwned.txt` returns `ENOENT`. A subsequent `WriteSecureFile` follows the dangling symlink and creates `/outside/pwned.txt`.
3. **Sibling-directory prefix collisions:** Checking `strings.HasPrefix(resolvedAbs, workspaceAbs)` without a path separator boundary allows `/tmp/proj-evil` to match `/tmp/proj`.
4. **Overly permissive runtime log files:** Opening agent/MCP stderr log files with `0666` or in a predictable shared `/tmp` path exposes operational traces to other local users and symlink races.

## Decision
We enforce four fail-closed invariants across the core containment primitives:

1. **Ancestor-Walking & Dangling-Symlink Verification (`pkg/safepath/join.go`, `pkg/security/path_traversal.go`):**
   - `safepath.JoinUnderRoot` and `security.Sandbox.ValidatePath` walk upward from the candidate path to the deepest existing ancestor, resolve symlinks via `filepath.EvalSymlinks`, and verify containment under the resolved root(s).
   - Any dangling symlink encountered during traversal is inspected with `fileutil.Lstat` + `fileutil.Readlink`; targets resolving outside the allowed root(s) fail closed.
   - Legitimate internal symlinks pointing within the allowed root(s) remain permitted.
2. **Pre-Mkdir Verification & Dangling-Symlink Denial in MCP File Sandbox (`pkg/mcp/tools_sandbox.go`, `pkg/mcp/tools_sandbox_allowlist.go`):**
   - `writeGuardedWorkspaceFileWithRoot` verifies symlink containment across all ancestors via `verifyMCPSymlinkAncestorsUnderRoot` *before* calling `fileutil.EnsureDir`, preventing external directory creation.
   - After `EnsureDir`, `fileutil.Lstat` rejects any symlink at the destination path that is dangling or resolves outside `evalRoot`.
   - `validateSandboxPath` and `checkCandidatePathArg` share `verifyMCPSymlinkAncestorsUnderRoot` rather than checking only one parent directory level.
3. **Separator-Aware Root Prefix Check (`pkg/paths/project_root.go`):**
   - `ReadPersistedCurrentRoot` uses `UnderProjectRoot(workspaceAbs, resolvedAbs)` instead of raw `strings.HasPrefix`, blocking sibling-directory escapes (`../proj-evil`).
4. **Owner-Only Runtime Log Permissions (`pkg/swarm/mcp_client.go`):**
   - MCP client stderr logs are opened with `paths.FilePerm600` (`0600`).
   - When `projectRoot` is empty, fallback log files are placed in a private `0700` directory via `fileutil.MkdirTemp("", "zqk-mcp-logs-*")` instead of a predictable shared `/tmp` path.

## Consequences
- All write, edit, and path-resolution primitives fail closed before touching the filesystem outside the project root.
- Regression suites in `pkg/safepath/symlink_ancestor_test.go`, `pkg/security/path_traversal_symlink_test.go`, `pkg/mcp/tools_sandbox_symlink_escape_test.go`, `pkg/paths/project_root_sibling_escape_test.go`, and `pkg/swarm/mcp_client_perms_test.go` lock these invariants under `-race`.
