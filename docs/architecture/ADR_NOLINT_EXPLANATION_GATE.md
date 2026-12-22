# ADR: Non-Test `//nolint` Justification Audit and `nolintlint` Enforcement Gate (`F-CQ-009`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `.golangci.yml`, `pkg/`, `cmd/`, `pkg/quality/nolint_audit_test.go`
- **CEF Finding:** `F-CQ-009` (Replace empty error branches and audit nolint directives)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

## Context

Codebase Excellence Framework (CEF) finding `F-CQ-009` identified unreviewed linter suppressions across production Go packages. Before this change, non-test Go sources under `pkg/`, `cmd/`, and `internal/` contained **885** `//nolint` directives, of which **157** lacked a trailing rationale comment (plus **1** malformed leading-space `// nolint:gocyclo` directive in `pkg/storage/cas/cas_index_write_queue_worker.go`, yielding **158** total `nolintlint` findings across 81 files).

Unexplained suppressions create two systemic risks:

1. **Silent Drift of Security and Error-Handling Suppressors:** Blanket or bare `//nolint:gosec` and `//nolint:errcheck` markers hide whether a suppression covers a benign constant name (`G101`), a validated path (`G304`), a bounded integer cast (`G115`), or an unreviewed defect.
2. **Accumulation of Dead Directives:** Suppressions targeting disabled linters (`gocyclo`, `unparam`), refactored checked-error sites, or migrated `fileutil.ReadFile` calls remain in production code as misleading noise.

## Decision

Audit all 158 non-compliant non-test `//nolint` directives across `pkg/` and `cmd/`, remove every dead or disabled-linter suppression, attach an explicit site-specific technical rationale to every remaining required suppression, and enforce the invariant fail-closed across both `golangci-lint` and `go test`.

### 1. Audit Disposition Breakdown (`157 -> 0` Unjustified, `158 -> 0` Non-Compliant)

| Linter Category | Non-Compliant Before | Removed (Dead / Disabled) | Justified with Rationale | Non-Compliant After |
| :--- | ---: | ---: | ---: | ---: |
| `gosec` | 84 | 12 | 72 | 0 |
| `errcheck` | 61 | 7 | 54 | 0 |
| `gocyclo` (disabled) | 10 *(9 bare + 1 spaced)* | 10 | 0 | 0 |
| `unparam` (disabled) | 2 | 2 | 0 | 0 |
| `errcheck,gosec` | 1 | 0 | 1 | 0 |
| **Total Audited** | **158** *(157 unjustified + 1 spaced)* | **31** | **127** | **0** |

- **Repository Total Non-Test `//nolint` Directives:** Reduced from **885** to **854** (`-31` dead/disabled suppressions removed, including migrating `pkg/paths/module_root.go` from `os.ReadFile`/`os.Stat` to `fileutil.ReadFile`/`fileutil.Stat`).
- **Zero Unjustified Floor:** All **854** remaining non-test directives specify exact linter names and a non-empty trailing `// <reason>` comment.

### 2. Dual-Layer Enforcement Architecture

```mermaid
flowchart LR
    Src["Non-Test Go Sources (pkg/, cmd/, internal/)"] --> Gate1["golangci-lint (nolintlint v2.11.4)"]
    Src --> Gate2["pkg/quality/nolint_audit_test.go (go/parser AST comments)"]
    Cfg[".golangci.yml (require-explanation + require-specific)"] --> Gate1
    Cfg --> Gate2
    Gate1 -->|"0 issues required"| CI["CI & Local Pre-Merge Gate"]
    Gate2 -->|"TestNolintAudit_StaticFloor + NegativeBoundaries"| CI
```

### 3. `.golangci.yml` Enforcement Contract

`.golangci.yml` enables `nolintlint` under `linters.enable` with strict non-test enforcement:

```yaml
linters:
  enable:
    - nolintlint
  settings:
    nolintlint:
      require-explanation: true
      require-specific: true
      allow-unused: true
  exclusions:
    rules:
      - path: "_test\\.go"
        linters:
          - gosec
          - nolintlint
      - path: "scripts/"
        linters:
          - forbidigo
          - gosec
          - errcheck
          - nolintlint
```

`allow-unused: true` preserves documented intentional suppressions (such as explicit `errcheck` documentation on blank assignments where `check-blank: false`) without introducing false failures while still requiring every directive to name its target linter(s) and explain why the suppression is safe.

### 4. Hermetic Static Floor & Adversarial Boundary Guard

`pkg/quality/nolint_audit_test.go` locks the invariant directly into `go test ./pkg/quality/...`:

- **`TestNolintAudit_StaticFloor`:** Parses `.golangci.yml` to assert `nolintlint` is enabled with `require-explanation: true` and `require-specific: true`, then walks all non-test `.go` files under `pkg/`, `cmd/`, and `internal/` via `go/parser` (`parser.ParseComments`) and fails closed on any leading-space directive, missing `:linter`, or missing/empty trailing `// <explanation>`.
- **`TestNolintAudit_NegativeBoundaries`:** Exercises `auditNolintSource`, `auditNolintTree` (in an isolated `t.TempDir()`), and `verifyGolangciNolintConfig` against synthetic snippets proving fail-closed rejection of bare `//nolint`, `//nolint:gosec` without explanation, `//nolint:errcheck //   ` whitespace-only explanation, spaced `// nolint:...`, and misconfigured `.golangci.yml` files, while accepting valid justified directives and ignoring `//nolint` inside Go string literals.

## Invariants & Constraints

1. **Zero Unexplained Production Suppressions:** Every non-test `//nolint` directive under `pkg/`, `cmd/`, and `internal/` MUST specify explicit linter name(s) (`//nolint:<linter>`) and a non-empty trailing rationale (`// <explanation>`).
2. **No Leading Space:** Directives MUST use canonical `//nolint:...` syntax with no whitespace between `//` and `nolint`.
3. **Behavior-Preserving Audit:** Auditing and annotating directives MUST NOT alter runtime semantics or weaken security checks (`crypto/sha1` in `cmd/zqk/scheduler/scheduler_status_trigger.go` retains its `//nolint:gosec` RFC 6455 handshake justification required by `zqk-vet` `CheckSecurityGuards`).

## Verification

- `golangci-lint run ./...` — **0 issues.** across the entire repository with `nolintlint` enabled.
- `go test -race -count=1 ./pkg/quality/...` — **PASS** (`TestNolintAudit_StaticFloor` and `TestNolintAudit_NegativeBoundaries`).
- `go test -race -short -count=1 ./pkg/paths/... ./pkg/ambient/... ./pkg/utils/fileutil/... ./pkg/zqkenv/... ./pkg/audit/... ./pkg/execwrap/... ./pkg/diagnostics/... ./pkg/rollback/... ./pkg/contractchange/... ./pkg/interactive/... ./pkg/mcpkeepalive/... ./pkg/specbuilder/... ./pkg/swarminit/... ./pkg/httpheaders/... ./pkg/workflow/whatsnext/... ./pkg/cli/... ./pkg/logging/... ./pkg/testkit/... ./pkg/observer/...` — **PASS**.
- `go vet ./...` and `go build -o /dev/null ./cmd/zqk` — **PASS**.
- `zqk-vet --suite hygiene` and `zqk-vet --suite docs` — **0 errors**.

## Related Documents

- [`ADR_CEF_HARDENING_PROGRAM.md`](./ADR_CEF_HARDENING_PROGRAM.md)
- [`ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md`](./ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md)
- [`cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)
