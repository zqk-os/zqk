# ADR: CodeQL Threat Model (`remote` vs. `local`) & SARIF Cache Governance

- **Status**: Accepted
- **Date**: 2026-12-13
- **Area**: Application Security, SAST Governance & CI/CD (`.github/workflows/codeql.yml`, `cmd/zqk/`, `pkg/mcp/`, `pkg/agentfeed/httpapi/`, `pkg/studio/`)

---

## 1. Context & Problem Statement

ZQK enforces static application security testing (SAST) via [`.github/workflows/codeql.yml`](../../.github/workflows/codeql.yml) using `github/codeql-action@v4.39.6` with the `security-extended` query suite across Go, GitHub Actions, Python, Ruby, and JavaScript/TypeScript. GitHub Repository Ruleset `20160493` blocks merges to `main` on any **Medium or higher** CodeQL security alert.

CodeQL supports configurable threat models that determine which inputs are treated as untrusted taint sources during data-flow analysis:

- **`remote` (default)**: Models network, HTTP, RPC, webhook, and cross-boundary inputs as untrusted taint sources.
- **`local` (opt-in)**: Additionally models local command-line arguments (`os.Args`), environment variables (`os.Getenv`), standard input (`os.Stdin`), and local files as untrusted taint sources.

Because ZQK spans a local operator CLI (`cmd/zqk/`), background daemon IPC sockets, loopback/TLS Model Context Protocol (MCP) servers, and local HTTP surfaces, adopting the wrong blocking threat model carries two symmetric risks:

1. **Over-broad blocking (`local` on PRs)**: Treating operator-supplied CLI flags and environment variables as adversarial taint triggers high false-positive churn across file paths, config loaders, and subprocess wrappers, eroding signal-to-noise and stalling autonomous delivery.
2. **Under-documented boundaries**: Leaving threat-model assumptions and content-addressed PR SARIF caching undocumented creates an audit gap under SOC2 Trust Services Criteria **CC7.1** and **CC8.1**.

---

## 2. ZQK Trust Boundaries & Taint-Source Classification

ZQK's runtime surfaces divide into five distinct trust boundaries grounded in the live codebase:

| Surface | Codebase Locations | Caller Trust & Exposure | Primary CodeQL / Defense-in-Depth Coverage |
| :--- | :--- | :--- | :--- |
| **Local CLI Args & Env** | `cmd/zqk/main.go`, `cmd/zqk/*`, `pkg/zqkenv/` | **Operator-controlled** (local shell user already holds OS execution privileges). | Excluded from blocking `remote` taint to avoid CLI flag false positives; hardened by `pkg/security/path_traversal.go`, `gosec`, and `zqk-vet`. |
| **Local Daemon IPC** | `pkg/storage/ipc_server.go`, `pkg/daemon/overseer/ipc.go` | **User-private local IPC** via Unix domain sockets (`0600`/`0700` paths) with `ProjectRoot` affinity checks (`checkAffinity`). | Socket permission enforcement (`zqk-vet`), affinity validation, and unit/adversarial tests. |
| **MCP JSON-RPC** | `pkg/mcp/transport.go`, `pkg/mcp/server_tcp.go`, `pkg/mcp/tools_sandbox*.go` | **Semi-trusted agent / IDE host** over stdio or loopback-only TCP (`IsLoopbackAddr` fails closed on non-loopback unless TLS/mTLS is configured). | `remote` models network TCP/TLS reads; stdio & tool payloads are guarded by sandbox allowlists, role enforcement, and symlink containment. |
| **HTTP & Feed APIs** | `pkg/agentfeed/httpapi/server.go`, `pkg/studio/ui_server.go`, `pkg/community/doc_server.go` | **Network / browser-reachable** local HTTP listeners and outbound fetch (`pkg/io/`). | Directly covered by CodeQL `remote` taint analysis plus Bearer-token auth, `Origin`/`Sec-Fetch-Site` CSRF checks, and dial-time SSRF guards. |
| **Repo, Git & File Inputs** | `docs/`, `.git/hooks/`, imported YAML/JSONL | **Potentially untrusted** external repositories or imported artifacts. | Hardened by canonical `filepath.EvalSymlinks` containment, regular-file checks, and line-bounded JSONL decoding. |

---

## 3. Decision: Threat Model & Local Audit Policy

### 3.1 Codify `remote` as the Default Blocking PR Threat Model

ZQK retains CodeQL's default **`remote`** threat model (`threat-models: [remote]`) for all blocking pull-request, `main`-push, and weekly scheduled runs in [`.github/workflows/codeql.yml`](../../.github/workflows/codeql.yml).

- **What `remote` catches**: Network, HTTP, TCP/TLS socket, and webhook/bridge taint flows (e.g., command injection, SQL/query injection, SSRF, open redirects, path traversal from HTTP handlers), plus all non-taint-model-dependent `security-extended` rules—including **CWE-117** log injection, **CWE-732** overly permissive file permissions, **CWE-327/328** weak cryptographic primitives, and GitHub Actions workflow expression injection.
- **Why `local` is NOT enabled as a blocking PR gate**: Enabling `local` globally marks every CLI flag, `.env` variable, and `os.Args` value in `cmd/zqk/` as hostile taint. For a developer CLI whose purpose is to operate on operator-specified repositories and paths, this produces high-volume false positives that would force broad `// lgtm` or suppression comments, weakening auditability.

### 3.2 Compensating Controls for Local & Stdio Boundaries

