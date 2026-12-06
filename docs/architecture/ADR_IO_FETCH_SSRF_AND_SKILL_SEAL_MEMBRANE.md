# ADR: External IO Fetch SSRF Guard, Untrusted Provenance & Workspace Skill Seal Membrane

- **Status:** Accepted
- **Date:** 2026-12-06
- **Hardened Surfaces:** `pkg/agentonboard/skills.go`, `pkg/io/ssrf.go`, `pkg/io/gateway.go`, `pkg/io/extract.go`, `cmd/zqk/io/fetch.go`
- **Related Issues & PRs:** Issues `#1947`, `#1963`; PR `#1976`

---

## 1. Context

Two ingestion boundaries bring external or workspace-derived instructions into the agent runtime:

1. **Workspace Skill Projection (`zqk system agent-onboard`):**
   - `agentonboard.SyncSkills` projects canonical `.zqk/skills/<name>/SKILL.md` packs into IDE/agent host directories (`.claude/skills/`, `.agent/skills/`, `.agents/skills/`, `.cursor/skills/`).
   - Previously, `SyncSkills` only checked `pathExists(skillMD)` without verifying the cryptographic seal (`skill.VerifySeal`). A tampered or unsealed skill (for example, containing injected prompt instructions) remained linked in `.claude/skills/` and `zqk system agent-onboard` exited `0` silently (`#1947`).
2. **External Respiration Gateway (`zqk io fetch`):**
   - `pkg/io.Fetch` retrieves external HTTP/HTTPS content, extracts clean Markdown/plaintext, and optionally caches artifacts into `.zqk/cache/cas/` and `io_index.json`.
   - Previously, `Fetch` had no SSRF guard (allowing fetches and HTTP redirects to loopback, RFC1918 private networks, or cloud metadata endpoints), persisted raw URL userinfo credentials and sensitive query tokens in `io_index.json` and CLI output, omitted untrusted provenance metadata, and left hidden `display:none` HTML elements in `clean_content` (`#1963`).

---

## 2. Decision

### 2.1 Fail-Closed Workspace Skill Seal Membrane (`pkg/agentonboard/skills.go`)

1. **Mandatory Seal Verification Before Projection:** Every `.zqk/skills/<name>/SKILL.md` discovered by `SyncSkills` MUST pass `skill.VerifySeal(...)` before `<name>` is added to `validSkills`.
2. **Active Pruning of Tampered Symlinks:** Because failed skills are excluded from `validSkills`, Step A automatically prunes any existing vendor symlink (`.claude/skills/<name>`, `.agent/skills/<name>`, `.agents/skills/<name>`, `.cursor/skills/<name>`) pointing to the tampered skill, and Step B refuses to create new links for it.
3. **Fail-Closed Exit:** Any seal verification failure populates `SkillSyncResult.SealFailures` and returns a non-nil error (including in headless mode), transitioning `agentonboard.Run` to `ResultBlocked` and exiting `zqk system agent-onboard` non-zero.

### 2.2 Default-Deny SSRF Guard, Untrusted Provenance & Credential Scrubbing (`pkg/io/`)

1. **Three-Layer SSRF Guard (`pkg/io/ssrf.go`):**
   - **Pre-flight Validation (`ValidateFetchURL`):** Restricts schemes to `http`/`https` and blocks `localhost`, `*.localhost`, cloud metadata hostnames (`metadata.google.internal`, `metadata.goog`, `instance-data`), loopback (`127.0.0.0/8`, `::1`), RFC1918 private (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`), link-local (`169.254.0.0/16`, `fe80::/10`), CGNAT (`100.64.0.0/10`), multicast, and unspecified addresses unless explicitly opted in via `--allow-private` (`FetchOptions.AllowPrivateNetworks`).
   - **Redirect Re-validation (`CheckRedirect`):** Re-runs `ValidateFetchURL` on every HTTP redirect hop (capped at 10 hops) so an external server cannot bounce an agent onto a local service.
   - **Connect-Time Dial Guard (`DialContext`):** Validates resolved IP addresses inside the transport dialer to neutralize DNS rebinding attacks.
2. **URL Credential & Secret Query Redaction (`RedactFetchURL`):**
   - Strips URL userinfo (`user:pass@`) and replaces values of sensitive query parameters (`token`, `api_key`, `secret`, `password`, `auth`, `sig`, `jwt`, `bearer`, `session`, `cookie`, etc.) with `REDACTED` prior to populating `FetchResult`, `IoCacheRecord`, `io_index.json`, CLI output, or error messages.
3. **Untrusted Provenance, Hidden HTML Stripping & Explicit Truncation:**
   - Every `FetchResult` and `IoCacheRecord` carries `untrusted: true`, `provenance: "external_web_untrusted"`, and redacted `source_url`.
   - `ExtractCleanContent` strips `display:none` and `visibility:hidden` HTML elements to mitigate invisible prompt injection.
   - Responses exceeding the 10 MiB cap explicitly set `truncated: true`.

---

## 3. Security Boundary Flow

```mermaid
flowchart TD
    subgraph SKILL_MEMBRANE ["Workspace Skill Seal Membrane (agent-onboard)"]
        S1[".zqk/skills/<name>/SKILL.md"] --> S2{"skill.VerifySeal()"}
        S2 -->|"Valid"| S3["Link into .claude/skills, .agent/skills"]
        S2 -->|"Invalid / Unsealed"| S4["Exclude from validSkills + Prune existing symlink"]
        S4 --> S5["Return ResultBlocked (exit 1)"]
    end

    subgraph IO_GATEWAY ["External IO Fetch Gateway (zqk io fetch)"]
        I1["Target URL"] --> I2{"ValidateFetchURL (default-deny SSRF)"}
        I2 -->|"Loopback / Private / Metadata"| I3["Reject Fail-Closed"]
        I2 -->|"Public http(s)"| I4["Hardened Client (DialContext + CheckRedirect)"]
        I4 --> I5["Bounded Read (10 MiB + Truncated flag)"]
        I5 --> I6["Strip display:none + RedactFetchURL"]
        I6 --> I7["Mark untrusted=true, provenance=external_web_untrusted"]
    end
```

---

## 4. Consequences & Verification

- **Positive:**
  - Closes silent prompt-injection persistence through tampered workspace skills and eliminates stale vendor symlinks automatically.
  - Prevents SSRF against local daemons (Web Studio, MCP, Agent Feed) and cloud metadata services across direct requests, HTTP redirects, and DNS rebinding.
  - Eliminates credential leakage from URLs into `io_index.json`, CAS records, and terminal output.
- **Verification:**
  - `pkg/agentonboard`: `TestSyncSkills_RejectsAndPrunesTamperedSkills_Issue1947` (`-race` PASS).
  - `pkg/io` & `cmd/zqk/io`: `TestValidateFetchURL_BlocksSSRFTargets_Issue1963`, `TestRedactFetchURL_StripsUserinfoAndSensitiveQuery_Issue1963`, `TestFetch_RedactsCredentialsAndMarksUntrustedInCache_Issue1963`, `TestFetch_RedirectSSRFBlocked_Issue1963` (`-race` PASS).
