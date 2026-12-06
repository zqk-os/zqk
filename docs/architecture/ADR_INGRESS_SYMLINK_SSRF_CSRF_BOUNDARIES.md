# ADR: External Ingress, Symlink Containment, and SSRF/CSRF Security Boundaries

**Status:** Accepted
**Date:** 2026-12-06
**Related Issues:** #1962, #1963, #1965, #1966, #1967

## Context

Recent security audits across ZQK's local HTTP servers, outbound fetch gateway, documentation indexer, and git-hook synchronizer identified five boundary gaps where untrusted local or network inputs could bypass containment:

1. **Web Studio Write CSRF & XSS (#1962):** Local write endpoints accepted cross-site requests lacking same-origin checks and rendered unsanitized strings into browser views.
2. **Outbound `io fetch` SSRF & Credential Leakage (#1963):** `zqk io fetch` lacked private/loopback/link-local/metadata IP blocking (SSRF guard) and persisted or forwarded sensitive headers without isolation.
3. **Feed Server CSRF & Caller Identity Trust (#1965):** `zqk feed serve` trusted caller-supplied identity fields and lacked origin/token verification on mutating endpoints.
4. **Documentation Indexer Symlink Escape (#1966):** `zqk docman register --path` checked lexical containment before resolving symlinks, allowing symlinked files or directories inside `docs/` to index outside files (e.g. `/etc/hosts`) into searchable kernel `doc_entry` objects.
5. **Git Hook Symlink Overwrite (#1967):** `zqk sync hooks` wrote directly through a symlinked `.git/hooks/<name>` target, overwriting arbitrary external files instead of replacing the symlink itself.

## Decision

We establish four uniform, fail-closed security invariants across all ZQK ingress and filesystem mutation surfaces:

### 1. Canonical Symlink Containment & Regular-File Enforcement

- Every path-accepting command (`docman register`, `object get`, `mcp` file tools, `sync hooks`) MUST resolve symlinks via `filepath.EvalSymlinks` (or `os.Lstat` when replacing links) **before** enforcing project-root containment.
- Read/index paths MUST reject non-regular files (symlinks escaping root, FIFOs, sockets, device nodes).
- Write paths targeting `.git/hooks/<name>` MUST `lstat` the destination; if a symlink exists, remove the symlink itself and write a fresh regular file with `0755` permissions—never write through a symlink.

### 2. Local HTTP CSRF & Origin/Token Verification

- All local HTTP servers (`pkg/studio`, `cmd/zqk/feed`) MUST enforce bearer-token authentication and strict `Origin` / `Sec-Fetch-Site` validation on every state-mutating request (`POST`, `PUT`, `PATCH`, `DELETE`), rejecting cross-site browser requests fail-closed (`403 Forbidden`).
- Caller identity on `feed` endpoints MUST be bound to the authenticated seat/token rather than trusting unverified request body fields.

### 3. Outbound SSRF Guard & Response Sanitization

- `pkg/io` (`zqk io fetch`) MUST validate resolved destination IPs at dial time (`DialContext`) to block loopback (`127.0.0.0/8`, `::1`), private RFC1918/ULA ranges, link-local/cloud metadata (`169.254.0.0/16`, `fe80::/10`), and non-HTTP(S) schemes unless explicitly opted in for controlled tests.
- Redirect targets MUST re-validate against the same SSRF policy and strip `Authorization` / `Cookie` headers across origins.

## Consequences

- **Positive:** Eliminates cross-site local RCE/mutation vectors, SSRF against cloud metadata and localhost services, and arbitrary file read/overwrite via repository symlinks.
- **Trade-offs:** Untrusted repositories containing symlinks outside the workspace or cross-origin browser calls will fail closed with explicit diagnostic errors; operators must use regular workspace files and authenticated local clients.
- **Verification:** Each boundary is enforced with dedicated regression tests covering symlink escapes, cross-origin CSRF rejection, SSRF IP blocking, and `zqk-vet` hygiene verification.