Surfaces outside the `remote` taint model (CLI flags, Unix socket IPC, stdio MCP tool arguments, and repository files) are governed by deterministic, fail-closed controls enforced on every PR:

1. **Static Guards**: `golangci-lint` (`gosec`, `govet`, `forbidigo`, `errcheck`) and `zqk-vet` ([`pkg/vet/check_security_guards.go`](../../pkg/vet/check_security_guards.go)) block world-writable `Chmod` literals (`0666`/`0777`), permissive Python `os.chmod` modes, and weak crypto hashes (`crypto/md5`, `crypto/sha1`).
2. **Runtime Containment**: [`ADR_INGRESS_SYMLINK_SSRF_CSRF_BOUNDARIES.md`](./ADR_INGRESS_SYMLINK_SSRF_CSRF_BOUNDARIES.md) mandates canonical `filepath.EvalSymlinks` containment, sandbox write guards, CSRF/Origin checks, and dial-time SSRF IP filtering.

### 3.3 Explicit Path for Periodic Non-Blocking `local` Audits

Maintainers may evaluate local CLI, IPC, and stdio taint paths during quarterly security reviews or pre-major-release hardening without blocking PR velocity:

1. Build a local Go CodeQL database and run `security-extended` with `--threat-models=local` (see Section 6).
2. Triage genuine findings (for example, an unsanitized MCP tool argument reaching `os/exec` or a path-traversal bypass in an untrusted-repo command) into targeted runtime guards, `zqk-vet` rules, and negative regression tests rather than enabling `local` as a blocking PR check.

---

## 4. Content-Addressed PR SARIF Cache Trust Assumptions

[`.github/workflows/codeql.yml`](../../.github/workflows/codeql.yml) caches SARIF outputs on pull requests under the key `codeql-sarif-v1-${{ matrix.language }}-${{ steps.lang-hash.outputs.hash }}`. The following invariants govern cache soundness:

- **Input Completeness**: The SHA-256 digest hashes the cache schema version (`codeql-sarif-v1`), language, `build-mode`, `queries=security-extended`, and the sorted relative paths plus exact file bytes of every language-relevant file (including `go.mod`, `go.sum`, `go.work`, and `go.work.sum` for Go; `.github/workflows/*` and `.github/actions/*` for Actions).
- **Fail-Closed Evaluation on Cache Hits**: On a PR cache hit, CodeQL skips re-running extraction and analysis, but still uploads the cached SARIF via `github/codeql-action/upload-sarif@v4.39.6` (`wait-for-processing: true`). GitHub Code Scanning and Ruleset `20160493` therefore still enforce the Medium+ alert gate on every PR.
- **Unconditional Fresh Runs on Trust Anchors**: Cache restoration is restricted strictly to `github.event_name == 'pull_request' && inputs.force_run != true`. Every push to `main`, every weekly scheduled scan (`0 6 * * 1`), and any manual `workflow_dispatch` with `force_run: true` executes a fresh CodeQL analysis from scratch.
- **Schema Version Bumping**: Any change to the CodeQL query suite, threat-model configuration, or `github/codeql-action` major/query-pack behavior MUST increment the hash prefix (`codeql-sarif-v1` → `codeql-sarif-v2`) to prevent stale SARIF reuse.

---

## 5. Consequences

- **Positive**:
  - Preserves high-signal, zero-false-positive blocking SAST on `main` across all 5 repository languages without suppressing legitimate CLI flag ergonomics.
  - Formally closes the SOC2 **CC7.1 / CC8.1** threat-model and SARIF-caching governance gap with auditable, codebase-grounded trust boundaries.
  - Guarantees fresh, uncached CodeQL analysis on every `main` commit and weekly schedule while keeping PR iteration fast when unrelated files (such as documentation) change.
- **Trade-offs**:
  - Taint flows originating purely from local CLI arguments or stdio MCP frames are not automatically flagged by blocking CodeQL PR checks; they rely on `gosec`, `zqk-vet`, runtime containment invariants, and periodic manual `local` audits.

---

## 6. Verification & Operational Audit Commands

Auditors and maintainers can verify the active CodeQL configuration and run an ad-hoc `local` threat-model audit using the following commands:

```bash
# 1. Verify zero open Medium+ CodeQL alerts on main
gh api repos/zqk-os/zqk/code-scanning/alerts?state=open&ref=refs/heads/main \
  --jq 'map({number, severity: .rule.security_severity_level, rule: .rule.id, state})'

# 2. Trigger an uncached full CodeQL run on main via workflow_dispatch
gh workflow run codeql.yml --repo zqk-os/zqk -f force_run=true

# 3. Run an optional non-blocking local threat-model audit (requires CodeQL CLI)
codeql database create /tmp/zqk-go-db --language=go --source-root=.
codeql database analyze /tmp/zqk-go-db \
  codeql/go-queries:codeql-suites/go-security-extended.qls \
  --threat-models=local \
  --format=sarif-latest --output=/tmp/zqk-go-local.sarif
```

---

## 7. References

- [`.github/workflows/codeql.yml`](../../.github/workflows/codeql.yml)
- [SOC2 Control Matrix & SOC3 Readiness](../security/SOC2_CONTROL_MATRIX.md)
- [Main Branch Protection & Multi-Surface Release Parity ADR](./ADR_MAIN_BRANCH_PROTECTION_AND_MULTI_SURFACE_RELEASE_PARITY.md)
- [External Ingress, Symlink Containment, and SSRF/CSRF Security Boundaries ADR](./ADR_INGRESS_SYMLINK_SSRF_CSRF_BOUNDARIES.md)
