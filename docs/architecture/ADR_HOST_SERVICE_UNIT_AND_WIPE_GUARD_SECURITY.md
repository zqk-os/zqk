# ADR: Host Service Unit Serialization & Wipe Guard Fail-Closed Parsing

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** `pkg/service`, `pkg/seatworker`, `pkg/scheduler/hostservice`, `pkg/daemon/overseer`, `pkg/config`

## Context

ZQK generates host OS supervisor descriptors (macOS `launchd` XML `.plist` files and Linux `systemd` `.service` units) across four packages (`pkg/service`, `pkg/seatworker`, `pkg/scheduler/hostservice`, and `pkg/daemon/overseer`), and enforces a fail-closed destructive-wipe approval gate in `pkg/config.CanWipeProject` backed by `.zqk/wipe_guard.yaml`.

Security audits identified four recurring classes of serialization and validation vulnerabilities:

1. **LaunchAgent XML Injection:** Interpolating paths, arguments, labels, or environment variables directly into `<string>%s</string>` templates without XML escaping allows characters such as `<`, `>`, and `&` to produce malformed plists or inject arbitrary plist keys (for example, `</string><key>UserName</key><string>root`).
2. **Systemd Directive Injection & Argument Splitting:** Interpolating `ProjectRoot`, binary paths, seat IDs, or environment values directly into `.service` unit files without stripping `\r`/`\n` allows arbitrary systemd directive injection (for example, `\nExecStartPost=...` or `\nUser=root`). Unquoted whitespace in `ExecStart` or `Environment` splits arguments on paths containing spaces.
3. **Service Identifier Path Traversal:** Joining `spec.ID` or an uninstall `id` directly into `filepath.Join(dir, id + ".plist")` or `filepath.Join(dir, id + ".service")` without validating that `id` is a single safe filename segment allows `../` traversal outside the supervisor unit directory on install, status, start/stop, and uninstall operations.
4. **Substring-Based Wipe Guard Bypass:** Evaluating `.zqk/wipe_guard.yaml` via raw `strings.Contains` allowed YAML comments (such as `# is_unguarded: true`) or the default template's empty approval keys (`approved_by: ""`, `approved_at: ""`, `reason: ""`) to satisfy the approval check, and omitted verification of `project.name` against the requested `projectName`.

## Decision

1. **Mandatory XML Escaping for All LaunchAgent Plists:**
   - Every interpolated value written into a `.plist` (`Label`, `ProgramArguments`, `WorkingDirectory`, `EnvironmentVariables` keys and values, `StandardOutPath`, `StandardErrorPath`) MUST pass through `xml.EscapeText`.
   - `EnvironmentVariables` map keys MUST be sorted before emission so generated plists are deterministic.
2. **Mandatory Line Sanitization & Quoting for All Systemd Units:**
   - Every single-line directive value (`Description`, `WorkingDirectory`, `StandardOutput`, `StandardError`, `Environment`, `ExecStart`) MUST strip `\r` and `\n`.
   - `ExecStart` arguments and `Environment` assignments containing whitespace, quotes, or backslashes MUST be quoted via `strconv.Quote`.
   - `Environment` map keys MUST be sorted before emission.
3. **Strict Service Identifier Validation:**
   - `pkg/service.ValidateServiceID` MUST reject blank identifiers, path separators (`/` and `\`), parent traversal (`..`), leading dots (`.`), NUL bytes (`\x00`), and CR/LF characters.
   - All `Install`, `Uninstall`, `Start`, `Stop`, `Status`, and path resolution methods MUST validate the service ID before touching the filesystem.
4. **Typed Fail-Closed YAML Parsing for Wipe Guards:**
   - `pkg/config.CanWipeProject` MUST unmarshal `.zqk/wipe_guard.yaml` into a typed struct via `gopkg.in/yaml.v3` and fail closed on any parse error.
   - Wipe approval requires `project.is_unguarded == true`, non-blank trimmed values for `approval_block.approved_by`, `approval_block.approved_at`, and `approval_block.reason`, and an exact trimmed match when `project.name` is specified.

## Consequences

- **Positive:** Eliminates XML injection, systemd directive injection, path traversal across supervisor unit files, and fail-open wipe guard bypasses across all host service and configuration boundaries; produces deterministic, diff-stable unit files.
- **Compatibility:** Existing valid service IDs (reverse-DNS labels and alphanumeric unit names) and valid YAML wipe guard approvals continue to pass unchanged; paths without spaces remain unquoted in `ExecStart` for full backward compatibility.
- **Verification:** Each boundary carries adversarial unit tests verifying well-formed `xml.Unmarshal` of escaped plists, stripped newline directive payloads, quoted spaced paths, rejected traversal IDs, and rejected wipe-guard bypass patterns under `go test -race`.
