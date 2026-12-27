# ADR: Agent Hook Security Boundaries & Mutation Engine RBAC Enforcement

- **Status:** Accepted
- **Date:** 2026-12-05
- **Supersedes / Hardens:** `cmd/zqk/agent/hook_pre_edit.go`, `cmd/zqk/agent/hook.go`, `cmd/zqk/mutate/mutate.go`
- **Related Issues & PRs:** Issues `#1905`, `#1906`, `#1916`; PRs `#1926`, `#1932`

---

## 1. Context

Autonomous coding agents interact with the ZQK Knowledge Kernel through two primary security-sensitive surfaces:

1. **Vendor Hook Gates (`zqk agent hook pre-edit`, `zqk agent hook pre-subagent`):**
   - `pre-edit` enforces the **CAS Membrane** — prohibiting direct file edits inside `.zqk/process/` so all state transitions pass through CLI validation, RBAC, and WAL audit logging.
   - `pre-subagent` enforces **Context-Bound Subagent Orchestration** — injecting standing kernel mandates and priority-plan context into every subagent invocation.
2. **Graph Mutation Engine (`zqk mutate`):**
   - Provides batch `UPSERT`, `DELETE`, `ADD_EDGE`, and `REMOVE_EDGE` transactions against the Knowledge Kernel CAS.

Three security boundary weaknesses were identified during adversarial auditing:

- **Case-Variant Path Bypass & Fail-Open Pre-Edit (`#1905`):** On case-insensitive filesystems (macOS APFS, Windows NTFS), paths like `.ZQK/Process/...` bypassed exact-case prefix matching. Additionally, `pre-edit` exited `0` (allow) on empty/unreadable stdin, malformed JSON, missing `tool_input`, or wrong-typed `file_path`/`edits` payloads.
- **Spoofable Context-Injection Short-Circuit (`#1906`):** `pre-subagent` skipped context injection whenever `agentprompt.HasPreparedContextMarker(prompt)` returned `true`. Because that heuristic matched plain markdown headings (`## Standing mandates`, `# Orchestration Context`) or an unverified `zqk_context_hash` string inside an untrusted prompt, any prompt containing those headings suppressed authentic kernel context injection.
- **Mutation Engine RBAC Bypass (`#1916`):** `zqk mutate` omitted `requires_storage: true` and `requires_session: true` from its command builder annotations and CLI spec, causing root middleware to skip loading `.zqk/credentials` into `SecurityContext`. Combined with fail-open persistence when `SecurityContext` was `nil`, a read-only `viewer` account could commit `UPSERT` mutations that `zqk object update` denied.

---

## 2. Decision

All three surfaces are hardened to **strict fail-closed invariants**:

### 2.1 Pre-Edit Membrane Guard (`cmd/zqk/agent/hook_pre_edit.go`)

1. **Case-Insensitive Membrane Matching:** `isWithinProtectedProcessDir(target, protectedDir)` evaluates both exact canonical path containment (`filepath.Rel`) and case-folded containment (`strings.ToLower`), blocking `.ZQK/Process`, `.zqk/PROCESS`, symlink targets, and mixed-case nested paths on all platforms.
2. **Strict Fail-Closed Input Parsing:** Any unreadable or empty stdin, malformed JSON, missing `tool_input` object, missing `file_path` (for single-file tools), or wrong-typed `file_path` / `edits` fields MUST emit `permissionDecision: "deny"` rather than silently allowing the edit.

### 2.2 Anti-Spoofing Pre-Subagent Context Injection (`cmd/zqk/agent/hook.go`)

1. **Remove Heuristic Short-Circuit:** The `agentprompt.HasPreparedContextMarker(prompt)` bypass is eliminated. Untrusted prompt headings or forged hash markers can never suppress kernel context injection.
2. **Host-Specific Authentic Injection:**
   - **Claude Code:** Emits standing context on `SubagentStart` `additionalContext` (independent of prompt text) and, for kernel-task launches, prepends task context through `PreToolUse` `updatedInput`; re-hydration is skipped only on the same exact authentic prefix match used for Antigravity (#3502).
   - **Antigravity:** Skips re-injection only when the prompt begins with the exact authentic prepared-context prefix computed by the kernel for the current session.

### 2.3 Mutation Engine Fail-Closed RBAC (`cmd/zqk/mutate/mutate.go`)

1. **Middleware Parity & Zero Spec Drift:** `requires_storage: true` and `requires_session: true` are declared consistently across:
   - `.zqk/cli/specs/mutate_command.yaml`
   - `pkg/cli/bldr_cli_cmd_v1/mutate_command_builder.go`
   - `cmd/zqk/mutate/mutate.go`
   This guarantees root CLI middleware authenticates the active session and populates `SecurityContext` before `mutate` executes, while maintaining zero `zqk-vet` `command_spec/annotation_drift` warnings.
2. **Upfront Atomic Authorization:** `persistCommittedMutations` rejects a `nil` `SecurityContext` fail-closed and runs `CheckPermission` across **every** committed mutation (`create`, `update`, `delete`, edge mutations) before writing any object to CAS.
3. **CLI Operation Provenance & Timestamp Normalization:** Delete operations attach `proc.WithCLIOperation()` context, permission-denied `Create` errors abort immediately without fallback, and `time.Time` / `*time.Time` fields are normalized to UTC RFC3339 prior to schema validation (preserving `--break-glass` compatibility).

---

## 3. Architecture & Verification Flow

```mermaid
flowchart TD
    A["Agent Tool Call / CLI Invocation"] --> B{"Surface"}
    B -->|"pre-edit hook"| C["Parse stdin JSON (fail-closed)"]
    C -->|"Malformed / missing fields"| D["DENY (permissionDecision=deny)"]
    C -->|"Valid path(s)"| E["isWithinProtectedProcessDir (exact + case-folded)"]
    E -->|"Inside .zqk/process"| D
    E -->|"Outside .zqk/process"| F["ALLOW"]

    B -->|"pre-subagent hook"| G["Compute authentic kernel context"]
    G --> H{"Host runtime"}
    H -->|"Claude Code"| I["SubagentStart additionalContext + task updatedInput"]
    H -->|"Antigravity"| J["Inject unless exact authentic prefix match"]

    B -->|"zqk mutate"| K["Root middleware loads session & SecurityContext"]
    K --> L{"SecurityContext != nil?"}
    L -->|"nil"| M["FAIL-CLOSED (permission denied)"]
    L -->|"present"| N["Upfront CheckPermission across all committed mutations"]
    N -->|"Any denied"| M
    N -->|"All authorized"| O["Persist via CAS + WAL + WithCLIOperation"]
```

---

## 4. Consequences & Invariants

- **Positive:**
  - Eliminates macOS/Windows case-sensitivity escapes against `.zqk/process/`.
  - Prevents malformed hook payloads from degrading the CAS membrane to fail-open.
  - Closes prompt-injection suppression of standing kernel directives in subagent workflows.
  - Enforces uniform RBAC across both single-object (`zqk object update`) and batch-graph (`zqk mutate`) write paths.
- **Operational Guarantee:**
  - Any future CLI command that mutates CAS state MUST declare `requires_storage: true` and `requires_session: true` in both its YAML spec and Go builder, verified automatically by `zqk-vet`.
  - Regression suites in `cmd/zqk/agent` and `cmd/zqk/mutate` execute under `-race` in CI to guard all 3 boundaries permanently.
